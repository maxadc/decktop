package ui

import (
	"math"
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"decktop/internal/config"
	"decktop/internal/gpu"
	"decktop/internal/i18n"
)

func gpuSnap() gpu.Snapshot {
	return gpu.Snapshot{
		Driver: "620.70.10", Cuda: "13.50", Ready: true,
		States: []gpu.State{{
			Index: 0, Name: "RTX 4080 SUPER", DriverVer: "620.70.10",
			Util: 16, MemUsed: 31.5 * 1024, MemTotal: 32 * 1024,
			Power: 50, PowerLim: 320, Temp: 62.4,
		}},
		HistU: map[int][]float64{0: {10, 16}},
		HistP: map[int][]float64{0: {50, 50}},
		HistM: map[int][]float64{0: {31.5, 31.5}},
		Procs: map[int][]gpu.Proc{0: {{PID: 1234, Name: "python", MemMiB: 31.2 * 1024}}},
	}
}

// 纵向降级顺序( gpu-v3 io 同构): 曲线 3→2→1→0 → 进程表收缩; 选卡表恒保。
func TestGPULayout(t *testing.T) {
	// 30 高单卡带进程: 曲线 3 张各 8 行; 选卡表 = 表头+1 卡 = 2 行
	if n, ch, prc, cr := gpuLayout(30, 1, 1); n != 3 || ch != 8 || prc != 1 || cr != 2 {
		t.Errorf("30 高应 3/8/1/2, got %d/%d/%d/%d", n, ch, prc, cr)
	}
	// 进程表上限 5(>5 追加「还有 N 个」行)
	if _, _, prc, _ := gpuLayout(60, 1, 20); prc != 5 {
		t.Errorf("进程数据行应封顶 5, got %d", prc)
	}
	// 8 高: 曲线降到 1 张(2 行), 进程区保
	if n, ch, prc, _ := gpuLayout(8, 1, 1); n != 1 || ch != 2 || prc != 1 {
		t.Errorf("8 高应 1/2/1, got %d/%d/%d", n, ch, prc)
	}
	// 4 高: 曲线破例无, 进程区仍占位(prc 由 Draw 截行), 选卡表恒保
	if n, _, prc, cr := gpuLayout(4, 1, 1); n != 0 || prc != 1 || cr != 2 {
		t.Errorf("4 高应 0/1/2, got %d/%d/%d", n, prc, cr)
	}
	// 0 进程: 占位态(prc=0 → Draw 显「无计算进程」dim 行)
	if _, _, prc, cr := gpuLayout(30, 1, 0); prc != 0 || cr != 2 {
		t.Errorf("0 进程应 prc=0/cr=2, got %d/%d", prc, cr)
	}
	// 多卡: 选卡表 = 表头 + 每卡一行
	if _, _, _, cr := gpuLayout(30, 8, 0); cr != 9 {
		t.Errorf("8 卡选卡表应 9 行, got %d", cr)
	}
	// 80×24 保表头+≥1 行(降级验收): 选卡表恒完整
	if _, _, _, cr := gpuLayout(24, 8, 4); cr != 9 {
		t.Errorf("24 高选卡表应 9 行, got %d", cr)
	}
	// 极窄: 曲线破例无, 表仍保
	if n, _, _, cr := gpuLayout(6, 8, 4); n != 0 && cr != 9 {
		t.Errorf("6 高应 0 曲线+9 行表, got %d/%d", n, cr)
	}
}

func TestGpuPageDraw(t *testing.T) {
	p := NewGpuPage(config.Default())
	p.SetSnapshot(gpuSnap())
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	for _, want := range []string{
		"GPU0", "16%", // 选卡表行: 每卡一行
		"50W/ 320W", "31.5G/  32.0G", "62°C", // 定宽列: 功率/显存/温度
		"Driver: 620.70.10", "CUDA: 13.50", // driver/CUDA 全局行(表格上方 dim)
		"1234", "31.2G", "python", // 进程表
		"100",             // util 曲线顶刻度 0–100 固定
		"利用率", "功率", "显存", // 曲线图左上角名称角标(house style)
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("缺渲染内容 %q:\n%s", want, txt)
		}
	}
	if strings.Contains(txt, "NaN") {
		t.Errorf("不允许 NaN:\n%s", txt)
	}
}

func TestGpuPageTempNaN(t *testing.T) {
	p := NewGpuPage(config.Default())
	s := gpuSnap()
	s.States[0].Temp = math.NaN()
	p.SetSnapshot(s)
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	txt := screenDump(sim)
	if strings.Contains(txt, "NaN") {
		t.Errorf("温度缺测不应 NaN:\n%s", txt)
	}
	if !strings.Contains(txt, "–") {
		t.Errorf("温度缺测应渲染 –:\n%s", txt)
	}
}

