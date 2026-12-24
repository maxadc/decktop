package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"decktop/internal/cpu"
	"decktop/internal/disk"
	"decktop/internal/gpu"
	"decktop/internal/mem"
	"decktop/internal/net"
)

// 顶部状态框 = 系统概览恒 1 行(CPU/内存/磁盘/网络); GPU 卡行沉到 gpu 页
// 底部选卡表( gpu-v3), 头部高度恒定不随卡数变化。
func TestHeaderSystemLine(t *testing.T) {
	h := NewHeader()
	if h.ContentHeight() != 1 {
		t.Fatalf("初始应 1 行概览, got %d", h.ContentHeight())
	}

	h.SetCPU(cpu.Snapshot{Ready: true, Usage: 42.34})
	h.SetMEM(mem.Snapshot{Ready: true, UsedPct: 63,
		Info: mem.Info{TotalKB: 92 * 1024 * 1024, AvailKB: 34 * 1024 * 1024}})
	h.SetNET(net.Snapshot{Ready: true, Ifaces: []net.Iface{
		{Name: "eth0", RBps: 8 * 1024 * 1024, TBps: 120 * 1024}}})
	h.SetDisk(disk.Snapshot{Ready: true, Disks: []disk.Disk{
		{Name: "nvme0n1", BusyPct: 22.3}, {Name: "sda", BusyPct: 4}}})
	if h.ContentHeight() != 1 {
		t.Fatalf("概览应恒 1 行(高度稳定), got %d", h.ContentHeight())
	}

	sim := newSim(t, 120, 6)
	h.SetRect(0, 0, 120, 3)
	h.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	for _, want := range []string{
		"CPU:", "42.3%", "████", //  42% → 4 格方块条
		"内存:", "63% 58.0GB/92.0GB", "██████", // 63% → 6 格
		"磁盘:", "22.3%", "██", // 最热盘 22% → 2 格方块条
		"网络:", "↓ 8.0 MB/s", "↑ 120.0 KB/s",
	} {
		if !strings.Contains(dump, want) {
			t.Errorf("概览行缺 %q:\n%s", want, dump)
		}
	}
}

func TestHeaderMissingValuesAreDash(t *testing.T) {
	h := NewHeader()
	h.SetCPU(cpu.Snapshot{})   // 未就绪: Usage NaN
	h.SetMEM(mem.Snapshot{})   // UsedPct NaN
	h.SetDisk(disk.Snapshot{}) // 无盘: BusyPct 缺测
	h.SetNET(net.Snapshot{})   // 未就绪
	sim := newSim(t, 120, 6)
	h.SetRect(0, 0, 120, 3)
	h.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	for _, want := range []string{"CPU:", " –", "内存:", "磁盘:", "网络:", " ↓ – ↑ –"} {
		if !strings.Contains(dump, want) {
			t.Errorf("缺测应渲染 – , 缺 %q:\n%s", want, dump)
		}
	}
}

// 作用域行边框守卫(使用反馈: 顶栏右边框「│」消失): 左右边框符存在、
// 内缘有内容(行宽=框宽)。
func TestHeaderScopeBorderIntact(t *testing.T) {
	h := NewHeader()
	h.SetRect(0, 0, 120, 4)
	h.SetScope("decktop v1.0.0 ● 192.0.2.154:7575", "^B h 切换主机")
	h.SetCPU(cpu.Snapshot{Ready: true, Usage: 42.34})
	sim := newSim(t, 120, 6)
	h.Draw(sim)
	sim.Show()
	for _, x := range []int{0, 119} {
		if r, _, _, _ := sim.GetContent(x, 1); r != '│' {
			t.Errorf("作用域行 %d 列应为 '│', got %q", x, r)
		}
	}
	if r, _, _, _ := sim.GetContent(118, 1); r == 0 {
		t.Error("作用域行内缘应填满到框边(行宽=框宽)")
	}
	if !strings.Contains(screenDump(sim), "●") {
		t.Errorf("作用域行应含 ● 分隔符:\n%s", screenDump(sim))
	}
}

// rowRunes/runeIndex/firstBar 测试助手: 取一行 rune 序列/子串索引/首个方块条列。
func rowRunes(sim tcell.SimulationScreen, y int) []rune {
	w, _ := sim.Size()
	out := make([]rune, 0, w)
	for x := 0; x < w; x++ {
		r, _, _, _ := sim.GetContent(x, y)
		out = append(out, r)
	}
	return out
}

func runeIndex(rs []rune, sub string) int {
	n := len(sub)
	for i := 0; i+n <= len(rs); i++ {
		if string(rs[i:i+n]) == sub {
			return i
		}
	}
	return -1
}

func firstBarCol(rs []rune) int {
	for i, r := range rs {
		if r == '█' || r == '░' {
			return i
		}
	}
	return -1
}

// 头部删每卡 GPU 行( gpu-v3): 有 GPU 数据时头部仍恒 1 行概览。
func TestHeaderNoGpuRows(t *testing.T) {
	h := NewHeader()
	h.SetCPU(cpu.Snapshot{Ready: true, Usage: 42.34})
	h.SetMEM(mem.Snapshot{Ready: true, UsedPct: 63,
		Info: mem.Info{TotalKB: 92 * 1024 * 1024, AvailKB: 34 * 1024 * 1024}})
	h.SetDisk(disk.Snapshot{Ready: true, Disks: []disk.Disk{{Name: "nvme0n1", BusyPct: 22.3}}})
	h.SetNET(net.Snapshot{Ready: true, Ifaces: []net.Iface{{Name: "eth0", RBps: 8 * 1024 * 1024}}})
	sim := newSim(t, 120, 6)
	h.SetRect(0, 0, 120, 3)
	h.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	if strings.Contains(dump, "GPU") {
		t.Errorf("头部不应再有 GPU 卡行:\n%s", dump)
	}
}

// GPU 聚合行( 2026-12-24): 有 GPU 数据时头部加一行聚合(功率和/上限和W +
// util 最大卡条 + 显存和/总量G); 无数据不画; 缺测域显 –。
func TestHeaderGpuAggLine(t *testing.T) {
	h := NewHeader()
	h.SetCPU(cpu.Snapshot{Ready: true, Usage: 10})
	h.SetMEM(mem.Snapshot{Ready: true, UsedPct: 40, Info: mem.Info{TotalKB: 64 * 1024 * 1024, AvailKB: 38 * 1024 * 1024}})
	if h.ContentHeight() != 1 {
		t.Fatalf("无 GPU 应 1 行, got %d", h.ContentHeight())
	}
	h.SetGPU(gpu.Snapshot{Ready: true, States: []gpu.State{
		{Index: 0, Util: 20, Power: 30, PowerLim: 300, MemUsed: 1740, MemTotal: 2048},
		{Index: 1, Util: 90, Power: 50, PowerLim: 320, MemUsed: 512, MemTotal: 2048},
	}})
	if h.ContentHeight() != 2 {
		t.Fatalf("有 GPU 应 2 行, got %d", h.ContentHeight())
	}
	sim := newSim(t, 120, 6)
	h.SetRect(0, 0, 120, 4)
	h.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	for _, want := range []string{"GPU:", "80W/ 620W", "90.0%", "2.2G/   4.0G"} {
		if !strings.Contains(dump, want) {
			t.Errorf("聚合行缺 %q:\n%s", want, dump)
		}
	}
	if strings.Contains(dump, "NaN") {
		t.Errorf("不允许 NaN:\n%s", dump)
	}
}
