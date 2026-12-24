package ui

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/config"
	"decktop/internal/disk"
	"decktop/internal/i18n"
)

// curveNames 曲线三态的固定文案(PRD io-curve-mode §3.2; U5/U7)。
// 存 key(惰性翻译, 同 gpuChartNames)。
var curveNames = [...]string{"io.curve.active", "io.curve.read", "io.curve.write"}

// zeroSkel 空态骨架: 两点零序列在给定上下界下画出全高空框(刻度+贴轴底线),
// 数据未就绪时占满曲线区, 不再只有一行字/悬空一条线(使用反馈 2026-12-10)。
var zeroSkel = []float64{0, 0}

// IOPage 磁盘 IO 监视页(PRD docs/product/io-tab-prd.md + io-curve-mode-prd.md):
// 上半部为选中盘曲线(v 轮换 活动/读/写, 默认活动), 下半部为一行一盘的表格。
// 选盘: ↑↓ 移焦 + 鼠标点行, 到头不回绕, 默认第一块。
type IOPage struct {
	*tview.Box
	snap   disk.Snapshot
	sel    int
	sizer  tableSizer    // 表格粘滞列宽(跨秒锁定, 零跳动)
	bsizer tableSizer    // 信息带小表格粘滞列宽(与主表格同算法, 独立实例, 用户二调定稿)
	win    time.Duration // 曲线窗口宽(history_size × interval, 随 -i), 供角标/峰标签换算

	curve    int        // 曲线模式 0=活动 1=读 2=写; 页面级记忆, 跨盘/跨页保持(U9)
	axisTop  [3]float64 // 读/写粘滞 Y 轴顶(原始 B/s, 三模式独立记账): 只增不减(U8), 清零触发见 resetAxis
	axisName string     // 粘滞记账所属盘; Draw 时名字不符即清零(拔盘回落/枚举漂移同触发, U10)
	curveTag string     // 最近一帧模式角标后缀(速率模式挂轴单位, 与刻度同源); 测试可见

	// Draw 时记录, 供 HitRow 与超高滚动用
	tblTopY int // 表格数据首行的屏幕行, -1 = 无表格
	tblRows int // 可见数据行数
	selOff  int // 数据窗口顶部的盘序号
}

// NewIOPage 创建 io 页(无边框: 边框/标题由 TabFrame 统一绘制)。
// cfg 用于曲线窗口换算(信息带峰标签与右上角"窗口: 最近N"角标同源, PRD §3.2)。
func NewIOPage(cfg config.Config) *IOPage {
	return &IOPage{Box: tview.NewBox(), tblTopY: -1,
		win: time.Duration(cfg.HistorySize) * cfg.Interval.Duration}
}

// SetSnapshot 更新数据源; 选中盘消失(拔盘)时回落第一块。
func (p *IOPage) SetSnapshot(s disk.Snapshot) {
	p.snap = s
	if p.sel >= len(s.Disks) {
		p.sel, p.selOff = 0, 0
	}
}

// MoveSel 移动选中(+1 下 / -1 上), 到头钳制不回绕。
func (p *IOPage) MoveSel(d int) {
	n := len(p.snap.Disks)
	if n == 0 {
		return
	}
	old := p.sel
	p.sel = min(max(p.sel+d, 0), n-1)
	if p.sel != old {
		p.resetAxis() // 切盘=粘滞轴从头来(U10)
	}
	p.ensureVisible()
}

// Select 直接选中第 i 块盘(鼠标点行)。
func (p *IOPage) Select(i int) {
	if i < 0 || i >= len(p.snap.Disks) {
		return
	}
	if p.sel != i {
		p.resetAxis() // 切盘=粘滞轴从头来(U10)
	}
	p.sel = i
	p.ensureVisible()
}

// Selected 返回当前选中盘序号。
func (p *IOPage) Selected() int { return p.sel }

// CycleCurve v 键轮换曲线类型(PRD io-curve-mode §3.1; U7): 活动→读→写→活动。
// 切入的模式粘滞轴清零重算("切换过来就从头来", U8); 其余模式记账保留。
func (p *IOPage) CycleCurve() {
	p.curve = (p.curve + 1) % len(curveNames)
	p.axisTop[p.curve] = 0
}

// CurveMode/CurveTag 暴露当前模式与最近一帧速率单位后缀(角标文案同源), 供测试断言。
func (p *IOPage) CurveMode() int   { return p.curve }
func (p *IOPage) CurveTag() string { return p.curveTag }

