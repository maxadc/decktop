package ui

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/cpu"
	"decktop/internal/i18n"
	"decktop/internal/mem"
)

// --- 格式化助手(cpu / mem 页共用) ------------------------------------
// 体验红线: 一切缺测/不可算值渲染 `–`, 不显示 0 或乱跳值。

func nan(v float64) bool { return math.IsNaN(v) }

// fmtPct 1 位小数百分数; NaN → –。
func fmtPct(v float64) string {
	if nan(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// fmtPct0 整数百分数; NaN → –。
func fmtPct0(v float64) string {
	if nan(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 0, 64)
}

// fmtBytesKB 自适应容量 B/KB/MB/GB(入参 kB, 1024 进制, 1 位小数)。
func fmtBytesKB(kb uint64) string {
	v := float64(kb)
	switch {
	case v >= 1024*1024:
		return strconv.FormatFloat(v/1024/1024, 'f', 1, 64) + "GB"
	case v >= 1024:
		return strconv.FormatFloat(v/1024, 'f', 1, 64) + "MB"
	case v >= 1:
		return strconv.FormatFloat(v, 'f', 1, 64) + "KB"
	default:
		return "0B"
	}
}

// fmtBytesKBOpt 无源/缺测字段: 值 0 → "–"(红线: 缺测显 –, 不显假 0B)。
// Win 侧内核栈/页表/vmalloc/共享无源恒 0; 远程 wire 亦不传这四字段。
func fmtBytesKBOpt(kb uint64) string {
	if kb == 0 {
		return "–"
	}
	return fmtBytesKB(kb)
}

// fmtGHz 频率; NaN 或 0(无 cpufreq/未就绪) → –。
func fmtGHz(v float64) string {
	if nan(v) || v <= 0 {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 2, 64) + "GHz"
}

// fmtTemp 摄氏度; NaN 或 0(无传感器) → –。
func fmtTemp(v float64) string {
	if nan(v) || v <= 0 {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + "°C"
}

// fmtLoad 负载三元组; NaN(Windows 无 loadavg 源)→ –(U4, 不显示 NaN)。
func fmtLoad(l [3]float64) string {
	if nan(l[0]) || nan(l[1]) || nan(l[2]) {
		return "–"
	}
	return fmt.Sprintf("%.2f  %.2f  %.2f", l[0], l[1], l[2])
}

// fmtCount 计数类读数(句柄/进程数); 0=无源 → –。
func fmtCount(v int) string {
	if v <= 0 {
		return "–"
	}
	return strconv.Itoa(v)
}

// fmtRunTot 运行/总线程; 无源(tot<=0)→ –(U4); Win 只有总线程数(runKnown=false)→ 只显总数。
func fmtRunTot(run, tot int, runKnown bool) string {
	if tot <= 0 {
		return "–"
	}
	if !runKnown {
		return fmt.Sprintf("%d", tot)
	}
	return fmt.Sprintf("%d/%d", run, tot)
}

// fmtPerS 事件速率: <1k 整数, 其余 k/M 一档 1 位小数; NaN → –。
func fmtPerS(v float64) string {
	switch {
	case nan(v):
		return "–"
	case v < 0:
		v = 0
	}
	switch {
	case v >= 1e6:
		return strconv.FormatFloat(v/1e6, 'f', 1, 64) + "M/s"
	case v >= 1e3:
		return strconv.FormatFloat(v/1e3, 'f', 1, 64) + "k/s"
	default:
		return strconv.FormatFloat(v, 'f', 0, 64) + "/s"
	}
}

// fmtUptime 人类时长: 天/小时/分/秒 递减单位; 缺测 → –。
func fmtUptime(sec float64) string {
	if nan(sec) || sec < 0 {
		return "–"
	}
	s := int64(sec)
	d, h, m := s/86400, s%86400/3600, s%3600/60
	switch {
	case d > 0:
		return fmt.Sprintf(i18n.T("cpu.uptime.d"), d, h, m)
	case h > 0:
		return fmt.Sprintf(i18n.T("cpu.uptime.hm"), h, m)
	default:
		return fmt.Sprintf(i18n.T("cpu.uptime.ms"), m, s%60)
	}
}

// heatStyle 按占用强度着色: ≥75 亮红 / ≥25 黄 / <1 灰 / 其余默认。
func heatStyle(v float64) tcell.Style {
	base := tcell.StyleDefault
	switch {
	case nan(v):
		return base.Dim(true)
	case v >= 75:
		return base.Foreground(tcell.ColorTomato).Bold(true)
	case v >= 25:
		return base.Foreground(tcell.ColorYellow)
	case v < 1:
		return base.Dim(true)
	default:
		return base
	}
}

// --- 信息表格渲染 -------------------------------------------------------
// 使用反馈(2026-12): 早期"信息行"用 · 串联长句过于密集易疲劳, 改为
// 列对齐的 label/value 表格: label 灰色、value 白色、列边界严格对齐。

type kvCell struct{ label, value string }

func strW(s string) int { return uniseg.StringWidth(s) }

// chartBadge 曲线图左上角内侧 dim 名称角标(house style, 用户"乍一看不知道是啥"):
// 挂绘图区起点(轴刻度右侧, 不压刻度数字; bandLeftCol 定位), 后画压任何帧都在;
// 窄到放不下整条则不出(同 io/net 角标先例)。
func chartBadge(screen tcell.Screen, x, y, w int, name string, st tcell.Style, clines []string) {
	left := bandLeftCol(clines)
	if left >= w || strW(name) > w-left || y < 0 {
		return
	}
	printAt(screen, name, x+left, y, x+w, st.Dim(true)) // 不填充, 只占名称宽, 不抹曲线
}

func padLeft(s string, w int) string {
	return strings.Repeat(" ", max(w-strW(s), 0)) + s
}

// printAt 从 (x,y) 起绘制 s 直至绝对列边界 xEnd(不含), 不填充; 返回结束 x。
func printAt(screen tcell.Screen, s string, x, y, xEnd int, st tcell.Style) int {
	for _, r := range s {
		cw := uniseg.StringWidth(string(r))
		if x+cw > xEnd {
			break
		}
		screen.SetContent(x, y, r, nil, st)
		x += cw
	}
	return x
}

// drawKVTable 把 pairs 排成 cols 列的表格(行优先填充), 每行 = 灰色 label
// + 白色 value, 各列起始位置按该列最宽单元格对齐。宽度装不下时自动降列
// (3→2)。最多画 maxRows 行(超出直接丢弃, 供降级; 调用方把次要 pair 排在
// 末尾即可优先保留重要项)。返回实际行数。
func drawKVTable(screen tcell.Screen, x, y, w int, pairs []kvCell, cols, maxRows int) int {
	rows, _ := drawKVTableStyle(screen, x, y, w, pairs, cols, maxRows, nil)
	return rows
}

// drawKVTableStyle 是 drawKVTable 加逐值样式: vstyle(i) 返回第 i 个 pair 值的
// 样式(nil = 全默认白)。另返回实际使用的列数, 供调用方反推行→内容映射
// (gpu 页 HitRow 依赖此回传)。
func drawKVTableStyle(screen tcell.Screen, x, y, w int, pairs []kvCell, cols, maxRows int, vstyle func(int) tcell.Style) (int, int) {
	if maxRows <= 0 || cols < 2 || len(pairs) == 0 {
		return 0, 0
	}
	lw := 0
	for _, p := range pairs {
		lw = max(lw, strW(p.label))
	}
	// 自适应列数: 取能装下的最大列数
	for ; cols > 2; cols-- {
		cw := colWidths(pairs, cols, lw)
		if tableW(cw) <= w {
			break
		}
	}
	colW := colWidths(pairs, cols, lw)
	rows := (len(pairs) + cols - 1) / cols
	if rows > maxRows {
		rows = maxRows
	}
	for r := 0; r < rows; r++ {
		px := x
		for c := 0; c < cols; c++ {
			i := r*cols + c
			if i >= len(pairs) {
				break
			}
			p := pairs[i]
			xEnd := x + w - 1 // 绝不越入页面框右边框
			if px > xEnd {
				break
			}
			ne := printAt(screen, padLeft(p.label, lw), px, y+r, xEnd, tcell.StyleDefault.Dim(true))
			vst := tcell.StyleDefault
			if vstyle != nil {
				vst = vstyle(i)
			}
			printAt(screen, p.value, ne+1, y+r, xEnd, vst)
			px += colW[c] + 2
		}
	}
	return rows, cols
}

func colWidths(pairs []kvCell, cols, lw int) []int {
	cw := make([]int, cols)
	for i, p := range pairs {
		if i/cols >= 64 { // 防御: 行数极多时也够用
			break
		}
		c := i % cols
		cw[c] = max(cw[c], lw+1+strW(p.value))
	}
	return cw
}

func tableW(colW []int) int {
	n := 0
	for c, v := range colW {
		if c > 0 {
			n += 2
		}
		n += v
	}
	return n
}

// --- CPU 页 ------------------------------------------------------------

// CPUPage CPU 监视页(PRD docs/product/cpu-mem-tab-prd.md §3):
// 信息表格 + 总使用率曲线(0–100) + U/S/W 说明 + 每核网格 + top CPU 进程表。
// 无选中对象概念: ↑↓ 与鼠标点行在此页无操作。
type CPUPage struct {
	*tview.Box
	snap  cpu.Snapshot
	sizer tableSizer // 进程表粘滞列宽(跨秒锁定, 零跳动)
}

func NewCPUPage() *CPUPage { return &CPUPage{Box: tview.NewBox()} }

func (p *CPUPage) SetSnapshot(s cpu.Snapshot) { p.snap = s }

func (p *CPUPage) infoPairs() []kvCell {
	s := p.snap
	ncpu := len(s.Per)
	if ncpu == 0 {
		ncpu = s.NCPU
	}
	freq := fmt.Sprintf(i18n.T("cpu.peak.now"), fmtGHz(s.MaxGHz), fmtGHz(s.CurGHz))
	return []kvCell{
		{i18n.T("cpu.info.cpu"), cutRunes(orDefault(s.Model, "–"), 24)},
		{i18n.T("cpu.info.cores"), strconv.Itoa(ncpu)},
		{i18n.T("common.temp"), fmtTemp(s.Temp)},
		{i18n.T("cpu.info.freq"), freq},
		{i18n.T("cpu.info.sched"), orDefault(s.Governor, "–")},
		{i18n.T("cpu.info.load"), fmtLoad(s.Load)},
		{i18n.T("cpu.info.threads"), fmtRunTot(s.Run, s.Tot, s.RunKnown)},
		{i18n.T("cpu.info.handles"), fmtCount(s.Handles)},
		{i18n.T("cpu.info.procs"), fmtCount(s.NProcs)},
		{i18n.T("cpu.info.uptime"), fmtUptime(s.UptimeS)},
		{"ctxt", fmtPerS(s.CtxtPS)},
		{i18n.T("cpu.info.intr"), fmtPerS(s.IntrPS)},
		{i18n.T("cpu.info.sintr"), fmtPerS(s.SirqPS)},
	}
}

// cutRunes 按显示宽度截断, 溢出加 …
func cutRunes(s string, maxW int) string {
	if strW(s) <= maxW {
		return s
	}
	r := []rune(s)
	n := 0
	for i, c := range r {
		nw := n + uniseg.StringWidth(string(c))
		if nw > maxW-1 {
			return string(r[:i]) + "…"
		}
		n = nw
	}
	return s
}

func (p *CPUPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	blank := tcell.StyleDefault
	s := p.snap
	if !s.Ready { // 未就绪: 速率/占比类一律 –(体验红线)
		s.Usage, s.UserP, s.SysP, s.IOWP, s.UptimeS = math.NaN(), math.NaN(), math.NaN(), math.NaN(), math.NaN()
	}

	infoRows, chartH, coreRows, tableRows := cpuLayout(h, len(s.Per), w)
	_, scrH := screen.Size()
	lim := func(yy int) bool { return yy < scrH && yy < y+h }
	row := y

	// ① 信息表格(自适应 2/3 列) + 分隔空行
	infoPairs := p.infoPairs()
	if !s.Ready { // 首帧: 事件速率尚未差分出, 也应显示 –
		for i := len(infoPairs) - 3; i < len(infoPairs); i++ {
			infoPairs[i].value = "–"
		}
	}
	row += drawKVTable(screen, x, row, w, infoPairs, 3, infoRows) + 1

	// ② 曲线 + 说明行
	var clines []string
	if s.Ready && len(s.Hist) > 0 {
		clines = RenderBusyChart(s.Hist, w, chartH)
		for i, ln := range clines {
			if lim(row + i) {
				printLine(screen, ln, x, row+i, w, blank)
			}
		}
	} else if lim(row + chartH/2) {
		printCenter(screen, i18n.T("common.collecting"), x, row+chartH/2, w, blank.Dim(true))
	}
	chartBadge(screen, x, row, w, i18n.T("cpu.chart.name"), blank, clines)
	row += chartH
	if lim(row) {
		printCenter(screen, cpuCaption(s), x, row, w, blank)
	}
	row++

	// ③ 每核网格: 索引行 + 着色数值行(单位 %), 数字右对齐 4 列一格
	if coreRows > 0 {
		cols := coreCols(w)
		per := s.Per
		xEnd := x + w - 1
		groups := coreRows / 2
		g := 0
		for start := 0; start < len(per) && g < groups; start += cols {
			end := min(start+cols, len(per))
			if lim(row) {
				hx := printAt(screen, i18n.T("cpu.percore.pct"), x, row, xEnd, blank.Dim(true)) + 1
				for i := start; i < end; i++ {
					printAt(screen, fmt.Sprintf("%4d", i), hx, row, xEnd, blank.Dim(true))
					hx += 4
				}
				row++
			}
			if lim(row) {
				vx := x + 6
				for i := start; i < end; i++ {
					v := "   –"
					if !nan(per[i]) {
						v = fmt.Sprintf("%4d", int(per[i]+0.5))
					}
					printAt(screen, v, vx, row, xEnd, heatStyle(per[i]))
					vx += 4
				}
				row++
			}
			g++
		}
	}
	if coreRows > 0 && tableRows > 0 && lim(row) {
		row++ // 表格前空行(仅两者都在时保留)
	}

	// ④ top CPU 进程表
	if tableRows > 0 && row < y+h {
		top := s.TopCPU(tableRows)
		lines := procTableLinesCPU(top, s.Ready, w, &p.sizer)
		if lim(row) {
			printLine(screen, lines[0], x, row, w, blank.Dim(true))
		}
		row++
		for i := 1; i < len(lines) && lim(row); i++ {
			printLine(screen, lines[i], x, row, w, blank)
			row++
		}
	}
}

// cpuCaption 说明行: 总使用率 + U/S/W 细分。
func cpuCaption(s cpu.Snapshot) string {
	return fmt.Sprintf(i18n.T("cpu.readout"),
		fmtPct(s.Usage), fmtPct(s.UserP), fmtPct(s.SysP), fmtPct(s.IOWP))
}

// procTableLinesCPU cpu 页进程表(第 0 行表头): PID CPU% 内存 进程。
// 进程名放末列: 名字长短变化只动行尾, 不挤跳前面的数值列。
func procTableLinesCPU(ps []cpu.Proc, ready bool, totalW int, sz *tableSizer) []string {
	head := []string{"PID", "CPU%", i18n.T("mem.chart.name"), i18n.T("gpu.table.proc")}
	rows := make([][]string, len(ps))
	for i, p := range ps {
		cpuPct := "–"
		if ready && !nan(p.CPUPct) {
			cpuPct = fmtPct(p.CPUPct) + "%"
		}
		rows[i] = []string{strconv.Itoa(p.PID), cpuPct, fmtBytesKB(p.RSSKB), p.Name}
	}
	return procTable(head, rows, totalW, sz, 3)
}

// procTable 组装进程表: 优先全列; 装不下先砍 PID 列, 再逐步截短末列进程名
// (截断补 …), 直到装下; 极窄时接受按框宽裁剪, 绝不整表消失。
// sz 提供粘滞列宽, 数值列位置跨秒零跳动; 末列进程名要按剩余宽截断, 不参与锁定。
func procTable(head []string, rows [][]string, totalW int, sz *tableSizer, nameCol int) []string {
	sz.left, sz.skip = nil, []int{nameCol}
	sz.stick(head, rows)
	right := []int{0, 1, 2} // 数值列右对齐; 末列(进程名)左对齐
	for _, drop := range []int{-1, 0} {
		if out, fits := tableJoin(head, rows, drop, right, totalW); fits {
			return out
		}
	}
	names := make([]string, len(rows)) // 保留原名, 逐轮重截
	for i, r := range rows {
		names[i] = r[nameCol]
	}
	for w := 20; w >= 4; w -= 4 {
		for i := range rows {
			rows[i][nameCol] = cutRunes(names[i], w)
		}
		if out, fits := tableJoin(head, rows, 0, right, totalW); fits {
			return out
		}
	}
	out, _ := tableJoin(head, rows, 0, right, 1<<20) // 兜底: 靠 printLine 裁边
	return out
}

// --- Mem 页 ------------------------------------------------------------

// MemPage 内存监视页(PRD §4): 信息表格 + 使用率曲线(0–100, Available 口径)
// + Committed 说明 + top RSS 进程表。
type MemPage struct {
	*tview.Box
	snap  mem.Snapshot
	sizer tableSizer // 进程表粘滞列宽(跨秒锁定, 零跳动)
}

func NewMemPage() *MemPage { return &MemPage{Box: tview.NewBox()} }

func (p *MemPage) SetSnapshot(s mem.Snapshot) { p.snap = s }

func (p *MemPage) infoPairs() []kvCell {
	i := p.snap.Info
	// 口径根治: 终值由后端(monitor/agent)算好, UI 纯渲染; 0/NaN=旧版回落补算。
	usedKB := p.snap.UsedKB
	if usedKB == 0 && i.TotalKB > i.AvailKB {
		usedKB = i.TotalKB - i.AvailKB
	}
	cacheSum := p.snap.CacheSumKB
	if cacheSum == 0 {
		cacheSum = i.CachedKB + i.SReclaimKB
	}
	swapUsed := p.snap.SwapUsedKB
	if swapUsed == 0 && i.SwapTotalKB > i.SwapFreeKB {
		swapUsed = i.SwapTotalKB - i.SwapFreeKB
	}
	commitPct := "–"
	if !mathNaN(p.snap.CommitPct) {
		commitPct = fmtPct0(p.snap.CommitPct) + "%"
	} else if i.CommitLimitKB > 0 {
		commitPct = fmtPct0(float64(i.CommittedKB)/float64(i.CommitLimitKB)*100) + "%"
	}
	swap := i18n.T("mem.info.off")
	if i.SwapTotalKB > 0 {
		swap = fmt.Sprintf("%s/%s", fmtBytesKB(swapUsed), fmtBytesKB(i.SwapTotalKB))
	}
	return []kvCell{
		{i18n.T("mem.info.total"), fmtBytesKB(i.TotalKB)},
		{i18n.T("mem.info.used"), fmt.Sprintf("%s (%s%%)", fmtBytesKB(usedKB), fmtPct(p.snap.UsedPct))},
		{i18n.T("mem.info.avail"), fmtBytesKB(i.AvailKB)},
		{i18n.T("mem.info.cache"), fmtBytesKB(cacheSum)},
		{i18n.T("mem.info.shared"), fmtBytesKBOpt(i.ShmemKB)},
		{"Swap", swap},
		{i18n.T("mem.info.committed"), fmt.Sprintf("%s / %s", fmtBytesKB(i.CommittedKB), fmtBytesKB(i.CommitLimitKB))},
		{i18n.T("mem.info.commitrate"), commitPct},
		{i18n.T("mem.info.kstack"), fmtBytesKBOpt(i.KernelStackKB)},
		{i18n.T("mem.info.pagetable"), fmtBytesKBOpt(i.PageTablesKB)},
		{"vmalloc", fmtBytesKBOpt(i.VmallocKB)},
	}
}

func (p *MemPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	blank := tcell.StyleDefault
	s := p.snap

	infoRows, chartH, tableRows := memLayout(h)
	_, scrH := screen.Size()
	lim := func(yy int) bool { return yy < scrH && yy < y+h }
	row := y

	row += drawKVTable(screen, x, row, w, p.infoPairs(), 3, infoRows) + 1

	var mclines []string
	if s.Ready && len(s.Hist) > 0 {
		mclines = RenderBusyChart(s.Hist, w, chartH)
		for j, ln := range mclines {
			if lim(row + j) {
				printLine(screen, ln, x, row+j, w, blank)
			}
		}
	} else if lim(row + chartH/2) {
		printCenter(screen, i18n.T("common.collecting"), x, row+chartH/2, w, blank.Dim(true))
	}
	chartBadge(screen, x, row, w, i18n.T("mem.chart.name"), blank, mclines)
	row += chartH
	if lim(row) {
		i := s.Info
		commitPct := math.NaN()
		if i.CommitLimitKB > 0 {
			commitPct = float64(i.CommittedKB) / float64(i.CommitLimitKB) * 100
		}
		printCenter(screen, fmt.Sprintf(i18n.T("mem.readout"), fmtPct(s.UsedPct), fmtPct0(commitPct)),
			x, row, w, blank)
	}
	row++

	if tableRows > 0 && row < y+h {
		top := s.TopRSS(tableRows)
		lines := procTableLinesMem(top, s.Ready, w, &p.sizer)
		if lim(row) {
			printLine(screen, lines[0], x, row, w, blank.Dim(true))
		}
		row++
		for j := 1; j < len(lines) && lim(row); j++ {
			printLine(screen, lines[j], x, row, w, blank)
			row++
		}
	}
}

// procTableLinesMem mem 页进程表(第 0 行表头): PID 内存 CPU% 进程。
// 进程名放末列, 避免名字宽度变化导致表格跳动。
func procTableLinesMem(ps []mem.Proc, ready bool, totalW int, sz *tableSizer) []string {
	head := []string{"PID", i18n.T("mem.chart.name"), "CPU%", i18n.T("gpu.table.proc")}
	rows := make([][]string, len(ps))
	for i, p := range ps {
		cpuPct := "–"
		if ready && !nan(p.CPUPct) {
			cpuPct = fmtPct(p.CPUPct) + "%"
		}
		rows[i] = []string{strconv.Itoa(p.PID), fmtBytesKB(p.RSSKB), cpuPct, p.Name}
	}
	return procTable(head, rows, totalW, sz, 3)
}

// --- 布局(降级顺序 PRD §5, 排版改版 2026-12) ---------------------------
// 满载行数: cpu = 信息 4 + 空 1 + 曲线 + 说明 + 每核 2×组 + [空 1] + 表头 + 表行
//           mem = 信息 4 + 空 1 + 曲线 + 说明 + 表头 + 表行

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// coreCols 每核网格一组几核: 每格 4 列, 预留i18n.T("cpu.percore")标签 6 列。
func coreCols(w int) int {
	n := (w - 6) / 4
	switch {
	case n >= 16:
		return 16
	case n >= 8:
		return 8
	case n >= 4:
		return 4
	default:
		return 0
	}
}

// cpuLayout 纵向分配与 io 页同款: **曲线拉伸吃掉剩余空间**(高终端下大图),
// 空间不足才按已批顺序压缩: 曲线保底 3 → 砍每核网格 → 进程表收缩 →
// 信息表格截行(≥2); 全砍完仍挤才曲线破例 2(极矮保底)。
// 行账目: 信息 + 空行1 + 曲线 + 说明1 + 网格 + [空行1(网格与表都在时)] + 表头1 + 表行。
// 返回 (信息行, 曲线行, 网格行(偶数), 进程数据行)。
func cpuLayout(h, ncpu, w int) (infoRows, chartH, coreRows, tableRows int) {
	infoRows, tableRows = 4, 8
	if cols := coreCols(w); cols > 0 && ncpu > 0 {
		coreRows = 2 * min((ncpu+cols-1)/cols, 2) // 最多两组, 保证行高可控
	}
	fixed := func() int { // 曲线之外的一切
		n := infoRows + 1 + 1 + coreRows // 信息 + 空行 + 说明 + 网格
		if tableRows > 0 {
			if coreRows > 0 {
				n++ // 网格与表格之间的空行
			}
			n += 1 + tableRows
		}
		return n
	}
	for chartH = h - fixed(); chartH < 3; chartH = h - fixed() {
		switch {
		case coreRows > 0:
			coreRows = 0
		case tableRows > 0:
			tableRows--
		case infoRows > 2:
			infoRows--
		default:
			return infoRows, max(h-fixed(), 2), coreRows, tableRows // 破例 2 保底
		}
	}
	return
}

// memLayout cpuLayout 的无网格版(曲线同样拉伸)。
func memLayout(h int) (infoRows, chartH, tableRows int) {
	infoRows, tableRows = 4, 8
	fixed := func() int {
		n := infoRows + 1 + 1
		if tableRows > 0 {
			n += 1 + tableRows
		}
		return n
	}
	for chartH = h - fixed(); chartH < 3; chartH = h - fixed() {
		switch {
		case tableRows > 0:
			tableRows--
		case infoRows > 2:
			infoRows--
		default:
			return infoRows, max(h-fixed(), 2), tableRows
		}
	}
	return
}
