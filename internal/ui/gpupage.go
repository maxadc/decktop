package ui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"decktop/internal/config"
	"decktop/internal/gpu"
	"decktop/internal/i18n"
)

// GpuPage GPU 监视页(PRD docs/product/gpu-tab-prd.md v2):
// kv 面板(与 cpu/mem 页同源: 灰标签+白值、无表头; ↑↓/鼠标选卡)
// + 选中卡历史曲线(util/功率/显存) + 计算进程表。
// 选卡语法沿用 io 页: 钳制不回绕, 默认第一卡, 卡消失回落。
type GpuPage struct {
	*tview.Box
	snap   gpu.Snapshot
	sel    int
	psizer tableSizer // 进程表粘滞列宽
	cfg    config.Config

	// Draw 时记录, 供 HitRow 使用
	tblTopY int // 底部选卡表数据首行屏幕行, -1 = 无表
	tblRows int // 选卡表数据行数
}

// NewGpuPage 创建 gpu 页(无边框: 边框/标题由 TabFrame 统一绘制)。
func NewGpuPage(cfg config.Config) *GpuPage {
	return &GpuPage{Box: tview.NewBox(), tblTopY: -1, cfg: cfg}
}

// SetSnapshot 更新数据源; 选中卡消失时回落第一块; 卡序强制 Index 升序(GPU0..N)。
func (p *GpuPage) SetSnapshot(s gpu.Snapshot) {
	sort.SliceStable(s.States, func(i, j int) bool { return s.States[i].Index < s.States[j].Index })
	p.snap = s
	if p.sel >= len(s.States) {
		p.sel = 0
	}
}

// MoveSel 移动选中(+1 下 / -1 上), 到头钳制不回绕。
func (p *GpuPage) MoveSel(d int) {
	n := len(p.snap.States)
	if n == 0 {
		return
	}
	p.sel = min(max(p.sel+d, 0), n-1)
}

// Select 直接选中第 i 块卡(鼠标点行)。
func (p *GpuPage) Select(i int) {
	if i < 0 || i >= len(p.snap.States) {
		return
	}
	p.sel = i
}

// Selected 返回当前选中卡序号。
func (p *GpuPage) Selected() int { return p.sel }

// HitRow 把屏幕坐标映射成卡序号; 面板外或行首 pair 属 driver/CUDA 时返回 -1。
func (p *GpuPage) HitRow(x, y int) int {
	x0, _, w, _ := p.GetRect()
	if x < x0 || x >= x0+w {
		return -1
	}
	// 底部选卡表(io 页同款语义: 点行选卡)。
	if p.tblTopY >= 0 && y >= p.tblTopY && y < p.tblTopY+p.tblRows {
		if i := y - p.tblTopY; i < len(p.snap.States) {
			return i
		}
	}
	return -1
}

// Draw 实现 tview.Widget。
func (p *GpuPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	_, scrH := screen.Size()
	blank := tcell.StyleDefault

	if !p.snap.HasData() {
		msg, st := i18n.T("gpu.waiting"), blank.Dim(true)
		if p.snap.Err != "" {
			msg, st = p.snap.Err, blank.Foreground(tcell.ColorTomato)
		}
		printCenter(screen, msg, x, y+h/2, w, st)
		p.tblTopY, p.tblRows = -1, 0
		return
	}

	states := p.snap.States
	if p.sel >= len(states) {
		p.sel = 0
	}
	procs := p.snap.Procs[states[p.sel].Index] // nil 安全
	nCharts, chartH, procRows, cardRows := gpuLayout(h, len(states), len(procs))
	lim := func(yy int) bool { return yy < scrH && yy < y+h }
	row := y

	// ① 选中卡曲线: util(0–100 固定) → 功率 → 显存; 截断序 显存→功率。
	if nCharts > 0 && chartH >= 2 {
		if p.snap.Ready && len(p.snap.HistU[states[p.sel].Index]) > 0 {
			p.drawCharts(screen, states[p.sel], x, row, w, chartH, nCharts, lim)
		} else if lim(row) {
			printCenter(screen, i18n.T("common.collecting"), x, row+chartH/2, w, blank.Dim(true))
		}
		row += chartH * nCharts
	}

	// ④ 进程区(恒在, 永不整块出现/消失): 0 进程→dim「无计算进程」占位;
	//    1..5→表头+数据行+预留空行(5↔6+ 零跳动); >5→5 行+「… 还有 N 个」。
	if row < y+h {
		if procRows == 0 {
			if lim(row) {
				printLine(screen, i18n.T("gpu.proc.none"), x, row, w, blank.Dim(true))
				row++
			}
		} else {
			top := procs
			if len(top) > procRows {
				top = top[:procRows]
			}
			plines := gpuProcTableLines(top, w, &p.psizer)
			if lim(row) {
				printLine(screen, plines[0], x, row, w, blank.Dim(true))
			}
			row++
			for i := 1; i < len(plines) && lim(row); i++ {
				printLine(screen, plines[i], x, row, w, blank)
				row++
			}
			if lim(row) { // 预留行: >5 显「还有 N 个」, ≤5 空行占位(布局零跳动)
				if len(procs) > procRows {
					printLine(screen, fmt.Sprintf(i18n.T("gpu.proc.more"), len(procs)-procRows), x, row, w, blank.Dim(true))
				} else {
					printLine(screen, "", x, row, w, blank)
				}
				row++
			}
		}
	}

	// ⑤ driver/CUDA 全局一份: 表格上方一行 dim 字, 不进列( gpu-v3 §3)。
	if dline := driverLine(p.snap.Driver, p.snap.Cuda); dline != "" && lim(row) {
		printLine(screen, dline, x, row, w, blank.Dim(true))
		row++
	}

	// ⑥ 底部选卡表(io 同构: 上曲线下表; 表头暗行 + 选中行反显; 点行选卡)。
	p.tblTopY, p.tblRows = -1, 0
	if cardRows > 0 && row < y+h {
		tlines := gpuCardTableLines(states, w)
		if len(tlines) > 1 && lim(row) {
			printLine(screen, tlines[0], x, row, w, blank.Dim(true))
			row++
			p.tblTopY = row
			p.tblRows = min(cardRows-1, len(tlines)-1)
			for i := 0; i < p.tblRows && lim(row+i); i++ {
				st := blank
				if i == p.sel {
					st = blank.Reverse(true)
				}
				printLine(screen, tlines[i+1], x, row+i, w, st)
			}
			row += p.tblRows
		}
	}
}

