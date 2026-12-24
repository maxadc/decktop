//go:build linux

// P1 windows-platform-prd(GWT-W1/W4/W10): Linux 采集原样保留, 只加 build tag;
// 与 net_windows.go 导出 API(NewMonitor/Run)一一对应, UI 调用点不改。
package net

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Monitor 与 disk.Monitor 同构: 周期差分, 读失败沿用上帧。
type Monitor struct {
	historySize int
	procRoot    string
	sysRoot     string
	addrs       func() []AddrInfo

	prev       map[string]counters
	prevTime   time.Time
	lastIfaces []Iface
	tcp, udp   int
	histRX     map[string][]RatePoint
	histTX     map[string][]RatePoint
	ready      bool
	lastErr    string
}

func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		procRoot:    "/proc",
		sysRoot:     "/sys",
		addrs:       realAddrs,
		prev:        map[string]counters{},
		histRX:      map[string][]RatePoint{},
		histTX:      map[string][]RatePoint{},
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
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "net", "dev"))
	if err != nil {
		m.lastErr = "读取 net/dev 失败: " + err.Error()
		return
	}
	cur := map[string]counters{}
	es := parseNetDev(string(raw))
	for _, e := range es {
		cur[e.name] = e.counters
	}
	addrs := map[string]AddrInfo{}
	for _, a := range m.addrs() {
		addrs[a.Name] = a
	}

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()

	var ifaces []Iface
	for _, e := range es {
		if !visible(e.name) {
			continue
		}
		d := Iface{Name: e.name, IP: pickIP(addrs[e.name])}
		if p, ok := m.prev[e.name]; ok && dt > 0 {
			d.RBps, d.TBps = rate(p, e.counters, dt)
			// 速率点带采样时刻, 供"5s均"按墙上时间窗过滤(同 disk 侧)
			m.histRX[e.name] = trimOldest(append(m.histRX[e.name], RatePoint{At: now, Bps: d.RBps}), m.historySize)
			m.histTX[e.name] = trimOldest(append(m.histTX[e.name], RatePoint{At: now, Bps: d.TBps}), m.historySize)
			m.ready = true
		}
		d.Down = m.linkDown(e.name)
		ifaces = append(ifaces, d)
	}
	if len(ifaces) == 0 {
		m.prev, m.prevTime, m.lastErr = cur, now, ""
		return
	}
	m.tcp = m.countFile("tcp") + m.countFile("tcp6")
	m.udp = m.countFile("udp") + m.countFile("udp6")
	m.lastIfaces, m.prev, m.prevTime, m.lastErr = ifaces, cur, now, ""
}

// linkDown: operstate 明确 down/半断状态才算不可用;
// unknown(tun 等)与文件缺失视为可用, 避免误伤 VPN 口。
func (m *Monitor) linkDown(name string) bool {
	raw, err := os.ReadFile(filepath.Join(m.sysRoot, "class", "net", name, "operstate"))
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(raw)) {
	case "down", "lowerlayerdown", "dormant":
		return true
	}
	return false
}

func (m *Monitor) countFile(name string) int {
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "net", name))
	if err != nil {
		return 0
	}
	return countSockets(string(raw))
}
