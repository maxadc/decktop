package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"

	"decktop/internal/config"
	"decktop/internal/net"
)

func TestNetLayout(t *testing.T) {
	// 150×40 终端: 内容高 32, 3 网卡 → 两图各 ≥8 行(不含说明)
	if bD, bU, _, tb := netLayout(32, 3); bD-1 < 8 || bU-1 < 8 || tb != 6 {
		t.Errorf("32 高应双图各≥8行+表格容量6, got %d/%d/%d", bD-1, bU-1, tb)
	}
	// 80×24 终端: 内容高 14 → 降级为仅下行图, 表格容量 ≥6
	if bD, bU, _, tb := netLayout(14, 3); bD < 5 || bU != 0 || tb != 6 {
		t.Errorf("14 高应降级单图+表格6, got %d/%d/%d", bD, bU, tb)
	}
	// 极矮: 纯表格
	if bD, bU, conns, tb := netLayout(6, 3); bD != 0 || bU != 0 || tb != 5 || conns != 1 {
		t.Errorf("6 高应纯表格, got %d/%d/%d/%d", bD, bU, conns, tb)
	}
}

func TestNetPageDefaultFirstUp(t *testing.T) {
	p := NewNetPage(config.Default())
	p.SetSnapshot(net.Snapshot{Ifaces: []net.Iface{{Name: "wlp7s0", Down: true}, {Name: "eno1"}}})
	if p.Selected() != 1 {
		t.Fatalf("默认应选中第一块 UP(eno1), got %d", p.Selected())
	}
	p.MoveSel(1) // 末位钳制
	if p.Selected() != 1 {
		t.Fatalf("末位应钳制, got %d", p.Selected())
	}
	// 热插拔: 选中网卡消失 → 回落
	p.SetSnapshot(net.Snapshot{Ifaces: []net.Iface{{Name: "wlp7s0", Down: true}}})
	if p.Selected() != 0 {
		t.Fatalf("网卡消失应回落 0, got %d", p.Selected())
	}
}

func TestNetTableLines(t *testing.T) {
	nifs := []net.Iface{
		{Name: "eno1", IP: "192.0.2.154", RBps: 8.4 * 1024 * 1024, TBps: 1024},
		{Name: "wlp7s0", Down: true},
	}
	lines := netTableLines(nifs, true, 80, &tableSizer{})
	if !strings.Contains(lines[1], "192.0.2.154") || !strings.Contains(lines[1], "8.4 MB/s") {
		t.Fatalf("eno1 行错误: %q", lines[1])
	}
	// DOWN: 后缀 + 速率 –(体验红线)
	if !strings.Contains(lines[2], "wlp7s0 · DOWN") || !strings.Contains(lines[2], "–") {
		t.Fatalf("DOWN 行错误: %q", lines[2])
	}
	if strings.Contains(lines[2], "0 B/s") {
		t.Fatalf("DOWN 网卡不能显示 0 B/s: %q", lines[2])
	}
	// 未 Ready: 速率 – 但名称/IP 可见
	nr := netTableLines(nifs, false, 80, &tableSizer{})
	if strings.Contains(nr[1], "MB/s") {
		t.Fatalf("未 Ready 速率应 –, got %q", nr[1])
	}
	if !strings.Contains(nr[1], "eno1") {
		t.Fatalf("名称应保留: %q", nr[1])
	}
}

func TestNetTableNarrowDropsIP(t *testing.T) {
	nifs := []net.Iface{{Name: "eno1", IP: "192.0.2.154", RBps: 61.1 * 1024, TBps: 0}}
	j := strings.Join(netTableLines(nifs, true, 34, &tableSizer{}), "\n")
	if strings.Contains(j, "192.0.2") {
		t.Fatalf("34 列放不下应砍 IP 列: %q", j)
	}
	if !strings.Contains(j, "61.1 KB/s") {
		t.Fatalf("速率列永不砍: %q", j)
	}
	for _, ln := range netTableLines(nifs, true, 20, &tableSizer{}) {
		if n := uniseg.StringWidth(ln); n > 20 {
			t.Fatalf("硬截断仍超宽 %d: %q", n, ln)
		}
	}
}

func TestPickUnit(t *testing.T) {
	cases := []struct {
		peak float64
		div  float64
		unit string
	}{
		{0, 1, "B/s"},
		{1023, 1, "B/s"},
		{1024, 1024, "KB/s"},
		{50 * 1024 * 1024, 1024 * 1024, "MB/s"},
		{3 * 1024 * 1024 * 1024, 1024 * 1024 * 1024, "GB/s"},
	}
	for _, c := range cases {
		div, unit := pickUnit(c.peak)
		if div != c.div || unit != c.unit {
			t.Errorf("pickUnit(%v) = %v/%s, want %v/%s", c.peak, div, unit, c.div, c.unit)
		}
	}
}