// driverLine driver/CUDA 全局行文本(两者皆空返回 ""; 缺项跳过)。
func driverLine(driver, cuda string) string {
	var parts []string
	if driver != "" {
		parts = append(parts, "Driver: "+driver)
	}
	if cuda != "" {
		parts = append(parts, "CUDA: "+cuda)
	}
	return strings.Join(parts, "  ")
}

// gpuCardTableLines 底部选卡表行: 表头 + 每卡一行(定宽列, 选中卡反显由 Draw 施)。
func gpuCardTableLines(states []gpu.State, w int) []string {
	// 表头与数据逐列同宽(定宽右对齐): 5/6/11/15/6 — Win 截图错位根因是
	// 表头 9/13 比数据 10/15 窄, 数据多占 1-2 列。改两行同宽表, 与字符宽度
	// 计算无关(Go fmt 按 rune 补齐, 显示宽由 tcell 渲染, 两边一致)。
	// i18n 原型: 表头/占位走 i18n.T(key), 英文单格宽由 tableSizer/同宽表自适应。
	out := []string{fmt.Sprintf("%-5s %6s %11s %15s %6s",
		i18n.T("gpu.table.gpu"), i18n.T("gpu.table.util"), i18n.T("gpu.table.power"),
		i18n.T("gpu.table.vram"), i18n.T("gpu.table.temp"))}
	for _, st := range states {
		temp := "–"
		if !math.IsNaN(st.Temp) {
			temp = fmt.Sprintf("%.0f°C", st.Temp)
		}
		// 定宽右对齐(同头部行防跳动口径): 无内嵌空格。
		out = append(out, fmt.Sprintf("%-5s %6s %5.0fW/%4.0fW %6.1fG/%6.1fG %6s",
			"GPU"+strconv.Itoa(st.Index), fmt.Sprintf("%.0f%%", st.Util),
			st.Power, limOf(st), st.MemUsedGiB(), st.MemTotalGiB(), temp))
	}
	return out
}

// limOf 功率上限显示值(无上限回退当前功率, 同头部行口径)。
func limOf(st gpu.State) float64 {
	if st.PowerLim > 0 {
		return st.PowerLim
	}
	return st.Power
}

// drawCharts 纵叠选中卡的曲线; nCharts=3/2/1 → util+功率+显存 / 去显存 / 仅 util。
// gpuChartNames 曲线图名称角标(索引=drawCharts 的 k; 截断序去显存→去功率)。
// 存 key(惰性翻译: 包级 var 在 SetLang 前求值, 必须用时再 T)。
var gpuChartNames = [3]string{"gpu.chart.util", "gpu.chart.power", "gpu.chart.vram"}

