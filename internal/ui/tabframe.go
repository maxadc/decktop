package ui

import (
	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"
)

// TabFrame 页面容器（仿原版）：
//
//	  gpu   iotop                                       第 0 行: Tab 文字块(选中反白块/未选中灰字)
//	╔═════════════════  GPU  ════════════════════╗  第 1 行: 页面框顶边(双线) + 标题
//	║                                               ║
//	╚═══════════════════════════════════════════════╝
//
// Tab 就是一行文字块, 紧接页面框顶边; 页面只有一层框(双线, 同原版)。
type TabFrame struct {
	*tview.Box
	names    []string
	active   int
	title    string
	status   string // Tab 行右侧的状态文字(如 "⏸ 已暂停"), 空则不画
	body     tview.Primitive
	spans    [][2]int // 每个 Tab 文字块的起止列, 供鼠标命中
	row      int      // 最近一次绘制时 Tab 行的屏幕行, 供鼠标命中
	onSelect func(i int)
}

// NewTabFrame 创建容器；onSelect 在用户点击 Tab 时回调。
func NewTabFrame(names []string, body tview.Primitive, onSelect func(i int)) *TabFrame {
	return &TabFrame{Box: tview.NewBox(), names: names, body: body, onSelect: onSelect}
}

// SetActive 切换选中 Tab（0 基）。
func (f *TabFrame) SetActive(i int) {
	if i >= 0 && i < len(f.names) {
		f.active = i
	}
}

// SetNames 运行时更新 Tab 列表(如 hosts 页出现/消失)。复用同一 TabFrame 对象,
// 不重建 root: root Flex 里挂的就是它, 更新后下一帧 Tab 行/鼠标命中即刻生效
// (旧实现 rebuildTabs 换新 frame 而 root 仍持旧指针 → Tab 行不更新)。
func (f *TabFrame) SetNames(names []string) {
	f.names = append(f.names[:0], names...)
	if f.active >= len(f.names) {
		f.active = max(len(f.names)-1, 0)
	}
	f.spans = nil // 下次绘制重算 Tab 命中区
}

// GetActive 返回当前选中 Tab 序号(供测试/断言)。
func (f *TabFrame) GetActive() int { return f.active }

// Names 返回当前 Tab 列表(只读拷贝, 供测试/断言)。
func (f *TabFrame) Names() []string { return append([]string(nil), f.names...) }

// SetTitle 设置框顶居中显示的当前页标题。
func (f *TabFrame) SetTitle(s string) { f.title = s }

// SetStatus 设置 Tab 行右端的状态文字(如 "⏸ 已暂停(空格继续)"), 空清除。
func (f *TabFrame) SetStatus(s string) { f.status = s }

// Title 返回当前页面框标题。
func (f *TabFrame) Title() string { return f.title }

// Hit 把屏幕坐标映射成 Tab 序号；不在 Tab 行上返回 -1。
func (f *TabFrame) Hit(x, y int) int {
	if y != f.row {
		return -1
	}
	for i, s := range f.spans {
		if x >= s[0] && x <= s[1] {
			return i
		}
	}
	return -1
}

// BodyRect 返回 body 区域（供上层同步子进程 PTY 尺寸）。
func (f *TabFrame) BodyRect() (x, y, w, h int) {
	x, y, w, h = f.GetRect()
	if w < 4 || h < 4 {
		return 0, 0, 0, 0
	}
	return x + 1, y + 2, w - 2, h - 3
}

// Draw 实现 tview.Primitive。
func (f *TabFrame) Draw(screen tcell.Screen) {
	x, y, w, h := f.GetRect()
	if w < 4 || h < 4 {
		return
	}
	stLine := tcell.StyleDefault              // 白色框线
	stDim := tcell.StyleDefault.Dim(true)     // 未选中
	stSel := tcell.StyleDefault.Reverse(true) // 选中：反白块

	// 先清出顶部两行（避免旧内容残留）
	for cy := y; cy < y+2; cy++ {
		for cx := x; cx < x+w; cx++ {
			screen.SetContent(cx, cy, ' ', nil, stLine)
		}
	}

	// --- 第 0 行: Tab 文字块（无边框, 缩进两格; 原版此行没有横线）---
	f.row = y
	f.spans = f.spans[:0]
	col := x + 2
	for i, name := range f.names {
		nw := uniseg.StringWidth(name)
		if col+nw+2 > x+w-1 {
			break
		}
		f.spans = append(f.spans, [2]int{col, col + nw + 1})
		st, txt := stDim, stDim
		if i == f.active {
			st, txt = stSel, stSel
		}
		screen.SetContent(col, y, ' ', nil, st)
		c := col + 1
		for _, r := range name {
			cw := uniseg.StringWidth(string(r))
			screen.SetContent(c, y, r, nil, txt)
			c += cw
		}
		screen.SetContent(c, y, ' ', nil, st)
		col = c + 3 // Tab 之间空两格
	}
	if f.status != "" {
		sw := uniseg.StringWidth(f.status)
		if sx := x + w - 1 - sw; sx > col {
			printLine(screen, f.status, sx, y, x+w-1-sx, stDim)
		}
	}

	// --- 第 1 行: 页面框顶边（双线, 带 ╔╗ 角; 标题居中）---
	for cx := x; cx < x+w; cx++ {
		screen.SetContent(cx, y+1, '═', nil, stLine)
	}
	screen.SetContent(x, y+1, '╔', nil, stLine)
	screen.SetContent(x+w-1, y+1, '╗', nil, stLine)
	if f.title != "" {
		tw := uniseg.StringWidth(f.title) + 2
		tx := x + (w-tw)/2
		if tx > x+2 && tx+tw < x+w-2 {
			for cx := tx - 1; cx <= tx+tw; cx++ {
				screen.SetContent(cx, y+1, ' ', nil, stLine)
			}
			c := tx
			for _, r := range f.title {
				cw := uniseg.StringWidth(string(r))
				screen.SetContent(c, y+1, r, nil, tcell.StyleDefault.Bold(true))
				c += cw
			}
		}
	}

	// --- 左、右边与底边（双线）---
	for cy := y + 2; cy < y+h-1; cy++ {
		screen.SetContent(x, cy, '║', nil, stLine)
		screen.SetContent(x+w-1, cy, '║', nil, stLine)
	}
	screen.SetContent(x, y+h-1, '╚', nil, stLine)
	screen.SetContent(x+w-1, y+h-1, '╝', nil, stLine)
	for cx := x + 1; cx < x+w-1; cx++ {
		screen.SetContent(cx, y+h-1, '═', nil, stLine)
	}

	// --- body ---
	bx, by, bw, bh := f.BodyRect()
	f.body.SetRect(bx, by, bw, bh)
	f.body.Draw(screen)
}
