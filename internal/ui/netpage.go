package ui

import (
	"fmt"
	"math"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/config"
	"decktop/internal/i18n"
	"decktop/internal/net"
)

// NetPage 网络监视页(PRD docs/product/net-tab-prd.md):
// 选中网卡的下行/上行两张曲线(纵叠, Chart 页版式)+ 连接数行 + 一行一网卡表格。
// 交互沿用 io 页: ↑↓ 钳制 + 鼠标点行; 默认选中第一块可用(UP)网卡。
type NetPage struct {
	*tview.Box
	snap  net.Snapshot
	sizer tableSizer    // 表格粘滞列宽(跨秒锁定, 零跳动)
	win   time.Duration // 曲线窗口宽(history_size × interval, 随 -i), 供角标/峰标签换算

	sel       int
	defaulted bool // 首份快照已套用"默认选中第一块 UP"
	selOff    int
	tblTopY   int // 表格数据首行屏幕行, -1 = 无表格
	tblRows   int // 可见数据行数
}

// NewNetPage 创建 net 页(无边框: 边框/标题由 TabFrame 统一绘制)。
// cfg 用于曲线窗口换算(两张曲线的角标与峰标签同源, PRD io-net-readout §3.3)。
func NewNetPage(cfg config.Config) *NetPage {
	return &NetPage{Box: tview.NewBox(), tblTopY: -1,
		win: time.Duration(cfg.HistorySize) * cfg.Interval.Duration}
}

// SetSnapshot 更新数据源; 默认选卡 + 选中网卡消失(热插拔)时回落。
func (p *NetPage) SetSnapshot(s net.Snapshot) {
	p.snap = s
	if !p.defaulted && s.HasData() {
		if i := s.FirstUp(); i >= 0 {
			p.sel = i
		}
		p.defaulted = true
	}
	if p.sel >= len(s.Ifaces) {
		p.sel, p.selOff = 0, 0
	}
}

// MoveSel 移动选中(+1 下 / -1 上), 到头钳制不回绕。
func (p *NetPage) MoveSel(d int) {
	n := len(p.snap.Ifaces)
	if n == 0 {
		return
	}
	p.sel = min(max(p.sel+d, 0), n-1)
	p.ensureVisible()
}

// Select 直接选中第 i 块网卡(鼠标点行)。
func (p *NetPage) Select(i int) {
	if i < 0 || i >= len(p.snap.Ifaces) {
		return
	}
	p.sel = i
	p.ensureVisible()
}

// Selected 返回当前选中网卡序号。
func (p *NetPage) Selected() int { return p.sel }

func (p *NetPage) ensureVisible() {
	v := max(p.tblRows, 1)
	p.selOff = min(p.selOff, p.sel)
	if p.sel >= p.selOff+v {
		p.selOff = p.sel - v + 1
	}
	p.selOff = max(p.selOff, 0)
}

// HitRow 把屏幕坐标映射成网卡序号; 点在表头/连接数行/框外返回 -1。
func (p *NetPage) HitRow(x, y int) int {
	x0, _, w, _ := p.GetRect()
	if p.tblTopY < 0 || x < x0 || x >= x0+w || y < p.tblTopY || y >= p.tblTopY+p.tblRows {
		return -1
	}
	i := p.selOff + (y - p.tblTopY)
	if i >= len(p.snap.Ifaces) {
		return -1
	}
	return i
}