func TestGpuPageCollecting(t *testing.T) {
	p := NewGpuPage(config.Default())
	s := gpuSnap()
	s.Ready = false
	s.HistU = map[int][]float64{}
	p.SetSnapshot(s)
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	if txt := screenDump(sim); !strings.Contains(txt, "采集中") {
		t.Errorf("未就绪应显示采集中…:\n%s", txt)
	}
}

func TestGpuPageErr(t *testing.T) {
	p := NewGpuPage(config.Default())
	p.SetSnapshot(gpu.Snapshot{Err: "exec: nvidia-smi: not found"})
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	if txt := screenDump(sim); !strings.Contains(txt, "not found") {
		t.Errorf("报错应居中显示:\n%s", txt)
	}
}

// 选卡语法沿用 io 页: 钳制不回绕; 拔卡回落; HitRow 按行首 pair 归属命中。
func TestGpuPageSelection(t *testing.T) {
	p := NewGpuPage(config.Default())
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{
		{Index: 0, Name: "a"}, {Index: 1, Name: "b"}, {Index: 2, Name: "c"},
	}})
	p.MoveSel(1)
	if p.Selected() != 1 {
		t.Fatalf("应选中 1, got %d", p.Selected())
	}
	p.MoveSel(5)
	if p.Selected() != 2 {
		t.Fatalf("下界应钳到 2, got %d", p.Selected())
	}
	p.MoveSel(-10)
	if p.Selected() != 0 {
		t.Fatalf("上界应钳到 0, got %d", p.Selected())
	}
	p.Select(2)
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{{Index: 0}}})
	if p.Selected() != 0 {
		t.Fatalf("拔卡应回落 0, got %d", p.Selected())
	}

	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{
		{Index: 0, Name: "a"}, {Index: 1, Name: "b"},
	}, HistU: map[int][]float64{0: {1}, 1: {2}}, HistP: map[int][]float64{}, HistM: map[int][]float64{}})
	p.SetRect(0, 0, 60, 20)
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(60, 20)
	p.Draw(sim)
	// io 同构: 选卡行在底部表格; 点行选卡, 表外不命中。
	if p.tblTopY < 0 || p.tblRows != 2 {
		t.Fatalf("Draw 后应记录选卡表: tblTopY=%d tblRows=%d", p.tblTopY, p.tblRows)
	}
	if got := p.HitRow(5, p.tblTopY); got != 0 {
		t.Errorf("表首行应属卡 0, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY+1); got != 1 {
		t.Errorf("表第二行应属卡 1, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY+2); got != -1 {
		t.Errorf("表下方不应命中, got %d", got)
	}
	if got := p.HitRow(5, p.tblTopY-1); got != -1 {
		t.Errorf("表上方不应命中, got %d", got)
	}
	sim.Fini()
}

// 选中行反显、未选行常态、driver/CUDA 行 dim 字( gpu-v3 §3)。
func TestGpuPagePanelSelectionStyle(t *testing.T) {
	p := NewGpuPage(config.Default())
	p.SetSnapshot(gpu.Snapshot{Ready: true, Driver: "620.70.10", Cuda: "13.50",
		States: []gpu.State{
			{Index: 0, Util: 16, MemUsed: 31.5 * 1024, MemTotal: 32 * 1024,
				Power: 50, PowerLim: 320, Temp: 62.4},
			{Index: 1, Util: 3, MemUsed: 1024, MemTotal: 16 * 1024,
				Power: 12, PowerLim: 320, Temp: math.NaN()},
		}})
	p.Select(1)
	sim := newSim(t, 100, 30)
	defer sim.Fini()
	p.SetRect(0, 0, 100, 30)
	p.Draw(sim)
	sim.Show()
	selStyle := tcell.StyleDefault.Reverse(true)
	if st := styleAt(sim, "GPU1"); st != selStyle {
		t.Errorf("选中行应反显, got %+v", st)
	}
	if st := styleAt(sim, "GPU0"); st == selStyle {
		t.Errorf("未选行不应反显")
	}
	if st := styleAt(sim, "Driver:"); st != tcell.StyleDefault.Dim(true) {
		t.Errorf("driver/CUDA 行应 dim, got %+v", st)
	}
}

// styleAt 返回屏幕上 text 首字符处的样式(找第一个匹配)。
func styleAt(sim tcell.SimulationScreen, text string) tcell.Style {
	w, h := sim.Size()
	tr := []rune(text)
	for y := 0; y < h; y++ {
		for x := 0; x+len(tr) <= w; x++ {
			match := true
			for k, r := range tr {
				if got, _, _, _ := sim.GetContent(x+k, y); got != r {
					match = false
					break
				}
			}
			if match {
				_, _, st, _ := sim.GetContent(x, y)
				return st
			}
		}
	}
	return tcell.StyleDefault
}

// 多卡底部选卡表(io 同款): 表头+每卡一行、选中行反显、HitRow 命中卡号。
func TestGPUCardTable(t *testing.T) {
	states := make([]gpu.State, 4)
	for i := range states {
		states[i] = gpu.State{Index: i, Name: "x", Util: float64(i * 10),
			Power: 50, PowerLim: 320, MemUsed: 1024, MemTotal: 2048, Temp: 40}
	}
	p := NewGpuPage(config.Config{})
	p.SetRect(0, 0, 100, 20)
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: states,
		HistU: map[int][]float64{0: {1, 2}}})
	sim := newSim(t, 100, 20)
	p.Draw(sim)
	sim.Show()
	if p.tblTopY < 0 || p.tblRows != 4 {
		t.Fatalf("应有 4 行选卡表: tblTopY=%d tblRows=%d", p.tblTopY, p.tblRows)
	}
	if i := p.HitRow(50, p.tblTopY+2); i != 2 {
		t.Fatalf("表行命中应卡 2, got %d", i)
	}
	// 选中行(默认 sel=0 → 数据首行)反显
	x0, _, _, _ := p.GetRect()
	_, _, st, _ := sim.GetContent(x0, p.tblTopY)
	if st != tcell.StyleDefault.Reverse(true) {
		t.Errorf("选中行应反显: %+v", st)
	}
	// 未选行不反显
	_, _, st2, _ := sim.GetContent(x0, p.tblTopY+1)
	if st2 == tcell.StyleDefault.Reverse(true) {
		t.Errorf("未选行不应反显")
	}
}