// PageEnter 由 App.SelectTab 到达 io 页时调用(PRD io-curve-mode §3.3/§3.5):
// 粘滞轴整体清零从初始值重算(U10), 曲线模式保持记忆不回默认(U9)。
func (p *IOPage) PageEnter() { p.axisTop = [3]float64{} }

// resetAxis 粘滞轴记账清零(切盘时调用; 拔盘回落由 Draw 的名字哨兵兜底)。
func (p *IOPage) resetAxis() { p.axisTop = [3]float64{} }

// curveSeries 按模式取选中盘曲线序列——三种模式都是原始采样、零平滑(U3):
// 活动=Hist(0–100); 读/写=RatePoint 分量(B/s 原始字节率)。
func (p *IOPage) curveSeries(d disk.Disk) []float64 {
	if p.curve == 0 {
		return p.snap.Hist[d.Name]
	}
	ps := p.snap.Rates[d.Name]
	out := make([]float64, len(ps))
	for i, rp := range ps {
		if p.curve == 1 {
			out[i] = rp.RBps
		} else {
			out[i] = rp.WBps
		}
	}
	return out
}

// rateUnit 速率轴单位换档: 与读数 fmtRate 同一档位口径(同源纪律, PRD §3.3)。
// 档位按粘滞轴顶选择→只随真实新高上抬、永不回落(与粘滞轴同呼吸, 刻度列零横移)。
func rateUnit(top float64) (scale float64, label string) {
	switch {
	case top >= 1024*1024*1024:
		return 1024 * 1024 * 1024, "GB/s"
	case top >= 1024*1024:
		return 1024 * 1024, "MB/s"
	case top >= 1024:
		return 1024, "KB/s"
	default:
		return 1, "B/s"
	}
}

// scaleSeries 换算到轴单位(同单位序列+轴顶才能同刻度); scale=1 省拷贝。
func scaleSeries(vals []float64, scale float64) []float64 {
	if scale == 1 {
		return vals
	}
	out := make([]float64, len(vals))
	for i, v := range vals {
		out[i] = v / scale
	}
	return out
}

// ensureVisible 按最近一次可见行数把选中行滚入窗口。
func (p *IOPage) ensureVisible() {
	v := max(p.tblRows, 1)
	p.selOff = min(p.selOff, p.sel)
	if p.sel >= p.selOff+v {
		p.selOff = p.sel - v + 1
	}
	p.selOff = max(p.selOff, 0)
}

// printLine 以指定样式整行写入(补空格到 width, 使反白覆盖整行)。
func printLine(screen tcell.Screen, s string, x, y, width int, st tcell.Style) {
	c := x
	for _, r := range s {
		cw := uniseg.StringWidth(string(r))
		if c+cw > x+width {
			break
		}
		screen.SetContent(c, y, r, nil, st)
		c += cw
	}
	for ; c < x+width; c++ {
		screen.SetContent(c, y, ' ', nil, st)
	}
}

// printCenter 按显示宽度水平居中。
func printCenter(screen tcell.Screen, s string, x, y, width int, st tcell.Style) {
	pad := max((width-uniseg.StringWidth(s))/2, 0)
	printLine(screen, s, x+pad, y, width-pad, st)
}

// HitRow 把屏幕坐标映射成盘序号; 点在表头/空隙/框外返回 -1。
func (p *IOPage) HitRow(x, y int) int {
	x0, _, w, _ := p.GetRect()
	if p.tblTopY < 0 || x < x0 || x >= x0+w || y < p.tblTopY || y >= p.tblTopY+p.tblRows {
		return -1
	}
	i := p.selOff + (y - p.tblTopY)
	if i >= len(p.snap.Disks) {
		return -1
	}
	return i
}

