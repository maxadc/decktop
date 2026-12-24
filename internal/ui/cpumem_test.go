package ui

import (
	"math"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"

	"decktop/internal/cpu"
	"decktop/internal/mem"
)

func screenDump(sim tcell.SimulationScreen) string {
	cells, w, hh := sim.GetContents()
	var b strings.Builder
	for y := 0; y < hh; y++ {
		row := make([]rune, 0, w)
		for x := 0; x < w; x++ {
			rs := cells[y*w+x].Runes
			r := ' '
			if len(rs) > 0 {
				r = rs[0]
			}
			row = append(row, r)
			if uniseg.StringWidth(string(r)) == 2 {
				x++ // 宽字符的续格为空格, 跳过
			}
		}
		b.WriteString(strings.TrimRight(string(row), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

func newSim(t *testing.T, w, h int) tcell.SimulationScreen {
	t.Helper()
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(w, h)
	return sim
}

// --- 格式化助手 --------------------------------------------------------

func TestCPUMemFmtHelpers(t *testing.T) {
	if got := fmtPct(25.04); got != "25.0" {
		t.Errorf("fmtPct: %q", got)
	}
	if got := fmtPct(nanF()); got != "–" {
		t.Errorf("fmtPct NaN 应 –, got %q", got)
	}
	if got := fmtBytesKB(96450132); got != "92.0GB" {
		t.Errorf("fmtBytesKB: %q", got)
	}
	if got := fmtBytesKB(18656); got != "18.2MB" {
		t.Errorf("fmtBytesKB MB 档: %q", got)
	}
	if got := fmtBytesKB(0); got != "0B" {
		t.Errorf("fmtBytesKB 0: %q", got)
	}
	if got := fmtUptime(12345.67); got != "3小时25分" {
		t.Errorf("fmtUptime: %q", got)
	}
	if got := fmtUptime(90061); got != "1天1小时1分" {
		t.Errorf("fmtUptime 天: %q", got)
	}
	if got := fmtPerS(1234567); got != "1.2M/s" {
		t.Errorf("fmtPerS M: %q", got)
	}
	if got := fmtPerS(1234); got != "1.2k/s" {
		t.Errorf("fmtPerS k: %q", got)
	}
	if got := fmtPerS(999); got != "999/s" {
		t.Errorf("fmtPerS 小: %q", got)
	}
}

func nanF() float64 { return math.NaN() }

// --- 布局 --------------------------------------------------------------

func TestCPULayout(t *testing.T) {
	// 150×40(内容 31): 曲线拉伸吃剩余(与 io 页同款风格) = 31-18 = 13
	if info, ch, cr, tr := cpuLayout(31, 16, 148); info != 4 || ch != 13 || cr != 2 || tr != 8 {
		t.Errorf("31 高应 4/13/2/8(曲线拉伸), got %d/%d/%d/%d", info, ch, cr, tr)
	}
	// 更高(50): 曲线继续长到 32, 其余块不变
	if _, ch, cr, tr := cpuLayout(50, 16, 148); ch != 32 || cr != 2 || tr != 8 {
		t.Errorf("50 高曲线应拉伸到 32, got %d/%d/%d", ch, cr, tr)
	}
	// 24 高: 差 1 行 → 仅曲线压 6 格, 网格表格全保
	if info, ch, cr, tr := cpuLayout(24, 16, 78); info != 4 || ch != 6 || cr != 2 || tr != 8 {
		t.Errorf("24 高应 4/6/2/8, got %d/%d/%d/%d", info, ch, cr, tr)
	}
	// 18 高: 曲线到底 3, 按顺序砍网格, 表仍满
	if info, ch, cr, tr := cpuLayout(18, 16, 78); info != 4 || ch != 3 || cr != 0 || tr != 8 {
		t.Errorf("18 高应 4/3/0/8, got %d/%d/%d/%d", info, ch, cr, tr)
	}
	// 12 高: 表收缩到 2
	if info, ch, cr, tr := cpuLayout(12, 16, 78); info != 4 || ch != 3 || cr != 0 || tr != 2 {
		t.Errorf("12 高应 4/3/0/2, got %d/%d/%d/%d", info, ch, cr, tr)
	}
	// 7 高: 保底信息 2 行 + 曲线 3, 表砍光; 恰好 7 行不出框
	if info, ch, cr, tr := cpuLayout(7, 16, 78); info != 2 || ch != 3 || cr != 0 || tr != 0 {
		t.Errorf("7 高应 2/3/0/0, got %d/%d/%d/%d", info, ch, cr, tr)
	}
	// 窄屏 30 宽: 一组 4 核, 两组共 4 行网格
	if _, _, cr, _ := cpuLayout(31, 16, 30); cr != 4 {
		t.Errorf("30 宽应 4 列两组=4 行, got %d", cr)
	}
}

func TestMemLayout(t *testing.T) {
	if info, ch, tr := memLayout(25); info != 4 || ch != 10 || tr != 8 { // 曲线拉伸 25-15
		t.Errorf("25 高应 4/10/8, got %d/%d/%d", info, ch, tr)
	}
	if info, ch, tr := memLayout(18); info != 4 || ch != 3 || tr != 8 {
		t.Errorf("18 高应 4/3/8, got %d/%d/%d", info, ch, tr)
	}
	if info, ch, tr := memLayout(12); info != 4 || ch != 3 || tr != 2 {
		t.Errorf("12 高应 4/3/2, got %d/%d/%d", info, ch, tr)
	}
	if info, ch, tr := memLayout(7); info != 2 || ch != 3 || tr != 0 {
		t.Errorf("7 高应 2/3/0, got %d/%d/%d", info, ch, tr)
	}
}

// --- 页面渲染 ----------------------------------------------------------

func cpuSnap() cpu.Snapshot {
	return cpu.Snapshot{
		Ready: true, Model: "AMD Ryzen 9 7950X", NCPU: 2,
		Temp: 60.875, CurGHz: 4.0, MaxGHz: 5.7, Governor: "powersave",
		Usage: 25, UserP: 12.5, SysP: 12.5,
		Per:  []float64{100, 0},
		Load: [3]float64{0.5, 0.4, 0.3}, Run: 2, Tot: 345,
		CtxtPS: 1000, IntrPS: 500, SirqPS: 100, UptimeS: 12345.67,
		Procs: []cpu.Proc{
			{PID: 1, Name: "job", CPUPct: 50, RSSKB: 9980},
			{PID: 2, Name: "idle", CPUPct: 0, RSSKB: 1024},
		},
		Hist: []float64{10, 25},
	}
}

func TestCPUPageDraw(t *testing.T) {
	p := NewCPUPage()
	p.SetSnapshot(cpuSnap())
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	for _, want := range []string{"AMD Ryzen 9 7950X", "负载", "0.50", "1.0k/s", "使用率 25.0", "job"} {
		if !strings.Contains(txt, want) {
			t.Errorf("缺渲染内容 %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "NaN") {
		t.Errorf("不允许出现 NaN:\n%s", txt)
	}
}

func TestCPUPageMissingTemp(t *testing.T) {
	p := NewCPUPage()
	s := cpuSnap()
	s.Temp = nanF()
	s.CurGHz = nanF()
	p.SetSnapshot(s)
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	if !strings.Contains(txt, "–") || strings.Contains(txt, "NaN") {
		t.Errorf("缺测应渲染 –, got:\n%s", txt)
	}
}

func TestCPUPageNotReady(t *testing.T) {
	p := NewCPUPage()
	p.SetSnapshot(cpu.Snapshot{Model: "X"})
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	if txt := screenDump(sim); !strings.Contains(txt, "采集中") {
		t.Errorf("未 Ready 应显示采集中…:\n%s", txt)
	}
}

func TestMemPageDraw(t *testing.T) {
	p := NewMemPage()
	p.SetSnapshot(mem.Snapshot{
		Ready: true,
		Info: mem.Info{TotalKB: 96450132, AvailKB: 4569540, FreeKB: 2829616,
			CachedKB: 34677636, SReclaimKB: 323540, ShmemKB: 4357464,
			SwapTotalKB: 0, CommittedKB: 65373932, CommitLimitKB: 48225064,
			KernelStackKB: 18656, PageTablesKB: 226056, VmallocKB: 753544},
		UsedPct: 95.3,
		Procs:   []mem.Proc{{PID: 1, Name: "vllm", CPUPct: nanF(), RSSKB: 32 * 1024 * 1024}},
		Hist:    []float64{95, 95.3},
	})
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	for _, want := range []string{"92.0GB", "Swap –", "vllm", "Committed", "32.0GB"} {
		if !strings.Contains(txt, want) {
			t.Errorf("缺渲染内容 %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "NaN") {
		t.Errorf("不允许 NaN:\n%s", txt)
	}
}

func TestProcTablePutsNameLast(t *testing.T) {
	long := "very-long-process-name-overflow"
	ps := []cpu.Proc{{PID: 111, Name: long, CPUPct: 12.3, RSSKB: 2048}}

	lines := procTableLinesCPU(ps, true, 100, &tableSizer{})
	if !strings.HasPrefix(lines[0], "PID") {
		t.Errorf("cpu 表头应以 PID 开头, got %q", lines[0])
	}
	if !strings.HasSuffix(strings.TrimRight(lines[1], " "), long) {
		t.Errorf("cpu 进程名应在行尾(不挤跳数值列), got %q", lines[1])
	}

	mps := []mem.Proc{{PID: 222, Name: long, CPUPct: 1.5, RSSKB: 4096}}
	mlines := procTableLinesMem(mps, true, 100, &tableSizer{})
	if !strings.HasPrefix(mlines[0], "PID") {
		t.Errorf("mem 表头应以 PID 开头, got %q", mlines[0])
	}
	if !strings.HasSuffix(strings.TrimRight(mlines[1], " "), long) {
		t.Errorf("mem 进程名应在行尾, got %q", mlines[1])
	}

	// 窄屏: 表不整表消失, 进程名截短补 …
	narrow := procTableLinesCPU(ps, true, 22, &tableSizer{})
	if len(narrow) < 2 {
		t.Fatalf("窄屏表仍应渲染, got %d 行", len(narrow))
	}
	if !strings.Contains(narrow[1], "…") {
		t.Errorf("窄屏应截进程名补 …, got %q", narrow[1])
	}
}

func TestProcTableStickyWidth(t *testing.T) {
	// 粘滞列宽(A 策略): 秒 1 窄内容 → 秒 2 宽内容 → 秒 3 又窄内容;
	// 第 3 秒的列边界必须与第 2 秒一致(列宽只增不减, 数值列零跳动)。
	var sz tableSizer
	wide := []cpu.Proc{{PID: 225673, Name: "x", CPUPct: 799.7, RSSKB: 88 * 1024 * 1024}}
	narrow := []cpu.Proc{{PID: 2, Name: "x", CPUPct: 1, RSSKB: 1500}} // "1.5MB"=5 窄于 "88.0GB"=6

	w2 := procTableLinesCPU(wide, true, 120, &sz)
	w3 := procTableLinesCPU(narrow, true, 120, &sz)

	i2, i3 := strings.Index(w2[0], "进程"), strings.Index(w3[0], "进程")
	if i2 != i3 {
		t.Errorf("窄秒的进程列应与宽秒同位, got %d vs %d\n%q\n%q", i2, i3, w2[0], w3[0])
	}
	// 第 3 秒 PID 仍右对齐到焊死宽 6("225673"), 而非缩回 1 列
	if !strings.HasPrefix(w3[1], "     2") {
		t.Errorf("PID 列应锁定历史最宽, got %q", w3[1])
	}
	// 粘滞只增不减: 宽度账本单调
	if sz.widths[0] < 6 || sz.widths[2] < 6 {
		t.Errorf("粘滞宽应已抬到 PID=6/内存=6, got %v", sz.widths)
	}
}

// 缺测红线: 内核栈/页表/vmalloc/共享无源(Win/远程 wire)→ 显 –, 不显假 0B。
func TestMemNoSourceShowsDash(t *testing.T) {
	p := NewMemPage()
	p.SetRect(0, 0, 100, 24)
	p.SetSnapshot(mem.Snapshot{Ready: true,
		Info: mem.Info{TotalKB: 64 * 1024 * 1024, AvailKB: 10 * 1024 * 1024}})
	sim := newSim(t, 100, 24)
	p.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	// 无源四行显 –; 有源字段(缓存/已提交)不在本断言范围。
	for _, row := range []string{"共享 –", "内核栈 –", "页表 –", "vmalloc –"} {
		if !strings.Contains(dump, row) {
			t.Errorf("缺 %q:\n%s", row, dump)
		}
	}
	for _, want := range []string{"64.0GB", "54.0GB"} {
		if !strings.Contains(dump, want) {
			t.Errorf("缺 %q:\n%s", want, dump)
		}
	}
}