// 选卡表定宽(跨帧零移动,  gpu-v3 验收①): 位数变化(9W→320W, 0.5G→31.4G)
// 时 W/ 与 G/ 锚点列恒定; GPU0/GPU10 标签同宽。
func TestGPUCardTableFixedWidth(t *testing.T) {
	render := func(st gpu.State) []rune {
		p := NewGpuPage(config.Config{})
		p.SetRect(0, 0, 100, 12)
		p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{st}})
		sim := newSim(t, 100, 12)
		p.Draw(sim)
		sim.Show()
		for y := 0; y < 12; y++ {
			rs := rowRunes(sim, y)
			if runeIndex(rs, "W/") >= 0 { // 数据行(表头无 W/)
				return rs
			}
		}
		t.Fatal("未找到选卡表数据行")
		return nil
	}
	small := render(gpu.State{Index: 0, Power: 9, PowerLim: 320, Util: 7, MemUsed: 0.5 * 1024, MemTotal: 8 * 1024, Temp: 40})
	large := render(gpu.State{Index: 0, Power: 320, PowerLim: 320, Util: 100, MemUsed: 31.4 * 1024, MemTotal: 32 * 1024, Temp: 40})
	if w1, w2 := runeIndex(small, "W/"), runeIndex(large, "W/"); w1 != w2 || w1 < 0 {
		t.Errorf("W/ 列应恒定: small=%d large=%d", w1, w2)
	}
	if g1, g2 := runeIndex(small, "G/"), runeIndex(large, "G/"); g1 != g2 || g1 < 0 {
		t.Errorf("G/ 列应恒定: small=%d large=%d", g1, g2)
	}
	l10 := render(gpu.State{Index: 10, Power: 9, PowerLim: 320, Util: 7, MemUsed: 512, MemTotal: 8192, Temp: 40})
	if a, b := runeIndex(small, "util"), runeIndex(l10, "util"); a != b {
		t.Errorf("GPU0/GPU10 标签应同宽: util 列 %d vs %d", a, b)
	}
}

// 卡行严格升序 GPU0..N(快照乱序输入也排序, 验收②)。
func TestGPUCardTableAscending(t *testing.T) {
	p := NewGpuPage(config.Config{})
	p.SetRect(0, 0, 100, 12)
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{
		{Index: 2, Power: 50, PowerLim: 320, Util: 10},
		{Index: 0, Power: 50, PowerLim: 320, Util: 10},
		{Index: 1, Power: 50, PowerLim: 320, Util: 10},
	}})
	sim := newSim(t, 100, 12)
	p.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	rows := strings.Split(dump, "\n")
	var seq []int
	for _, r := range rows {
		for i := 0; i+4 <= len(r); i++ {
			if r[i:i+3] == "GPU" && r[i+3] >= '0' && r[i+3] <= '9' {
				seq = append(seq, int(r[i+3]-'0'))
				break
			}
		}
	}
	if len(seq) != 3 || seq[0] != 0 || seq[1] != 1 || seq[2] != 2 {
		t.Errorf("卡行应升序 GPU0..2: %v", seq)
	}
}