// Draw 实现 tview.Widget。
func (p *IOPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	_, scrH := screen.Size()
	blank := tcell.StyleDefault

	if !p.snap.HasData() {
		msg, st := i18n.T("io.none"), blank.Dim(true)
		if p.snap.Err != "" {
			msg, st = p.snap.Err, blank.Foreground(tcell.ColorTomato)
		}
		printCenter(screen, msg, x, y+h/2, w, st)
		p.tblTopY, p.tblRows = -1, 0
		return
	}

	chartH, bandH, tableH := ioLayout(h, len(p.snap.Disks))
	p.tblRows = max(tableH-1, 0) // 表头占 1 行
	p.ensureVisible()

	d := p.snap.Disks[p.sel]
	row := y
	if chartH >= 4 {
		// 先清空曲线区+信息带, 避免旧曲线残留
		for i := 0; i < chartH+bandH; i++ {
			if row+i < scrH {
				printLine(screen, "", x, row+i, w, blank)
			}
		}
		human, peakTag := chartWindow(p.win)
		if p.axisName != d.Name { // 选中盘变化(含拔盘回落/枚举漂移/首帧): 粘滞轴整体清零重算(U10)
			p.axisTop, p.axisName = [3]float64{}, d.Name
		}
		vals := p.curveSeries(d) // 按模式选序列; 三种模式均原始采样零平滑(U3)
		got := p.snap.Ready && len(vals) > 0
		var clines []string
		p.curveTag = ""
		switch {
		case p.curve == 0 && got:
			clines = RenderBusyChart(vals, w, chartH)
		case p.curve == 0:
			clines = RenderBusyChart(zeroSkel, w, chartH) // 空态=全高空框(使用反馈 2026-12-10)
		default:
			// 粘滞 Y 轴(PRD io-curve-mode §3.3): 轴顶=历史折叠峰值, 只增不减(U8);
			// 折叠以快照为输入→暂停冻结重画幂等, 恢复首帧只可能上抬不回落(GWT-10)。
			top := p.axisTop[p.curve]
			for _, v := range vals {
				if v > top {
					top = v
				}
			}
			p.axisTop[p.curve] = top
			// 最小轴顶兜底(使用反馈 2026-12-10): 全 0/无历史也占满全区画完整刻度,
			// 不再退化成悬空一条线; 兜底只垫高显示不出现在记账里(新高爬坡语义不变)。
			const rateAxisFloor = 10 // B/s, 整数刻度 0..10, 单位仍 B/s 档
			if top < rateAxisFloor {
				top = rateAxisFloor
			}
			scale, unit := rateUnit(top)
			p.curveTag = " " + unit // 模式角标挂轴单位, 与刻度数值/读数信息带同源
			if !got {
				vals = zeroSkel // 空态=贴轴空骨架
			}
			clines = RenderRateChart(scaleSeries(vals, scale), top/scale, w, chartH)
		}
		for i, ln := range clines {
			if row+i < scrH {
				printLine(screen, ln, x, row+i, w, blank)
			}
		}
		if got {
			if bandH == 3 {
				left := bandLeftCol(clines) // 绘图区起点列: 表格整体挂曲线左端下方(用户定稿 2026-12-08)
				drawBandLeft(screen, p.ioBand(d, p.snap.Rates[d.Name], peakTag, max(w-left, 1)), p.bandHL(), x+left, row+chartH, w-left, scrH, blank)
			}
		} else {
			printCenter(screen, i18n.T("common.collecting"), x, row+chartH/2, w, blank.Dim(true))
		}
		// 模式角标(PRD io-curve-mode §3.2; 2026-12-24 设计约定): 「曲线:」挪左侧
		// 与其他页图名角标同侧(绘图区起点, printAt 只占名称宽); 「窗口:」保持
		// 右上角(与 net 页一致), 各自窄屏放不下整条不出。速率模式挂轴单位。
		left := bandLeftCol(clines)
		modeBadge := i18n.T("io.badge.curve") + i18n.T(curveNames[p.curve]) + p.curveTag
		if left < w && uniseg.StringWidth(modeBadge) <= w-left && row < scrH {
			printAt(screen, modeBadge, x+left, row, x+w, blank.Dim(true))
		}
		badge := i18n.T("common.window") + human
		if bw := uniseg.StringWidth(badge); bw <= w && row < scrH {
			printLine(screen, badge, x+w-bw, row, bw, blank.Dim(true))
		}
		row += chartH + bandH
	}

	// --- 表格 ---
	lines := ioTableLines(p.snap.Disks, p.snap.Ready, w, &p.sizer)
	p.tblTopY = -1
	// 极窄兜底(宽连砍剩两列都放不下时 tableJoin 回 nil, E7 只记录未修的边界):
	// 无行可画就跳过表格区, 不 panic。
	if row < y+h && len(lines) > 0 {
		if row < scrH {
			printLine(screen, lines[0], x, row, w, blank.Dim(true))
		}
		row++
		p.tblTopY = row
		for i := 0; i < p.tblRows; i++ {
			idx := p.selOff + i
			if idx >= len(p.snap.Disks) {
				break
			}
			st := blank
			if idx == p.sel {
				st = blank.Reverse(true)
			}
			if row+i < scrH {
				printLine(screen, lines[idx+1], x, row+i, w, st)
			}
		}
	}
}