// Draw 实现 tview.Widget。
func (p *NetPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	_, scrH := screen.Size()
	blank := tcell.StyleDefault

	if !p.snap.HasData() {
		msg, st := i18n.T("net.none"), blank.Dim(true)
		if p.snap.Err != "" {
			msg, st = p.snap.Err, blank.Foreground(tcell.ColorTomato)
		}
		printCenter(screen, msg, x, y+h/2, w, st)
		p.tblTopY, p.tblRows = -1, 0
		return
	}

	blockD, blockU, conns, tableH := netLayout(h, len(p.snap.Ifaces))
	p.tblRows = max(tableH-1, 0)
	p.ensureVisible()

	n := p.snap.Ifaces[p.sel]
	row := y
	if blockD > 0 {
		for i := 0; i < blockD+blockU+conns; i++ {
			if row+i < scrH {
				printLine(screen, "", x, row+i, w, blank)
			}
		}
		if blockD > 1 {
			row = p.drawChart(screen, x, row, w, blockD, scrH, i18n.T("net.chart.down"), n, p.snap.HistRX[n.Name], n.RBps)
		}
		if blockU > 1 {
			row = p.drawChart(screen, x, row, w, blockU, scrH, i18n.T("net.chart.up"), n, p.snap.HistTX[n.Name], n.TBps)
		}
		if conns > 0 {
			if row < scrH {
				printCenter(screen, fmt.Sprintf("TCP %d · UDP %d", p.snap.TCP, p.snap.UDP), x, row, w, blank.Dim(true))
			}
			row += conns
		}
	}

	// --- 表格 ---
	lines := netTableLines(p.snap.Ifaces, p.snap.Ready, w, &p.sizer)
	p.tblTopY = -1
	if row < y+h {
		if row < scrH {
			printLine(screen, lines[0], x, row, w, blank.Dim(true))
		}
		row++
		p.tblTopY = row
		for i := 0; i < p.tblRows; i++ {
			idx := p.selOff + i
			if idx >= len(p.snap.Ifaces) {
				break
			}
			st := blank
			if p.snap.Ifaces[idx].Down {
				st = blank.Dim(true) // 断线网卡整行灰显
			}
			if idx == p.sel {
				st = blank.Reverse(true) // 选中优先于灰显
			}
			if row+i < scrH {
				printLine(screen, lines[idx+1], x, row+i, w, st)
			}
		}
	}
}

// drawChart 画一块"曲线 + 说明行"区块(blockH 含说明行), 返回新的当前行。
// 说明行原地扩展为三读数 `下行 · eno1  8.4 MB/s · 5s均 6.2 · 2min峰 94`
// (PRD io-net-readout §3.3), 左起列=该图绘图区起点、挂曲线左端下方
// (用户定稿 2026-12-08"左对齐", 同 io 页); 曲线区右上角加窗口角标, 曲线原始
// 不平滑; DOWN 网卡信息带三读数整体 –(沿用现行 – 语义, 不显示脏 0)。
func (p *NetPage) drawChart(screen tcell.Screen, x, y, w, blockH, scrH int, label string, n net.Iface, ps []net.RatePoint, cur float64) int {
	chartH := blockH - 1
	human, peakTag := chartWindow(p.win)
	var clines []string
	if p.snap.Ready && len(ps) > 0 {
		vals := net.Vals(ps)
		div, unit := pickUnit(maxOfF(vals))
		scaled := make([]float64, len(vals))
		for i, v := range vals {
			scaled[i] = v / div
		}
		clines = RenderPlot(scaled, 0, 10, nil, "line", w, chartH)
		for i, ln := range clines {
			if y+i < scrH {
				printLine(screen, ln, x, y+i, w, tcell.StyleDefault)
			}
		}
		if y+chartH < scrH {
			// 口径根治: 5s均/峰用后端终值(两端同源); NaN=旧版回落现算。
			avgS, peakS := n.Avg5Down, n.PeakDown
			if label == i18n.T("net.chart.up") {
				avgS, peakS = n.Avg5Up, n.PeakUp
			}
			if mathNaN(avgS) || avgS == 0 { // 回落同 io: 0=旧版/空闲, 现算等价
				avgS = net.Avg5(ps)
			}
			if mathNaN(peakS) || peakS == 0 {
				peakS = net.Peak(ps)
			}
			curS := fmtRateDash(cur)
			if n.Down {
				curS, avgS, peakS = "–", math.NaN(), math.NaN() // – 语义=NaN, fmtRateDash 渲染
			}
			txt := fmt.Sprintf(i18n.T("net.readout"), label, n.Name, curS, fmtRateDash(avgS), peakTag, fmtRateDash(peakS))
			if !n.Down {
				if _, curUnit := pickUnit(cur); curUnit != unit {
					txt += i18n.T("net.axis") + unit + ")" // 当前值与纵轴不同档时标注轴单位
				}
			}
			left := bandLeftCol(clines) // 各挂各图左端下方, 超宽从行尾硬截
			printLine(screen, txt, x+left, y+chartH, w-left, tcell.StyleDefault)
		}
	} else {
		printCenter(screen, i18n.T("common.collecting"), x, y+chartH/2, w, tcell.StyleDefault.Dim(true))
	}
	// 曲线区右上角窗口角标(后画压曲线; 窄到放不下则不出)
	badge := i18n.T("common.window") + human
	if bw := uniseg.StringWidth(badge); bw <= w && y < scrH {
		printLine(screen, badge, x+w-bw, y, bw, tcell.StyleDefault.Dim(true))
	}
	// 左上角名称角标(house style: 下行/上行; 压最上层)
	chartBadge(screen, x, y, w, label, tcell.StyleDefault, clines)
	return y + blockH
}

