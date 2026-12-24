// P1 remote-web-prd §3.5 主机总览页(红线1 离线置灰+过期 N / 红线2 状态隔离由
// 每主机独立页面实例承担)。约束对照: U16(多主机同屏), GWT-R6。
// HostsPage 只做行渲染/选中/命中; 行内容由 App 每帧经 RowsFunc 现编(状态实时)。
package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// HostLine 是总览页一行(预格式化文本+置灰标记)。
type HostLine struct {
	Text string
	Dim  bool // 离线置灰(红线1)
}

// HostsPage 主机总览页: 一行一主机, ↑↓ 钳制选中, 鼠标点行同 io/net 页语义。
type HostsPage struct {
	*tview.Box
	rows     []HostLine
	sel      int
	tblTopY  int
	tblRows  int
	selOff   int
	RowsFunc func(w int) []HostLine // Draw 前回调取最新行(App 注入; w=可见内宽, 供列降级)
	// HelpCustom 非空时代替底部默认键位帮助(如持久化失败提示)。
	HelpCustom string
}

func NewHostsPage() *HostsPage {
	return &HostsPage{Box: tview.NewBox(), tblTopY: -1}
}

func (p *HostsPage) SetLines(lines []HostLine) {
	p.rows = lines
	if p.sel == 0 && len(lines) > 1 {
		p.sel = 1 // 默认选本机行(第 0 行是表头, 不可选)
	}
	if p.sel >= len(lines) {
		p.sel = max(len(lines)-1, 1)
	}
	p.ensureVisible()
}

// MoveSel: 第 0 行是表头(不可选), 上下界钳制在 [1, len-1]。
func (p *HostsPage) MoveSel(d int) {
	if len(p.rows) == 0 {
		return
	}
	p.sel = min(max(p.sel+d, 1), len(p.rows)-1)
	p.ensureVisible()
}

// Select: 行 0(表头)不可选。
func (p *HostsPage) Select(i int) {
	if i <= 0 || i >= len(p.rows) {
		return
	}
	p.sel = i
	p.ensureVisible()
}

func (p *HostsPage) Selected() int { return p.sel }

func (p *HostsPage) ensureVisible() {
	if p.tblRows <= 0 {
		return // 布局未知(未 Draw)时不动滚动, 否则 selOff 会被算成 1 滚丢表头
	}
	v := max(p.tblRows, 1)
	p.selOff = min(p.selOff, p.sel)
	if p.sel >= p.selOff+v {
		p.selOff = p.sel - v + 1
	}
	p.selOff = max(p.selOff, 0)
}

// HitRow 屏幕坐标 → 行号; 框外返回 -1。
func (p *HostsPage) HitRow(x, y int) int {
	x0, _, w, _ := p.GetRect()
	if p.tblTopY < 0 || x < x0 || x >= x0+w || y < p.tblTopY || y >= p.tblTopY+p.tblRows {
		return -1
	}
	i := p.selOff + (y - p.tblTopY)
	if i >= len(p.rows) {
		return -1
	}
	return i
}

// Draw 实现 tview.Widget: 逐行绘制, 选中行反白, 离线行置灰。
func (p *HostsPage) Draw(screen tcell.Screen) {
	p.Box.Draw(screen)
	x, y, w, h := p.GetInnerRect()
	if p.RowsFunc != nil {
		p.SetLines(p.RowsFunc(w))
	}
	blank := tcell.StyleDefault
	// 底部留一行键位帮助(远程连接帮助: a/d/r/Enter/Esc)。
	helpY := y + h - 1
	p.tblTopY, p.tblRows = y, h-1
	p.ensureVisible()

	if len(p.rows) == 0 {
		printCenter(screen, "暂无远程主机 (a 添加)", x, y+(h-1)/2, w, blank.Dim(true))
	} else {
		for i, ln := range p.rows {
			row := y + (i - p.selOff)
			if row < y || row >= helpY {
				continue
			}
			st := blank
			switch {
			case i == p.sel:
				st = st.Reverse(true)
			case ln.Dim:
				st = st.Dim(true)
			}
			drawRunes(screen, ln.Text, x, row, w, st)
		}
	}
	help := "↑↓ 选行 · Enter/双击 钻取 · a 添加 · d 删除 · r 重试 · Esc 返回"
	if p.HelpCustom != "" {
		help = p.HelpCustom
	}
	drawRunes(screen, help, x, helpY, w, blank.Dim(true))
}

// drawRunes 把文本按 rune 宽度画进 [x,x+w) 行, 超出截断, 尾补空格清残留。
func drawRunes(screen tcell.Screen, s string, x, y, w int, st tcell.Style) {
	cx := x
	for _, r := range s {
		rw := uniseg.StringWidth(string(r))
		if rw < 1 {
			rw = 1
		}
		if cx+rw > x+w {
			break
		}
		for i := 0; i < rw; i++ {
			ch := rune(' ')
			if i == 0 {
				ch = r
			}
			screen.SetContent(cx+i, y, ch, nil, st)
		}
		cx += rw
	}
	for ; cx < x+w; cx++ {
		screen.SetContent(cx, y, ' ', nil, st)
	}
}
