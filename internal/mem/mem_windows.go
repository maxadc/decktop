//go:build windows

// P1 windows-platform-prd(GWT-W1/W2): GlobalMemoryStatusEx(总/可用) +
// GetPerformanceInfo(Committed/CommitLimit/SystemCache), 纯 syscall 无 cgo。
// 已用 = Total−Available(与 Linux 同口径); swap 用 TotalPageFile/AvailPageFile;
// 内核栈/页表/vmalloc 无源 → 0(UI 渲染 0B, 与 Linux 缺测行为一致)。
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

// performanceInformation = GetPerformanceInfo 的 PERFORMANCE_INFORMATION(64 位)。
type performanceInformation struct {
	CommitTotal       uintptr
	CommitLimit       uintptr
	CommitPeak        uintptr
	PhysicalTotal     uintptr
	PhysicalAvailable uintptr
	SystemCache       uintptr
	KernelTotal       uintptr
	KernelPaged       uintptr
	KernelNonpaged    uintptr
	PageSize          uintptr
	HandleCount       uintptr
	ProcessCount      uintptr
	ThreadCount       uintptr
}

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

	var pi performanceInformation
	r1, _, _ = procGetPerfInfo.Call(
		uintptr(unsafe.Pointer(&pi)), uintptr(unsafe.Sizeof(pi)))
	if r1 != 0 && pi.PageSize > 0 {
		kb := func(v uintptr) uint64 { return uint64(v) * uint64(pi.PageSize) / 1024 }
		m.info.CommittedKB = kb(pi.CommitTotal)
		m.info.CommitLimitKB = kb(pi.CommitLimit)
		m.info.CachedKB = kb(pi.SystemCache)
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
	return Snapshot{
		At: time.Now(), Ready: m.ready, Err: m.lastErr,
		Info: m.info, UsedPct: m.usedPct,
		Procs: append([]Proc(nil), m.procs...),
		Hist:  append([]float64(nil), m.hist...),
	}
}