// ioLayout 页面纵向分配: 曲线区(含右上角窗口角标)+ 信息带(识别行+读+写共 3 行)
// + 表格; 空间紧凑 = 纯表格; 连表格都不够 = 表格截断(↑↓ 滚动选中)。
// 全表模式(用户验收 2026-12-08): 表格是盘点视图, 纵向空间够时应全列——
// h >= need+13(全表 need 行 + 信息带 3 行 + 曲线保底 10 行都放得下)时
// tableH=need(全部盘可见)、chartH=h-3-need、bandH=3。
// 放不下全表时维持既有降级逻辑一字不改: 信息带新增 2 行由表格区让出
// (PRD io-net-readout §3.4: 曲线 ≥10 行承诺优先于表格行数)——盘数 ≥4 时
// 表格让 2 行、曲线高度与改版前逐位相同; 表格小到让不出(少于 3 行)才压
// 曲线, 且曲线保底 4 行(再不够继续缩表格, 截断滚动是既有语义)。
func ioLayout(h, n int) (chartH, bandH, tableH int) {
	need := n + 1
	switch {
	case h >= need+13: // 全表模式: 表格全列(盘点视图), 曲线仍保底 10 行
		return h - 3 - need, 3, need
	case h >= need+5:
		tableH = max(need-2, min(need, 3))
		chartH = h - 3 - tableH
		if chartH < 4 {
			chartH, tableH = 4, max(h-7, 0)
		}
		return chartH, 3, tableH
	case h >= need:
		return 0, 0, need
	default:
		return 0, 0, max(h, 1)
	}
}

// ioBand 选盘信息带: 识别行(= 现有 Caption, 文本不动)+ 其下 2 行**小表格**
// (形态定稿 2026-12-08, 用户验收后二调)。列 = 方向标签 | 当前值 | 5s均 | <W>峰;
// 其中 5s均/<W>峰 各拆成"标签列+数值列"两列(共 6 列, 无表头行——版式预算仍
// 2 行, 标签列内容恒为i18n.T("io.col.5savg")/i18n.T("io.col.wpeak"), 即 PM 口径里的列名直陈), 峰标签 <W> 由
// chartWindow 同源换算, 随 -i 动态、现状不变。
// 列宽走粘滞 tableSizer(p.bsizer), 与主表格读/写速列**同一算法、不得另写**:
// 历史最宽只增不减——单位换档(339.9 KB/s ↔ 6.7 MB/s)宽度爬坡一次后焊死:
// 标签列与数值列右缘都零横移, 禁止逐秒抖动。
// 行宽不足时**列级降级**(与旧行尾字符截断同序, 升级为整列丢): 先整丢峰组
// (标签列+数值列), 再整丢 5s均组; 方向标签+当前值列永不丢(2 列仍放不下才行尾硬截)。
// 单元格: 数值 fmtRate 自适应 1 位小数, NaN → –(0/– 语义不变); 列间 2 空格
// (tableJoin 项目惯例); 数值列右对齐同主表格。该盘尚无差分历史(未满 2 帧)三读数全 –。
func (p *IOPage) ioBand(d disk.Disk, ps []disk.RatePoint, peakTag string, availW int) []string {
	curR, curW := math.NaN(), math.NaN()
	if len(ps) > 0 {
		curR, curW = d.RBps, d.WBps
	}
	// 识别行尾轮换提示(PRD io-curve-mode §3.6, P1): 行尾硬截时天然先丢(§4 边界)。
	idLine := ioCaption(d, true) + i18n.T("io.hint.v")
	head := []string{"", "", "", "", "", ""} // 不渲染表头; 空串不撑最小宽, 粘滞宽只跟单元格
	// 口径根治: 5s均/峰用后端终值(本地 monitor 算/远程 agent 算, 同源同函数); NaN=旧版回落现算。
	avgR, peakR, avgW, peakW := d.Avg5R, d.PeakR, d.Avg5W, d.PeakW
	// 回落: NaN=未就绪; 0=旧版无终值/空闲——同函数现算结果等价, 混版不显错。
	if mathNaN(avgR) || avgR == 0 {
		avgR = disk.Avg5Read(ps)
	}
	if mathNaN(peakR) || peakR == 0 {
		peakR = disk.PeakRead(ps)
	}
	if mathNaN(avgW) || avgW == 0 {
		avgW = disk.Avg5Write(ps)
	}
	if mathNaN(peakW) || peakW == 0 {
		peakW = disk.PeakWrite(ps)
	}
	rows := [][]string{
		{i18n.T("io.dir.read"), fmtRateDash(curR), i18n.T("io.col.5savg"), fmtRateDash(avgR), peakTag + i18n.T("io.col.peak"), fmtRateDash(peakR)},
		{i18n.T("io.dir.write"), fmtRateDash(curW), i18n.T("io.col.5savg"), fmtRateDash(avgW), peakTag + i18n.T("io.col.peak"), fmtRateDash(peakW)},
	}
	p.bsizer.left, p.bsizer.skip = []int{0, 2, 4}, nil // 标签列左对齐, 数值列右对齐(同主表格惯例)
	p.bsizer.stick(head, rows)
	right := []int{1, 3, 5}
	for _, cols := range []int{6, 4, 2} { // 全量 → 整丢峰组 → 再整丢 5s均组(方向+当前值永留)
		rowsN := make([][]string, len(rows))
		for i, r := range rows {
			rowsN[i] = r[:cols]
		}
		if out, fits := tableJoin(head[:cols], rowsN, -1, right, availW); fits {
			return append([]string{idLine}, out[1:]...)
		}
	}
	out := make([]string, len(rows)) // 极窄: 方向|当前值两列行尾硬截(标签仍不丢)
	for i, r := range rows {
		out[i] = cutWidth(r[0]+"  "+r[1], availW)
	}
	return append([]string{idLine}, out...)
}

