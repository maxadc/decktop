//go:build linux

// P1 windows-platform-prd(GWT-W1/W10): Linux 采集原样保留, 只加 build tag;
// 与 cpu_windows.go 导出 API(NewMonitor/Run)一一对应, UI 调用点不改。
package cpu

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"decktop/internal/proc"
)

// Monitor 与 net.Monitor 同构: 周期差分, 读失败沿用上帧。
type Monitor struct {
	historySize int
	procRoot    string
	sysRoot     string

	prevAgg  times
	prevPer  []times
	prevCtxt float64
	prevIntr float64
	prevSirq float64
	prevTime time.Time
	prevTick map[int]uint64 // pid → 上帧 CPU ticks
	fdsSum   int            // 全进程 fd 求和(句柄近似)
	fdsBad   bool           // 有进程 fd 不可读 → 总数不可信

	model    string
	maxGHz   float64
	governor string

	usage  float64
	userP  float64
	sysP   float64
	iowp   float64
	per    []float64
	hist   []float64
	procs  []Proc
	load   [3]float64
	run    int
	tot    int
	ctxtPS float64
	intrPS float64
	sirqPS float64
	upS    float64
	temp   float64
	curGHz float64
	ncpu   int

	ready   bool
	lastErr string
}

func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		procRoot:    "/proc",
		sysRoot:     "/sys",
		prevTick:    map[int]uint64{},
		temp:        math.NaN(),
		curGHz:      math.NaN(),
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
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "stat"))
	if err != nil {
		m.lastErr = "读取 proc/stat 失败: " + err.Error()
		return
	}
	agg, per, ctxt, intr, sirq, err := parseStat(string(raw))
	if err != nil {
		m.lastErr = err.Error()
		return
	}

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()
	m.ncpu = len(per)

	if !m.prevTime.IsZero() && dt > 0 {
		m.usage = usageOf(m.prevAgg, agg)
		m.userP = shareOf(m.prevAgg, agg, func(t times) float64 { return t.user })
		m.sysP = shareOf(m.prevAgg, agg, func(t times) float64 { return t.system })
		m.iowp = shareOf(m.prevAgg, agg, func(t times) float64 { return t.iowait })
		m.per = make([]float64, len(per))
		for i := range per {
			if i < len(m.prevPer) {
				m.per[i] = usageOf(m.prevPer[i], per[i])
			} else {
				m.per[i] = math.NaN()
			}
		}
		m.ctxtPS = (ctxt - m.prevCtxt) / dt
		m.intrPS = (intr - m.prevIntr) / dt
		m.sirqPS = (sirq - m.prevSirq) / dt
		if !math.IsNaN(m.usage) {
			m.hist = trimOldest(append(m.hist, m.usage), m.historySize)
		}
		m.ready = true
	}
	m.prevAgg, m.prevPer = agg, per
	m.prevCtxt, m.prevIntr, m.prevSirq = ctxt, intr, sirq
	m.prevTime = now

	// loadavg / uptime(解析失败保留旧值)
	if raw, err := os.ReadFile(filepath.Join(m.procRoot, "loadavg")); err == nil {
		if l1, l5, l15, run, tot, err := parseLoadavg(string(raw)); err == nil {
			m.load, m.run, m.tot = [3]float64{l1, l5, l15}, run, tot
		}
	}
	if raw, err := os.ReadFile(filepath.Join(m.procRoot, "uptime")); err == nil {
		if v, err := parseUptime(string(raw)); err == nil {
			m.upS = v
		}
	}

	// 静态信息(型号/最大频率/调度器)只探一次; 当前频率与温度每帧探
	if m.model == "" {
		m.model = probeModel(m.procRoot)
	}
	if m.maxGHz == 0 {
		m.maxGHz = probeMaxGHz(m.sysRoot)
	}
	if m.governor == "" {
		m.governor = probeGovernor(m.sysRoot)
	}
	m.curGHz = probeCurGHz(m.sysRoot, m.ncpu)
	m.temp = probeTemp(m.sysRoot)

	// 进程差分
	ps := proc.Scan(m.procRoot)
	m.procs = make([]Proc, 0, len(ps))
	m.fdsSum, m.fdsBad = 0, false
	tick := map[int]uint64{}
	for _, p := range ps {
		tick[p.PID] = p.CPUTicks
		if p.Fds < 0 {
			m.fdsBad = true
		} else {
			m.fdsSum += p.Fds
		}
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
	fdsSum := 0
	if !m.fdsBad {
		fdsSum = m.fdsSum
	}
	return Snapshot{
		At: time.Now(), Ready: m.ready, Err: m.lastErr,
		Model: m.model, NCPU: m.ncpu,
		Temp: m.temp, CurGHz: m.curGHz, MaxGHz: m.maxGHz, Governor: m.governor,
		Usage: m.usage, UserP: m.userP, SysP: m.sysP, IOWP: m.iowp,
		Per:      append([]float64(nil), m.per...),
		Load:     m.load,
		Run:      m.run,
		Tot:      m.tot,
		RunKnown: m.tot > 0, // loadavg 解析成功才有运行数
		Handles:  fdsSum,
		NProcs:   len(m.procs),
		CtxtPS:   m.ctxtPS, IntrPS: m.intrPS, SirqPS: m.sirqPS,
		UptimeS: m.upS,
		Procs:   append([]Proc(nil), m.procs...),
		Hist:    append([]float64(nil), m.hist...),
	}
}

