// Package net 通过 procfs/sysfs 周期采集网卡收发速率、链路状态与 IP, 维护历史曲线。
package net

import (
	stdnet "net"
	"strings"
	"time"
)

// Iface 是一块网卡的区间指标 + 标识。
type Iface struct {
	Name string
	Down bool   // operstate 判定不可用(用于速率显示 –)
	IP   string // 首选 IPv4, 其次非链路本地 IPv6, 无则空
	RBps float64
	TBps float64
	// 终值(口径根治: 后端算好, UI/Web 纯渲染); NaN = 未就绪。
	Avg5Down float64
	PeakDown float64
	Avg5Up   float64
	PeakUp   float64
}

// Snapshot 是一份不可变渲染视图, 附带每网卡下/上行历史(带采样时刻的速率点,
// 供信息带"5s均/峰"读数纯派生, PRD io-net-readout §3.3)。
type Snapshot struct {
	At       time.Time
	Ifaces   []Iface
	HistRX   map[string][]RatePoint
	HistTX   map[string][]RatePoint
	TCP, UDP int
	Ready    bool
	Err      string
}

func (s Snapshot) HasData() bool { return len(s.Ifaces) > 0 }

// FirstUp 返回第一块可用(!Down)网卡的下标; 全部不可用返回 -1。
// UI 用它实现"默认选中第一块 UP 网卡"(PRD §3.2)。
func (s Snapshot) FirstUp() int {
	for i, n := range s.Ifaces {
		if !n.Down {
			return i
		}
	}
	return -1
}

// AddrInfo 是内核接口枚举的结果(可注入以便单测)。
type AddrInfo struct {
	Name string
	V4   []string
	V6   []string
}

// pickIP: 首个 IPv4 优先; 无则首个非链路本地 IPv6; 全无空串。
func pickIP(a AddrInfo) string {
	if len(a.V4) > 0 {
		return a.V4[0]
	}
	for _, v6 := range a.V6 {
		if !strings.HasPrefix(strings.ToLower(v6), "fe80") {
			return v6
		}
	}
	return ""
}

func (m *Monitor) snapshot() Snapshot {
	s := Snapshot{
		At:     time.Now(),
		Ready:  m.ready,
		Err:    m.lastErr,
		TCP:    m.tcp,
		UDP:    m.udp,
		HistRX: map[string][]RatePoint{},
		HistTX: map[string][]RatePoint{},
	}
	s.Ifaces = append([]Iface(nil), m.lastIfaces...)
	for k, v := range m.histRX {
		s.HistRX[k] = append([]RatePoint(nil), v...)
	}
	for k, v := range m.histTX {
		s.HistTX[k] = append([]RatePoint(nil), v...)
	}
	// 终值: 每网卡 5s均/峰(唯一口径源; 两端同源同函数)。
	for i := range s.Ifaces {
		iface := &s.Ifaces[i]
		rx, tx := s.HistRX[iface.Name], s.HistTX[iface.Name]
		iface.Avg5Down, iface.PeakDown = Avg5(rx), Peak(rx)
		iface.Avg5Up, iface.PeakUp = Avg5(tx), Peak(tx)
	}
	return s
}

// realAddrs 用 std net(纯 netlink, 无 cgo/子进程)枚举各网卡地址, ifindex 序稳定。
func realAddrs() []AddrInfo {
	ifis, err := stdnet.Interfaces()
	if err != nil {
		return nil
	}
	var out []AddrInfo
	for _, ifi := range ifis {
		a := AddrInfo{Name: ifi.Name}
		as, err := ifi.Addrs()
		if err == nil {
			for _, addr := range as {
				var ip stdnet.IP
				switch v := addr.(type) {
				case *stdnet.IPNet:
					ip = v.IP
				case *stdnet.IPAddr:
					ip = v.IP
				}
				if ip == nil {
					continue
				}
				if ip.To4() != nil {
					a.V4 = append(a.V4, ip.String())
				} else {
					a.V6 = append(a.V6, ip.String())
				}
			}
		}
		out = append(out, a)
	}
	return out
}

func trimOldest[T any](v []T, max int) []T {
	if len(v) > max {
		return append([]T(nil), v[len(v)-max:]...)
	}
	return v
}