// 选中行曲线跟随(验收②): sel 指向不同卡时 util 曲线随值上下移动——
// 取"长横线(≥5 个 ─)所在屏幕行", 高值(90%)曲线必须比低值(10%)更靠上。
func TestGPUCurveFollowsSel(t *testing.T) {
	lineRow := func(sel int) int {
		states := []gpu.State{
			{Index: 0, Power: 50, PowerLim: 320, Util: 10, MemUsed: 512, MemTotal: 2048},
			{Index: 1, Power: 50, PowerLim: 320, Util: 90, MemUsed: 512, MemTotal: 2048},
		}
		p := NewGpuPage(config.Config{})
		p.SetRect(0, 0, 60, 20)
		p.SetSnapshot(gpu.Snapshot{Ready: true, States: states,
			HistU: map[int][]float64{0: {10, 10, 10, 10}, 1: {90, 90, 90, 90}}})
		p.Select(sel)
		sim := newSim(t, 60, 20)
		p.Draw(sim)
		sim.Show()
		dump := screenDump(sim)
		for y, r := range strings.Split(dump, "\n") {
			if strings.Count(r, "─") >= 5 {
				return y
			}
		}
		t.Fatal("未找到曲线横线")
		return -1
	}
	if lineRow(1) >= lineRow(0) {
		t.Fatal("选中卡曲线应跟随选行: 90% 曲线行应比 10% 更靠上")
	}
}

// 选卡表表头与数据逐列右缘对齐(Win 截图错位根因: 表头 9/13 < 数据 11/15,
// 平台无关)。列界(字符数): 5 /+1/6 /+1/11 /+1/15 /+1/6 → 12,24,40,47。
func TestGPUCardTableHeaderAligns(t *testing.T) {
	lines := gpuCardTableLines([]gpu.State{{Index: 0, Power: 0, PowerLim: 0,
		Util: 0, MemUsed: 1740, MemTotal: 2048, Temp: 0}}, 100)
	if len(lines) < 2 {
		t.Fatalf("应 2 行: %v", lines)
	}
	head, data := lines[0], lines[1]
	cols := [][2]int{{0, 12}, {13, 24}, {25, 40}, {41, 47}}
	for ci, c := range cols {
		endH, endD := -1, -1
		for i := c[0]; i < c[1] && i < len(head); i++ {
			if head[i] != ' ' {
				endH = i
			}
		}
		for i := c[0]; i < c[1] && i < len(data); i++ {
			if data[i] != ' ' {
				endD = i
			}
		}
		if endH != endD {
			t.Errorf("列 %d 右缘不齐: head=%d data=%d\nhead=%q\ndata=%q", ci, endH, endD, head, data)
		}
	}
}

// 进程区恒在(设计约定): 0 进程 → dim「无计算进程」占位; >5 → 5 行+「… 还有 N 个」。
func TestGPUProcSection(t *testing.T) {
	// 0 进程: 占位行
	p := NewGpuPage(config.Config{})
	p.SetRect(0, 0, 100, 24)
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{{Index: 0}}})
	sim := newSim(t, 100, 24)
	p.Draw(sim)
	sim.Show()
	if !strings.Contains(screenDump(sim), "无计算进程") {
		t.Errorf("0 进程应显占位行:\n%s", screenDump(sim))
	}
	// 8 进程: 5 行 + 「… 还有 3 个」
	procs := make([]gpu.Proc, 8)
	for i := range procs {
		procs[i] = gpu.Proc{PID: 1000 + i, Name: "p", MemMiB: float64(i)}
	}
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{{Index: 0}},
		Procs: map[int][]gpu.Proc{0: procs}})
	sim2 := newSim(t, 100, 24)
	p.Draw(sim2)
	sim2.Show()
	if !strings.Contains(screenDump(sim2), "还有 3 个") {
		t.Errorf("8 进程应显「还有 3 个」:\n%s", screenDump(sim2))
	}
	if strings.Contains(screenDump(sim2), "无计算进程") {
		t.Errorf("有进程不应显占位行")
	}
}

// i18n: -lang en 时 gpu 页文案切英文(惰性 T 在 Draw 时解析)。
func TestGPUEnglishRender(t *testing.T) {
	i18n.SetLang("en")
	defer i18n.SetLang("zh")
	p := NewGpuPage(config.Config{})
	p.SetRect(0, 0, 100, 24)
	p.SetSnapshot(gpu.Snapshot{Ready: true, States: []gpu.State{{Index: 0}}})
	sim := newSim(t, 100, 24)
	p.Draw(sim)
	sim.Show()
	dump := screenDump(sim)
	for _, want := range []string{"no compute processes", "VRAM"} {
		if !strings.Contains(dump, want) {
			t.Errorf("en 缺 %q:\n%s", want, dump)
		}
	}
	if strings.Contains(dump, "无计算进程") {
		t.Errorf("en 不应残留中文:\n%s", dump)
	}
}