// bandHL 信息带加亮行(PRD io-curve-mode §3.6, P1): 读/写模式反白对应读数行
// (反白=项目既有"选中"视觉语言, 同表格选中行); 活动模式无加亮。行序:
// 0=识别行 1=读行 2=写行——加亮只做方向指示, 信息带三行永增减不变位(U2)。
func (p *IOPage) bandHL() int {
	if p.curve >= 1 {
		return p.curve
	}
	return -1
}

// drawBandLeft 信息带三行整组渲染(用户定稿 2026-12-08"改左对齐"): 固定左起列
// 左对齐, 左起列=曲线绘图区起点(调用方按 bandLeftCol 探测后传入 x0), 三行同列,
// 视觉挂在曲线左端下方。行宽超出可用宽从行尾硬截断(读数行已在 ioBand 按
// 峰→5s均整段降级, 识别行超长沿用既有 Caption 行尾硬截行为; 行尾提示随之先丢)。
// hl = 需反白的行下标(-1 无, 曲线模式方向指示, P1)。
func drawBandLeft(screen tcell.Screen, lines []string, hl, x0, y, width, scrH int, st tcell.Style) {
	for i, ln := range lines {
		s := st
		if i == hl {
			s = st.Reverse(true)
		}
		if y+i < scrH {
			printLine(screen, cutWidth(ln, width), x0, y+i, width, s)
		}
	}
}

// ioCaption 曲线说明: "<设备> · <挂载点>  <型号>  <活动%>", 缺项以 – 占位。
func ioCaption(d disk.Disk, ready bool) string {
	mount, model := d.Mount, d.Model
	if mount == "" {
		mount = "–"
	}
	if model == "" {
		model = "–"
	}
	if !ready {
		return fmt.Sprintf("%s · %s  %s", d.Name, mount, model)
	}
	return fmt.Sprintf("%s · %s  %s  %.0f%%", d.Name, mount, model, d.BusyPct)
}

