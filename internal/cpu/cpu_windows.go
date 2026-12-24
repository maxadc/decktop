//go:build windows

// P1 windows-platform-prd(GWT-W1/W2/W7): 纯 syscall/x/sys, 无 cgo。
// 口径: 总量/每核占用% = 1-Δidle/Δtotal(NtQuerySystemInformation class 8,
// kernel 含 idle); ctxt = SystemPerformanceInformation(class 2).ContextSwitches
// 差分每秒速率(32 位回绕处理); intr = 每核 InterruptCount 差分(拿不到 NaN);
// 温度/softirq/governor 无源 → NaN/空(U4: 渲染 –, 不造 0);
// 负载 = PDH System\Processor Queue Length 的 1/5/15min EWMA(近似 loadavg);
// curGHz/MaxGHz = PDH 频率 + 注册表 ~MHz。model 读注册表; uptime = GetTickCount64。进程表复用 proc.Scan。
package cpu

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"decktop/internal/mem"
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

	pdhdll                     = windows.NewLazySystemDLL("pdh.dll")
	pdhOpenQuery               = pdhdll.NewProc("PdhOpenQueryW")
	pdhAddEnglishCounterW      = pdhdll.NewProc("PdhAddEnglishCounterW")
	pdhAddCounterW             = pdhdll.NewProc("PdhAddCounterW")
	pdhCollectQueryData        = pdhdll.NewProc("PdhCollectQueryData")
	pdhGetFormattedCounterValu = pdhdll.NewProc("PdhGetFormattedCounterValue")
)

const pdhFmtDouble = 0x200 // PDH_FMT_DOUBLE(0x100 是 PDH_FMT_LONG, 会拿到整数)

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

	baseGHz float64 // 注册表 ~MHz(基准频率); 0=无源
	// PDH: 当前频率 + 热区温度(可选) + 运行队列(负载近似); 无源保持 NaN → UI 显 –
	pdhQuery, pdhFreq, pdhTemp, pdhLoad uintptr
	pdhReady                            bool

	loadEWMA [3]float64 // 运行队列 1/5/15min 指数滑动平均(同 Linux loadavg 衰减常数)
	loadInit bool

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
		m.model, m.baseGHz = probeCPUMeta()
	}

	// 频率/温度: PDH(英文计数器名不受系统本地化影响; 无源 → NaN → UI 显 –)
	m.pdhInit()
	m.temp, m.curGHz = math.NaN(), math.NaN()
	if m.pdhQuery != 0 {
		if r, _, _ := pdhCollectQueryData.Call(m.pdhQuery); r == 0 {
			if m.pdhFreq != 0 {
				if v, ok := pdhDouble(m.pdhFreq); ok && v > 0 {
					m.curGHz = v / 1000 // 计数器单位 MHz
				}
			}
			if m.pdhTemp != 0 {
				// 热区温度 raw=0.1K(同 WMI 口径); 无值/离谱 → NaN
				if v, ok := pdhDouble(m.pdhTemp); ok {
					if c := v/10 - 273.15; c > -50 && c < 150 {
						m.temp = c
					}
				}
			}
			if m.pdhLoad != 0 {
				if v, ok := pdhDouble(m.pdhLoad); ok {
					m.updateLoadEWMA(v, dt)
				}
			}
		}
	}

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
	handles, tot, procs, _ := mem.Counts()
	return Snapshot{
		At: time.Now(), Ready: m.ready, Err: m.lastErr,
		Model: m.model, NCPU: m.ncpu,
		Temp: m.temp, CurGHz: m.curGHz, MaxGHz: m.baseGHz, Governor: "",
		Usage: m.usage, UserP: m.userP, SysP: m.sysP, IOWP: math.NaN(),
		Per:  append([]float64(nil), m.per...),
		Load: m.loadSnapshot(),
		Run:  0, Tot: int(tot), RunKnown: false, // Win 只有总线程数
		Handles: int(handles), NProcs: int(procs),
		CtxtPS: m.ctxtPS, IntrPS: m.intrPS, SirqPS: math.NaN(),
		UptimeS: m.upS,
		Procs:   append([]Proc(nil), m.procs...),
		Hist:    append([]float64(nil), m.hist...),
	}
}

