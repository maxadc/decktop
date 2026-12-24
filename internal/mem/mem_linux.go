//go:build linux

// P1 windows-platform-prd(GWT-W1/W2/W10): Linux 采集原样保留, 只加 build tag;
// 与 mem_windows.go 导出 API(NewMonitor/Run)一一对应, UI 调用点不改。
package mem

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"time"

	"decktop/internal/proc"
)

// Monitor 周期采集; meminfo 为仪表值首帧可渲染, 进程 CPU% 需差分。
type Monitor struct {
	historySize int
	procRoot    string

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
		procRoot:    "/proc",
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
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "meminfo"))
	if err != nil {
		m.lastErr = "读取 meminfo 失败: " + err.Error()
		return
	}
	m.info = parseMeminfo(string(raw))
	m.usedPct = math.NaN()
	if m.info.TotalKB > 0 {
		used := float64(m.info.TotalKB) - float64(m.info.AvailKB)
		m.usedPct = used / float64(m.info.TotalKB) * 100
		m.hist = trimOldest(append(m.hist, m.usedPct), m.historySize)
	}
	m.ready = true

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()
	ps := proc.Scan(m.procRoot)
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
