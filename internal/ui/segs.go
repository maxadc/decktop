// Package ui 基于 tview/tcell 组装 decktop 界面：
// 顶部系统状态框 + Tab 条 + (内置监视页 | 命令输出页)。
// 渲染、尺寸变化、鼠标分发全部交给 tview/tcell，杜绝手工清屏。
package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/uniseg"
)

// Seg 是一段带样式的文本。
type Seg struct {
	Text  string
	Style tcell.Style
}

// 常用样式。
var (
	stDefault = tcell.StyleDefault
	stBold    = stDefault.Bold(true)
	stDim     = stDefault.Dim(true)
	stYellow  = stDefault.Foreground(tcell.ColorYellow)
	stYellowB = stYellow.Bold(true)
	stCyan    = stDefault.Foreground(tcell.ColorDeepSkyBlue)
	stGreen   = stDefault.Foreground(tcell.ColorSeaGreen)
	stRed     = stDefault.Foreground(tcell.ColorTomato)
	stWhiteB  = stDefault.Bold(true)
	stGray    = stDefault.Dim(true)
)

// segsWidth 计算一组片段的显示宽度。
func segsWidth(segs []Seg) int {
	n := 0
	for _, s := range segs {
		n += uniseg.StringWidth(s.Text)
	}
	return n
}

// drawSegs 在 (x, y) 处绘制一行片段，总宽不超过 maxW，可选居中。
func drawSegs(screen tcell.Screen, segs []Seg, x, y, maxW int, center bool) {
	total := segsWidth(segs)
	cx := x
	if center && total < maxW {
		cx = x + (maxW-total)/2
	}
	col := cx
	lim := x + maxW
	for _, s := range segs {
		for _, r := range []rune(s.Text) {
			w := uniseg.StringWidth(string(r))
			if col+w > lim {
				return
			}
			screen.SetContent(col, y, r, nil, s.Style) // 宽字符自动占两格
			col += w
		}
	}
}
