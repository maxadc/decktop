//go:build windows

// P1 windows-platform-prd(GWT-W1/W2): GlobalMemoryStatusEx(总/可用) +
// GetPerformanceInfo(Committed/CommitLimit/SystemCache), 纯 syscall 无 cgo。
// 已用 = Total−Available(与 Linux 同口径); swap 用 TotalPageFile/AvailPageFile;
// 内核栈/页表/vmalloc/共享无源 → 0, UI 显 –(红线: 缺测显 –, 不显假 0B)。
// 注意: Win11 实测 GetPerformanceInfo 写回布局比文档 PERFORMANCE_INFORMATION
// 多一个 SIZE_T 字段(PageSize 偏移 72→80), 固定结构体取值会把缓存放大约 80 倍
// (显 2800G bug); 现按 PageSize 槽锚定 + PhysicalTotal×PageSize≈TotalPhys 校验。
package mem

import (
	"context"
	"math"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"decktop/internal/proc"
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

// perfSlots = GetPerformanceInfo 原始写回缓冲区(按 8 字节槽)。
// Win11 实测实际写回布局比文档 PERFORMANCE_INFORMATION 多一个 SIZE_T 字段
// (11×SIZE_T + 3×DWORD = 100 字节, PageSize 在偏移 80 而非 72);
// 固定结构体取值会读到错位垃圾 PageSize, CachedKB 被放大约 80 倍(缓存显 2800G bug)。
// 故改为锚定: 扫描 PageSize 槽(值 4096/8192), 再用 PhysicalTotal×PageSize≈TotalPhys 交叉校验。
var (
	perfSlots  [16]uintptr
	perfAnchor int
)

// perfInfoPageSize 采集 PerformanceInfo 并返回 PageSize; totalPhys 为
// GlobalMemoryStatusEx 的 TotalPhys(字节, 用于锚定校验), 传 0 则不校验。
func perfInfoPageSize(totalPhys uint64) (uintptr, bool) {
	var buf [16]uintptr
	r1, _, _ := procGetPerfInfo.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Sizeof(buf)))
	if r1 == 0 {
		return 0, false
	}
	isPageSize := func(v uintptr) bool { return v == 4096 || v == 8192 }
	set := func(anchor int, v uintptr) (uintptr, bool) {
		perfSlots, perfAnchor = buf, anchor
		return v, true
	}
	for i, v := range buf[:11] {
		if !isPageSize(v) {
			continue
		}
		if totalPhys > 0 && i >= 6 {
			// PhysicalTotal 位于 PageSize 前 6 槽, 应≈TotalPhys
			pt := uint64(buf[i-6]) * uint64(v)
			if pt > totalPhys*98/100 && pt < totalPhys*102/100 {
				return set(i, v)
			}
			continue
		}
		return set(i, v)
	}
	// 回落: 文档布局(PageSize 在槽 9)
	if isPageSize(buf[9]) {
		return set(9, buf[9])
	}
	return 0, false
}

// Counts 返回 (句柄, 线程, 进程) 总数(GetPerformanceInfo); 失败/无源 ok=false。
// 注意: 锚定不带 TotalPhys 校验(HandleCount 恰为 4096/8192 的巧合概率极低)。
func Counts() (handles, threads, procs uint32, ok bool) {
	_, ok = perfInfoPageSize(0)
	if !ok || perfAnchor+2 >= len(perfSlots) {
		return 0, 0, 0, false
	}
	hw := uint64(perfSlots[perfAnchor+1]) // DWORD 组: +8=Handle, +12=Process, +16=Thread
	return uint32(hw), uint32(perfSlots[perfAnchor+2]), uint32(hw >> 32), true
}

// 相对 PageSize 槽的字段偏移(与文档 13 字段结构体布局一致, 额外字段在更前面不影响相对距离)。
const (
	perfIdxCommitTotal = -9
	perfIdxCommitLimit = -8
	perfIdxSystemCache = -4
)

var (
	psapi           = windows.NewLazySystemDLL("psapi.dll")
	kernel32        = windows.NewLazySystemDLL("kernel32.dll")
	procGetPerfInfo = psapi.NewProc("GetPerformanceInfo")
	procMemStatusEx = kernel32.NewProc("GlobalMemoryStatusEx")
)

// Monitor 周期采集; 仪表值首帧可渲染, 进程 CPU% 需差分。
type Monitor struct {
	historySize int

	info     Info
	usedPct  float64
	procs    []Proc
	hist     []float64
	prevTick map[int]uint64
	prevTime time.Time

	ready   bool
	lastErr string
}

func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		prevTick:    map[int]uint64{},
	}
}

// Run 阻塞循环采样, ctx 取消时退出。
func (m *Monitor) Run(ctx context.Context, interval time.Duration, out chan<- Snapshot) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		m.sample()
		out <- m.snapshot()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Monitor) sample() {
	var msx memoryStatusEx
	msx.Length = uint32(unsafe.Sizeof(msx))
	r1, _, _ := procMemStatusEx.Call(uintptr(unsafe.Pointer(&msx)))
	if r1 == 0 {
		m.lastErr = "GlobalMemoryStatusEx 失败"
		return
	}
	m.info.TotalKB = msx.TotalPhys / 1024
	m.info.AvailKB = msx.AvailPhys / 1024
	m.info.FreeKB = msx.AvailPhys / 1024
	m.info.SwapTotalKB = msx.TotalPageFile / 1024
	m.info.SwapFreeKB = msx.AvailPageFile / 1024

	if ps, ok := perfInfoPageSize(msx.TotalPhys); ok {
		kb := func(rel int) uint64 { return uint64(perfSlots[perfAnchor+rel]) * uint64(ps) / 1024 }
		m.info.CommittedKB = kb(perfIdxCommitTotal)
		m.info.CommitLimitKB = kb(perfIdxCommitLimit)
		m.info.CachedKB = kb(perfIdxSystemCache)
	}
	m.usedPct = math.NaN()
	if m.info.TotalKB > 0 {
		used := float64(m.info.TotalKB) - float64(m.info.AvailKB)
		m.usedPct = used / float64(m.info.TotalKB) * 100
		m.hist = trimOldest(append(m.hist, m.usedPct), m.historySize)
	}
	m.ready = true

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()
	ps := proc.Scan("")
	m.procs = make([]Proc, 0, len(ps))
	tick := map[int]uint64{}
	for _, p := range ps {
		tick[p.PID] = p.CPUTicks
		pct := math.NaN()
		if prev, ok := m.prevTick[p.PID]; ok && dt > 0 {
			pct = float64(p.CPUTicks-prev) / clkTck / dt * 100
		}
		m.procs = append(m.procs, Proc{PID: p.PID, Name: p.Name, CPUPct: pct, RSSKB: p.RSSKB})
	}
	m.prevTick, m.prevTime = tick, now
	m.lastErr = ""
}

func (m *Monitor) snapshot() Snapshot {
	usedKB, cacheSumKB, swapUsedKB, commitPct := deriveDisplay(&m.info)
	return Snapshot{
		At: time.Now(), Ready: m.ready, Err: m.lastErr,
		Info: m.info, UsedPct: m.usedPct,
		UsedKB: usedKB, CacheSumKB: cacheSumKB, SwapUsedKB: swapUsedKB, CommitPct: commitPct,
		Procs: append([]Proc(nil), m.procs...),
		Hist:  append([]float64(nil), m.hist...),
	}
}