// ioTableLines 生成表格(第 0 行为表头, 之后与 disks 一一对应), 总宽 ≤ totalW。
// 宽度不足时先整列砍掉型号, 仍不足则逐行截断(PRD 状态矩阵: 终端过窄砍型号)。
func ioTableLines(ds []disk.Disk, ready bool, totalW int, sz *tableSizer) []string {
	head := []string{i18n.T("io.col.disk"), i18n.T("io.col.model"), i18n.T("io.col.active"), i18n.T("io.col.resp"), i18n.T("io.col.read"), i18n.T("io.col.write"), i18n.T("common.temp")}
	rows := make([][]string, len(ds))
	for i, d := range ds {
		mount := d.Mount
		if mount == "" {
			mount = "–"
		}
		model := d.Model
		if model == "" {
			model = "–"
		}
		act, resp, r, w := "–", "–", "–", "–"
		if ready {
			act, resp, r, w = fmt.Sprintf("%.0f%%", d.BusyPct), fmtResp(d.RespMs), fmtRate(d.RBps), fmtRate(d.WBps)
		}
		rows[i] = []string{d.Name + " · " + mount, model, act, resp, r, w, fmtTemp(d.Temp)}
	}
	sz.left, sz.skip = []int{0, 1}, nil // 磁盘/型号左对齐, 其余右对齐; 全列粘滞
	sz.stick(head, rows)
	right := []int{2, 3, 4, 5, 6}
	// 窄屏降级: 全列 → 砍型号 → 砍温度(PRD 状态矩阵), 仍不足再硬截断
	for _, drop := range []int{-1, 1, 6} {
		out, fits := tableJoin(head, rows, drop, right, totalW)
		if fits {
			return out
		}
	}
	out, _ := tableJoin(head, rows, 6, right, totalW)
	return out
}

// tableJoin 按列宽排版; dropCol = 宽度不足时优先整列砍掉的列下标(-1 不砍);
// rightCols = 右对齐的列下标。返回 (行, 是否放得下)。
func tableJoin(head []string, rows [][]string, dropCol int, rightCols []int, totalW int) ([]string, bool) {
	keep := make([]int, 0, len(head))
	for i := range head {
		if i != dropCol {
			keep = append(keep, i)
		}
	}
	cols := make([]string, len(keep))
	for k, i := range keep {
		cols[k] = head[i]
	}
	right := map[int]bool{}
	for _, i := range rightCols {
		right[i] = true
	}

	widths := make([]int, len(keep))
	for k := range keep {
		widths[k] = uniseg.StringWidth(cols[k])
	}
	for _, r := range rows {
		for k, ci := range keep {
			if n := uniseg.StringWidth(r[ci]); n > widths[k] {
				widths[k] = n
			}
		}
	}
	total := 0
	for k, wd := range widths {
		total += wd
		if k < len(keep)-1 {
			total += 2
		}
	}
	if total > totalW {
		return nil, false
	}
	pad := func(s string, wd int, isRight bool) string {
		n := uniseg.StringWidth(s)
		gap := strings.Repeat(" ", max(wd-n, 0))
		if isRight {
			return gap + s
		}
		return s + gap
	}
	line := func(cells []string) string {
		var b strings.Builder
		for k, c := range cells {
			if k > 0 {
				b.WriteString("  ")
			}
			b.WriteString(pad(c, widths[k], right[keep[k]]))
		}
		return b.String()
	}
	out := make([]string, 0, len(rows)+1)
	out = append(out, cutWidth(line(cols), totalW))
	for _, r := range rows {
		cells := make([]string, len(keep))
		for k := range keep {
			cells[k] = r[keep[k]]
		}
		out = append(out, cutWidth(line(cells), totalW))
	}
	return out, true
}

// fmtRate 自适应速率: <1KB 取整 B/s, 其余保留 1 位小数。
func fmtRate(bps float64) string {
	switch {
	case bps < 1024:
		return fmt.Sprintf("%.0f B/s", bps)
	case bps < 1024*1024:
		return fmt.Sprintf("%.1f KB/s", bps/1024)
	case bps < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB/s", bps/1024/1024)
	default:
		return fmt.Sprintf("%.1f GB/s", bps/1024/1024/1024)
	}
}

// fmtRateDash 信息带速率读数; NaN(无可信数据)必须显示 –——「–」与「0」
// 是两个不同的产品承诺(0=测得空闲, –=无可信数据, PRD §4 纪律行)。
func fmtRateDash(v float64) string {
	if math.IsNaN(v) {
		return "–"
	}
	return fmtRate(v)
}

// fmtResp 响应时间; 区间无 IO(NaN)必须显示 –(体验红线)。
func fmtResp(ms float64) string {
	if math.IsNaN(ms) {
		return "–"
	}
	return fmt.Sprintf("%.1f", ms)
}

// cutWidth 按显示宽度硬截断(不产生半字符)。
func cutWidth(s string, width int) string {
	if uniseg.StringWidth(s) <= width {
		return s
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		cw := uniseg.StringWidth(string(r))
		if n+cw > width {
			break
		}
		b.WriteRune(r)
		n += cw
	}
	return b.String()
}