// --- sysfs/procfs 探针 -------------------------------------------------

func probeModel(procRoot string) string {
	raw, err := os.ReadFile(filepath.Join(procRoot, "cpuinfo"))
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if name, v, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "model name" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// readKHz 读 cpufreq 频率文件(kHz), 失败 0。
func readKHz(path string) float64 {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	return v / 1e6 // → GHz
}

func probeMaxGHz(sysRoot string) float64 {
	return readKHz(filepath.Join(sysRoot, "devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq"))
}

func probeGovernor(sysRoot string) string {
	raw, err := os.ReadFile(filepath.Join(sysRoot, "devices/system/cpu/cpu0/cpufreq/scaling_governor"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// probeCurGHz 取在线核 scaling_cur_freq 的最大值(boost 核口径)。
func probeCurGHz(sysRoot string, ncpu int) float64 {
	best := 0.0
	for i := 0; i < ncpu; i++ {
		if v := readKHz(filepath.Join(sysRoot, "devices/system/cpu", "cpu"+strconv.Itoa(i), "cpufreq/scaling_cur_freq")); v > best {
			best = v
		}
	}
	if best == 0 {
		return math.NaN()
	}
	return best
}

// probeTemp 自动探测 CPU 温度传感器: 按优先级匹配 hwmon 名, 缺测 NaN。
func probeTemp(sysRoot string) float64 {
	dirs, err := os.ReadDir(filepath.Join(sysRoot, "class", "hwmon"))
	if err != nil {
		return math.NaN()
	}
	want := map[string]int{"k10temp": 0, "coretemp": 1, "cpu_thermal": 2, "zenpower": 3, "acpitz": 4}
	best, bestRank := math.NaN(), 99
	for _, d := range dirs {
		raw, err := os.ReadFile(filepath.Join(sysRoot, "class/hwmon", d.Name(), "name"))
		if err != nil {
			continue
		}
		rank, ok := want[strings.TrimSpace(string(raw))]
		if !ok || rank >= bestRank {
			continue
		}
		v, err := os.ReadFile(filepath.Join(sysRoot, "class/hwmon", d.Name(), "temp1_input"))
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(v)), 64)
		if err != nil || milli <= 0 {
			continue
		}
		best, bestRank = milli/1000, rank
	}
	return best
}
