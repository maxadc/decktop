//go:build windows

// P1 windows-platform-prd(GWT-W1/W2/W7): 纯 syscall/x/sys, 无 cgo。
// 口径: 总量/每核占用% = 1-Δidle/Δtotal(NtQuerySystemInformation class 8,
// kernel 含 idle); ctxt = SystemPerformanceInformation(class 2).ContextSwitches
// 差分每秒速率(32 位回绕处理); intr = 每核 InterruptCount 差分(拿不到 NaN);
// 温度/loadavg/softirq/governor/curGHz 无源 → NaN/空(U4: 渲染 –, 不造 0);
// model 读注册表; uptime = GetTickCount64。进程表复用 proc.Scan。
package cpu

import (
	"context"
	"encoding/binary"
	"math"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"decktop/internal/proc"
)

// procPerf = SYSTEM_PROCESSOR_PERFORMANCE_INFORMATION(class 8), 0x30 字节/核。
// 注意: KernelTime 含 idle(Geoff Chappell / gopsutil 口径)。
type procPerf struct {
	IdleTime       int64
	KernelTime     int64
	UserTime       int64
	DpcTime        int64
	InterruptTime  int64
	InterruptCount uint32
	_              uint32 // 结构体补齐到 0x30
}

const (
	classProcessorPerformance = 8
	classSystemPerformance    = 2
	ctxtOffset                = 0x128 // SYSTEM_PERFORMANCE_INFORMATION.ContextSwitches(ULONG)
	statusInfoLenMismatch     = 0xC0000004
)

var (
	ntdll                        = windows.NewLazySystemDLL("ntdll.dll")
	kernel32                     = windows.NewLazySystemDLL("kernel32.dll")
	procNtQuerySystemInformation = ntdll.NewProc("NtQuerySystemInformation")
	procGetTickCount64           = kernel32.NewProc("GetTickCount64")
)

// Monitor 与 net.Monitor 同构: 周期差分, 读失败沿用上帧。
type Monitor struct {
	historySize int

	prevAgg  times
	prevPer  []times
	prevCtx  uint32 // 上帧 ContextSwitches(32 位回绕补偿在差分里做)
	prevIntr uint64
	prevTime time.Time
	prevTick map[int]uint64 // pid → 上帧 CPU ticks

	model string

	usage   float64
	userP   float64
	sysP    float64
	per     []float64
	hist    []float64
	procs   []Proc
	ctxtPS  float64
	intrPS  float64
	sirqPS  float64
	upS     float64
	temp    float64
	curGHz  float64
	ncpu    int
	ready   bool
	lastErr string
}

func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		prevTick:    map[int]uint64{},
		temp:        math.NaN(),
		curGHz:      math.NaN(),
		sirqPS:      math.NaN(),
		intrPS:      math.NaN(),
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
	per, agg, err := queryPerf()
	if err != nil {
		m.lastErr = "查询 CPU 性能计数失败: " + err.Error()
		return
	}

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()
	m.ncpu = len(per)

	if !m.prevTime.IsZero() && dt > 0 {
		m.usage = usageOf(m.prevAgg, agg)
		m.userP = shareOf(m.prevAgg, agg, func(t times) float64 { return t.user })
		m.sysP = shareOf(m.prevAgg, agg, func(t times) float64 { return t.system })
		m.per = make([]float64, len(per))
		for i := range per {
			if i < len(m.prevPer) {
				m.per[i] = usageOf(m.prevPer[i], per[i])
			} else {
				m.per[i] = math.NaN()
			}
		}
		// 上下文切换: class 2 ContextSwitches(ULONG)差分, 处理 32 位回绕
		if cs, ok := queryContextSwitches(); ok {
			d := uint64(csDiff32(m.prevCtx, cs))
			m.prevCtx = cs
			m.ctxtPS = float64(d) / dt
		}
		// 中断: 每核 InterruptCount 求和差分; 无增量/查询失败保持 NaN
		if ic, ok := queryInterruptCount(); ok {
			if d := ic - m.prevIntr; d > 0 {
				m.prevIntr = ic
				m.intrPS = float64(d) / dt
			}
		}
		if !math.IsNaN(m.usage) {
			m.hist = trimOldest(append(m.hist, m.usage), m.historySize)
		}
		m.ready = true
	}
	m.prevAgg, m.prevPer = agg, per
	m.prevTime = now

	// uptime: GetTickCount64(ms)→秒
	if r1, _, _ := procGetTickCount64.Call(); r1 != 0 {
		m.upS = float64(r1) / 1000
	}

	if m.model == "" {
		m.model = probeModel()
	}
	m.temp = math.NaN()
	m.curGHz = math.NaN()

	// 进程差分(与 Linux 侧同一口径)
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
	m.prevTick = tick
	m.lastErr = ""
}