// updateLoadEWMA 用运行队列长度更新 1/5/15min 指数滑动平均(衰减常数同 Linux loadavg)。
func (m *Monitor) updateLoadEWMA(x, dt float64) {
	if !m.loadInit {
		m.loadEWMA = [3]float64{x, x, x}
		m.loadInit = true
		return
	}
	if dt <= 0 {
		return
	}
	for i, tau := range [3]float64{60, 300, 900} {
		alpha := 1 - math.Exp(-dt/tau)
		m.loadEWMA[i] += (x - m.loadEWMA[i]) * alpha
	}
}

func (m *Monitor) loadSnapshot() [3]float64 {
	if !m.loadInit {
		return [3]float64{math.NaN(), math.NaN(), math.NaN()}
	}
	return m.loadEWMA
}

// pdhInit 懒初始化 PDH 查询: 频率计数器 + 热区温度(可选, 无源 → 保持 –)。
func (m *Monitor) pdhInit() {
	if m.pdhReady {
		return
	}
	m.pdhReady = true
	var q uintptr
	if r, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&q))); r != 0 || q == 0 {
		return
	}
	m.pdhQuery = q
	// 部分机器本地计数器字典解析坏(PdhAdd* 均 NO_COUNTER), 带机器名前缀
	// (\\host\path) 走工作站服务路径可解; 两种都试。
	host, _ := os.Hostname()
	addOne := func(path string) uintptr {
		p, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return 0
		}
		for _, pr := range []*windows.LazyProc{pdhAddEnglishCounterW, pdhAddCounterW} {
			var c uintptr
			r, _, _ := pr.Call(m.pdhQuery, uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(&c)))
			if r == 0 && c != 0 {
				return c
			}
		}
		return 0
	}
	add := func(path string) uintptr {
		cands := []string{path}
		if host != "" {
			cands = []string{`\\` + host + `\` + path, path}
		}
		for _, p := range cands {
			if c := addOne(p); c != 0 {
				return c
			}
		}
		return 0
	}
	m.pdhFreq = add(`Processor Information(_Total)\Processor Frequency`)
	m.pdhTemp = add(`Thermal Zone Information(_Total)\Temperature`)
	m.pdhLoad = add(`System\Processor Queue Length`)
}

// pdhDouble 读 PDH_FMT_DOUBLE 读数; PDH_FMT_COUNTERVALUE 有 DWORD CStatus 前缀,
// union 在偏移 8(dblVal 需 8 字节对齐)。
func pdhDouble(counter uintptr) (float64, bool) {
	var v [16]byte
	r, _, _ := pdhGetFormattedCounterValu.Call(counter, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&v)))
	if r != 0 {
		return 0, false
	}
	return math.Float64frombits(binary.LittleEndian.Uint64(v[8:16])), true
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

// probeCPUMeta 读注册表 CPU 型号(HKLM\HARDWARE\DESCRIPTION\System\CentralProcessor\0)
// 与基准频率(~MHz)。
func probeCPUMeta() (string, float64) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `HARDWARE\DESCRIPTION\System\CentralProcessor\0`, registry.QUERY_VALUE)
	if err != nil {
		return "", 0
	}
	defer k.Close()
	var maxGHz float64
	if mhz, _, err := k.GetIntegerValue("~MHz"); err == nil && mhz > 0 {
		maxGHz = float64(mhz) / 1000
	}
	s, _, err := k.GetStringValue("ProcessorNameString")
	if err != nil {
		return "", maxGHz
	}
	// 注册表值尾部常带填充空格
	return strings.TrimSpace(s), maxGHz
}