func TestNetPageHitRow(t *testing.T) {
	p := NewNetPage(config.Default())
	p.SetRect(0, 0, 80, 20)
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	p.SetSnapshot(net.Snapshot{
		Ready:  true,
		Ifaces: []net.Iface{{Name: "eno1", IP: "192.0.2.1", RBps: 1024, TBps: 512}, {Name: "tun0", IP: "198.51.100.2", RBps: 1, TBps: 1}},
		HistRX: map[string][]net.RatePoint{"eno1": {{At: t0, Bps: 1024}}, "tun0": {{At: t0, Bps: 2048}}},
		HistTX: map[string][]net.RatePoint{"eno1": {{At: t0, Bps: 512}}, "tun0": {{At: t0, Bps: 1}}},
	})
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(80, 20)
	p.Draw(sim)
	if p.tblTopY < 0 {
		t.Fatal("Draw 后应记录表格首行")
	}
	if got := p.HitRow(5, p.tblTopY); got != 0 {
		t.Errorf("第一行应命中 0, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY+1); got != 1 {
		t.Errorf("第二行应命中 1, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY-2); got != -1 { // 表头与连接数行
		t.Errorf("表头上方不应命中, got %d", got)
	}
	sim.Fini()
}

// --- 下/上行说明行三读数 + 窗口角标(io-net-readout PRD §3.3)-------------

func netReadoutSnap() net.Snapshot {
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }
	const mb = 1024.0 * 1024
	return net.Snapshot{
		Ready: true, TCP: 12, UDP: 3,
		Ifaces: []net.Iface{
			{Name: "eno1", IP: "192.0.2.154", RBps: 8.4 * mb, TBps: 1.5 * mb},
			{Name: "wlp7s0", Down: true},
		},
		// 点间隔非均匀(0/7.5/10/12s), 时刻钉死 2020: 5s 均按墙上时间、只由快照决定
		HistRX: map[string][]net.RatePoint{
			"eno1": {{At: at(0), Bps: 90 * mb}, {At: at(7.5), Bps: 2 * mb},
				{At: at(10), Bps: 6 * mb}, {At: at(12), Bps: 94 * mb}}, // 窗(7,12]: (2+6+94)/3=34
			"wlp7s0": {{At: at(0), Bps: 0}, {At: at(12), Bps: 0}},
		},
		HistTX: map[string][]net.RatePoint{
			"eno1": {{At: at(0), Bps: 1 * mb}, {At: at(7.5), Bps: 6 * mb},
				{At: at(10), Bps: 6 * mb}, {At: at(12), Bps: 24 * mb}}, // 窗(7,12]: (6+6+24)/3=12
			"wlp7s0": {{At: at(0), Bps: 0}, {At: at(12), Bps: 0}},
		},
	}
}

func TestNetPageReadouts(t *testing.T) {
	p := NewNetPage(config.Default()) // 120×1s → 窗口 2 分钟
	p.SetRect(0, 0, 148, 32)          // 150×40 内容区: 双图都在
	p.SetSnapshot(netReadoutSnap())
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)

	for _, want := range []string{
		"下行 · eno1  8.4 MB/s · 5s均 34.0 MB/s · 2min峰 94.0 MB/s",
		"上行 · eno1  1.5 MB/s · 5s均 12.0 MB/s · 2min峰 24.0 MB/s",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("缺说明行 %q:\n%s", want, txt)
		}
	}
	// 两张曲线各一个窗口角标
	if got := strings.Count(txt, "窗口: 最近2分钟"); got != 2 {
		t.Errorf("应有 2 个窗口角标, got %d:\n%s", got, txt)
	}
	// 说明行左起列=各自绘图区起点(该图横轴 ┼ 后第一列), 各挂各图左端下方
	var axis []int
	for _, ln := range strings.Split(txt, "\n") {
		for i, r := range ln {
			if r == '┼' {
				axis = append(axis, i+1)
				break
			}
		}
	}
	if len(axis) != 2 {
		t.Fatalf("应有两张图的横轴 ┼, got %d:\n%s", len(axis), txt)
	}
	for k, sub := range []string{"下行 · eno1", "上行 · eno1"} {
		if got := captionLead(txt, sub); got != axis[k] {
			t.Errorf("%s 说明行左起列应=%d(绘图区起点), got %d:\n%s", sub, axis[k], got, txt)
		}
	}
	if strings.Contains(txt, "NaN") {
		t.Errorf("不允许 NaN:\n%s", txt)
	}
}

// captionLead 返回转储中含 sub 行的行首列(找不到返回 -1)。
func captionLead(txt, sub string) int {
	for _, ln := range strings.Split(txt, "\n") {
		if strings.Contains(ln, sub) {
			return leadOf(ln)
		}
	}
	return -1
}

func TestNetPageReadoutsDownIface(t *testing.T) {
	// DOWN 网卡: 信息带整体 –(沿用现行 – 语义, 不得显示脏 0)
	p := NewNetPage(config.Default())
	p.SetRect(0, 0, 148, 32)
	p.SetSnapshot(netReadoutSnap())
	p.Select(1) // wlp7s0 (DOWN)
	sim := newSim(t, 148, 32)
	defer sim.Fini()
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	for _, want := range []string{
		"下行 · wlp7s0  – · 5s均 – · 2min峰 –",
		"上行 · wlp7s0  – · 5s均 – · 2min峰 –",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("DOWN 网卡说明行应为 %q:\n%s", want, txt)
		}
	}
}