func (m *Monitor) snapshot() Snapshot {
	return Snapshot{
		At: time.Now(), Ready: m.ready, Err: m.lastErr,
		Model: m.model, NCPU: m.ncpu,
		Temp: m.temp, CurGHz: m.curGHz, MaxGHz: 0, Governor: "",
		Usage: m.usage, UserP: m.userP, SysP: m.sysP, IOWP: math.NaN(),
		Per:    append([]float64(nil), m.per...),
		Load:   [3]float64{math.NaN(), math.NaN(), math.NaN()},
		CtxtPS: m.ctxtPS, IntrPS: m.intrPS, SirqPS: math.NaN(),
		UptimeS: m.upS,
		Procs:   append([]Proc(nil), m.procs...),
		Hist:    append([]float64(nil), m.hist...),
	}
}

// queryPerf 取每核与聚合的 times(100ns 计数)。kernel 含 idle:
// total = kernel+user, busy = total-idle。
func queryPerf() (per []times, agg times, err error) {
	buf := make([]procPerf, 512) // 覆盖单处理器组(≤64 逻辑核)并留余量
	size := uint32(unsafe.Sizeof(procPerf{}) * 512)
	var retLen uint32
	st, _, _ := procNtQuerySystemInformation.Call(
		classProcessorPerformance,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&retLen)))
	if st == statusInfoLenMismatch && retLen > 0 && uintptr(retLen) <= uintptr(size) {
		st, _, _ = procNtQuerySystemInformation.Call(
			classProcessorPerformance,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(retLen), uintptr(unsafe.Pointer(&retLen)))
	}
	if st != 0 {
		return nil, agg, errNtstatus(st)
	}
	n := int(retLen / uint32(unsafe.Sizeof(procPerf{})))
	if n <= 0 || n > len(buf) {
		n = len(buf)
	}
	for _, p := range buf[:n] {
		t := times{
			total:  float64(p.KernelTime) + float64(p.UserTime),
			busy:   float64(p.KernelTime) - float64(p.IdleTime) + float64(p.UserTime),
			user:   float64(p.UserTime),
			system: float64(p.KernelTime) - float64(p.IdleTime),
		}
		per = append(per, t)
		agg.total += t.total
		agg.busy += t.busy
		agg.user += t.user
		agg.system += t.system
	}
	return per, agg, nil
}

// queryContextSwitches 取系统上下文切换累计值(class 2 偏移 0x128)。
func queryContextSwitches() (uint32, bool) {
	buf := make([]byte, 0x160)
	st, _, _ := procNtQuerySystemInformation.Call(
		classSystemPerformance, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
	if st != 0 || len(buf) < ctxtOffset+4 {
		return 0, false
	}
	return binary.LittleEndian.Uint32(buf[ctxtOffset : ctxtOffset+4]), true
}

// queryInterruptCount 每核 InterruptCount 求和(class 8 复用会重复查询,
// 频率低可接受; 失败返回 ok=false, intrPS 保持 NaN)。
func queryInterruptCount() (uint64, bool) {
	buf := make([]procPerf, 512)
	size := uint32(unsafe.Sizeof(procPerf{}) * 512)
	var retLen uint32
	st, _, _ := procNtQuerySystemInformation.Call(
		classProcessorPerformance, uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&retLen)))
	if st != 0 {
		return 0, false
	}
	n := int(retLen / uint32(unsafe.Sizeof(procPerf{})))
	if n <= 0 || n > len(buf) {
		n = len(buf)
	}
	var sum uint64
	for _, p := range buf[:n] {
		sum += uint64(p.InterruptCount)
	}
	return sum, true
}

// csDiff32 计算 32 位计数差(回绕时补 2^32)。
func csDiff32(prev, cur uint32) uint32 {
	if cur >= prev {
		return cur - prev
	}
	return cur + (math.MaxUint32 - prev + 1)
}

type ntstatusErr uint32

func (e ntstatusErr) Error() string { return "NtQuerySystemInformation: 0x" + hex32(uint32(e)) }

func errNtstatus(st uintptr) error { return ntstatusErr(uint32(st)) }

func hex32(v uint32) string {
	const digits = "0123456789abcdef"
	b := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		b[i] = digits[v&0xf]
		v >>= 4
	}
	return string(b)
}

// probeModel 读注册表 CPU 型号(HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0)。
func probeModel() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	s, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return ""
	}
	// 注册表值尾部常带填充空格
	return strings.TrimSpace(s)
}
