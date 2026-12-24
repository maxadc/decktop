package ui

import (
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/command"
)

// PaneView 把一个托管命令的虚拟屏幕网格逐格渲染到画面(带 SGR 颜色),
// 替代旧 TextView 纯文本方案: iotop/htop 等全屏程序的版式与颜色即所见即所得。
// 每帧现读 Pane 快照(Pane 内部持锁), 无需外部推送。
type PaneView struct {
	*tview.Box
	pane *command.Pane
}

func NewPaneView(p *command.Pane) *PaneView { return &PaneView{Box: tview.NewBox(), pane: p} }

func (v *PaneView) Draw(screen tcell.Screen) {
	v.Box.Draw(screen)
	x, y, w, h := v.GetInnerRect()
	def := tcell.StyleDefault
	// 先整块铺默认底色, 防上一帧残影
	for cy := y; cy < y+h; cy++ {
		for cx := x; cx < x+w; cx++ {
			screen.SetContent(cx, cy, ' ', nil, def)
		}
	}
	rows := v.pane.ViewRows(h)
	for i, row := range rows {
		if y+i >= y+h {
			break
		}
		cx := x
		for _, c := range row {
			if cx >= x+w {
				break
			}
			if c.W == 0 {
				continue // 宽字符续格(已随主格画出)
			}
			st := cellStyle(c)
			r := c.R
			if r == 0 {
				r = ' '
			}
			wd := uniseg.StringWidth(string(r))
			if wd <= 0 {
				wd = 1
			}
			if wd == 1 {
				screen.SetContent(cx, y+i, r, nil, st)
			} else {
				screen.SetContent(cx, y+i, r, nil, st)
				for k := 1; k < wd; k++ { // 续格画空格保样式并压掉脏数据
					if cx+k < x+w {
						screen.SetContent(cx+k, y+i, ' ', nil, st)
					}
				}
			}
			cx += wd
		}
	}
}

// cellStyle 把 command.Cell 的样式转成 tcell.Style。
func cellStyle(c command.Cell) tcell.Style {
	st := tcell.StyleDefault
	if c.Fg != nil {
		st = st.Foreground(ansiColor(c.Fg))
	}
	if c.Bg != nil {
		st = st.Background(ansiColor(c.Bg))
	}
	if c.Attr&command.BoldAttr != 0 {
		st = st.Bold(true)
	}
	if c.Attr&command.FaintAttr != 0 {
		st = st.Dim(true)
	}
	if c.Attr&command.ItalicAttr != 0 {
		st = st.Italic(true)
	}
	if c.Attr&command.UnderlineAttr != 0 {
		st = st.Underline(true)
	}
	if c.Attr&command.BlinkAttr != 0 {
		st = st.Blink(true)
	}
	if c.Attr&command.ReverseAttr != 0 {
		st = st.Reverse(true)
	}
	if c.Attr&command.StrikeAttr != 0 {
		st = st.StrikeThrough(true)
	}
	// HiddenAttr(tcell v2 无隐藏属性)略, 出现频率极低
	return st
}

// ansiColor 映射 x/ansi 颜色模型到 tcell: 16 色直映射(tcell 基础色编号同 ANSI),
// 256 色走调色板, 真彩拆 RGB。
func ansiColor(c ansi.Color) tcell.Color {
	switch v := c.(type) {
	case ansi.BasicColor:
		return tcell.Color(int(v))
	case ansi.IndexedColor:
		return tcell.PaletteColor(int(v))
	case ansi.TrueColor:
		hex := uint32(v)
		return tcell.NewRGBColor(int32(hex>>16&0xff), int32(hex>>8&0xff), int32(hex&0xff))
	default:
		return tcell.ColorDefault
	}
}