func (p *GpuPage) drawCharts(screen tcell.Screen, st gpu.State, x, row, w, chartH, nCharts int, lim func(int) bool) {
	print := func(lines []string, y int) {
		for i, ln := range lines {
			if lim(y + i) {
				printLine(screen, ln, x, y+i, w, tcell.StyleDefault)
			}
		}
	}
	limP := st.PowerLim
	if limP <= 0 {
		limP = 1
	}
	pf := func(v float64) string {
		if limP >= 10 {
			return strconv.FormatFloat(v, 'f', 0, 64)
		}
		return strconv.FormatFloat(v, 'f', 1, 64)
	}
	mf := func(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

	charts := []func(int) []string{
		func(y int) []string { return RenderBusyChart(p.snap.HistU[st.Index], w, chartH) },
		func(y int) []string {
			return RenderPlot(p.snap.HistP[st.Index], math.Max(limP, maxOf(p.snap.HistP[st.Index])),
				p.cfg.PowerYTicks, pf, p.cfg.Mode, w, chartH)
		},
		func(y int) []string {
			return RenderPlot(p.snap.HistM[st.Index], math.Max(st.MemTotalGiB(), maxOf(p.snap.HistM[st.Index])),
				p.cfg.MemYTicks, mf, p.cfg.Mode, w, chartH)
		},
	}
	for k := 0; k < nCharts && k < len(charts); k++ {
		y := row + k*chartH
		lns := charts[k](y)
		print(lns, y)
		// 左上角名称角标(house style, 后画压最上层; 挂绘图区起点不压刻度)。
		chartBadge(screen, x, y, w, i18n.T(gpuChartNames[k]), tcell.StyleDefault, lns)
	}
}

// gpuProcTableLines 进程表(第 0 行表头): PID 显存 进程; 名字末列截断补 …。
func gpuProcTableLines(ps []gpu.Proc, totalW int, sz *tableSizer) []string {
	head := []string{"PID", i18n.T("gpu.table.vram"), i18n.T("gpu.table.proc")}
	rows := make([][]string, len(ps))
	for i, p := range ps {
		rows[i] = []string{strconv.Itoa(p.PID), fmtMemMiB(p.MemMiB), p.Name}
	}
	sz.left, sz.skip = nil, []int{2}
	sz.stick(head, rows)
	right := []int{0, 1}
	for w := 20; w >= 4; w -= 4 {
		for i := range rows {
			rows[i][2] = cutRunes(ps[i].Name, w)
		}
		if out, fits := tableJoin(head, rows, -1, right, totalW); fits {
			return out
		}
	}
	out, _ := tableJoin(head, rows, -1, right, 1<<20)
	return out
}

// fmtMemMiB 显存自适应: ≥1024MiB 用 G, 否则 M。
func fmtMemMiB(m float64) string {
	if m >= 1024 {
		return strconv.FormatFloat(m/1024, 'f', 1, 64) + "G"
	}
	return strconv.FormatFloat(m, 'f', 0, 64) + "M"
}

// gpuLayout 纵向分配(降级顺序已批: 曲线 3→2→1 → 进程表收缩 → 面板截行 → 破例保底)。
// 返回 (面板行数, 曲线张数, 每图行数, 进程数据行数)。面板行数按 3 列估算;
// 窄屏 drawKVTableStyle 可能降 2 列(行数只会更多, 由 maxRows 截断兜底)。
// gpuLayout 纵向分配(设计约定 2026-12-24 定稿): 卡表恒在最底(高度=卡数+表头);
// 进程区恒在(永不整块出现/消失): 0 进程→1 行 dim「无计算进程」占位;
// 1..5→表头+数据行+预留行; >5→5 行+dim「… 还有 N 个」(预留行使 5↔6+ 零跳动)。
// 剩余空间全给曲线区(弹性): 曲线 3→2→1→0 降级。
// 返回 (曲线张数, 每图行数, 进程数据行数[0=占位态], 选卡表行数)。
func gpuLayout(h, ncards, nproc int) (nCharts, chartH, procRows, cardRows int) {
	cardRows = ncards + 1 // 表头 + 每卡一行(恒保最底, 占多少算多少)
	procRows = min(nproc, 5)
	fixed := func() int {
		n := 1 + cardRows // driver/CUDA 行 + 选卡表
		if procRows > 0 {
			n += procRows + 2 // 表头 + 数据行 + 预留行
		} else {
			n++ // 占位行
		}
		return n
	}
	need := func(n int) int { return 3 * max(n, 0) }

	nCharts = 3
	for h-fixed() < need(nCharts) && nCharts > 1 {
		nCharts--
	}
	if h-fixed() < 2 {
		nCharts = 0 // 破例: 无曲线, 保表格
	}
	chartH = 0
	if nCharts > 0 {
		chartH = max((h-fixed())/nCharts, 2)
	}
	return
}

func maxOf(v []float64) float64 {
	best := 0.0
	for _, x := range v {
		best = max(best, x)
	}
	return best
}