// netLayout 纵向分配: 表格优先(容量下限 6 行), 曲线区块(图+说明行, 各 ≥5)两级降级:
// 双图 → 仅下行 → 纯表格(PRD §4"高度不足")。返回值均含各自的说明行。
func netLayout(h, n int) (blockD, blockU, conns, tableH int) {
	table := max(n+1, 6)
	rem := h - 1 - table // 预留连接数行
	switch {
	case rem >= 10:
		blockD = rem / 2
		blockU = rem - blockD
	case rem >= 5:
		blockD = rem
	default:
		tableH = max(h-1, 1)
	}
	if tableH == 0 {
		tableH = table
	}
	return blockD, blockU, 1, tableH
}

// pickUnit 选曲线纵轴单位: 数值除以 div 后落在 1~1024 档, 单位写进说明行。
func pickUnit(peak float64) (div float64, unit string) {
	switch {
	case peak >= 1024*1024*1024:
		return 1024 * 1024 * 1024, "GB/s"
	case peak >= 1024*1024:
		return 1024 * 1024, "MB/s"
	case peak >= 1024:
		return 1024, "KB/s"
	default:
		return 1, "B/s"
	}
}

func maxOfF(vals []float64) float64 {
	best := 0.0
	for _, v := range vals {
		if v > best {
			best = v
		}
	}
	return best
}

// netTableLines 表格(第 0 行表头, 之后与 ifaces 对应), 总宽 ≤ totalW。
// 宽度不足先砍 IP 列(状态后缀附在网卡列, 速率列永不砍, PRD §4)。
func netTableLines(nifs []net.Iface, ready bool, totalW int, sz *tableSizer) []string {
	head := []string{i18n.T("net.col.nic"), "IP", i18n.T("net.chart.down"), i18n.T("net.chart.up")}
	rows := make([][]string, len(nifs))
	for i, n := range nifs {
		name := n.Name
		if n.Down {
			name += " · DOWN"
		}
		ip := n.IP
		if ip == "" {
			ip = "–"
		}
		rx, tx := "–", "–"
		if ready && !n.Down {
			rx, tx = fmtRate(n.RBps), fmtRate(n.TBps)
		}
		rows[i] = []string{name, ip, rx, tx}
	}
	sz.left, sz.skip = []int{0, 1}, nil // 网卡/IP 左对齐, 速率右对齐; 全列粘滞
	sz.stick(head, rows)
	for _, drop := range []int{-1, 1} {
		if out, fits := tableJoin(head, rows, drop, []int{2, 3}, totalW); fits {
			return out
		}
	}
	out, _ := tableJoin(head, rows, 1, []int{2, 3}, totalW)
	return out
}
