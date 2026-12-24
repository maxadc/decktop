package command

import (
	"fmt"

	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"
)

// screen.go 是命令页的全屏终端仿真核心（tmux 同构架构）：
// x/ansi 状态机解析器 → 虚拟屏幕网格(h×w 格, 每格 rune+颜色) → UI 逐格渲染。
// iotop/htop 这类 curses 全屏程序的"光标上移覆写"从此落在网格里原地生效,
// 不再退化成追加乱行。行式日志程序的行为(滚出屏底进回滚缓冲)保持不变。

// --- 样式模型(command 包不依赖 tcell, UI 侧负责转换) ------------------

// AttrMask 是 SGR 显示属性的位掩码。
type AttrMask uint8

const (
	BoldAttr AttrMask = 1 << iota
	FaintAttr
	ItalicAttr
	UnderlineAttr
	BlinkAttr
	ReverseAttr
	HiddenAttr
	StrikeAttr
)

// Cell 是一个屏幕格。W=1 普通字符, 2 宽字符, 0 宽字符续格(R=0)。
// Fg/Bg 用 x/ansi 颜色模型(BasicColor/IndexedColor/TrueColor), nil = 默认。
type Cell struct {
	R    rune
	W    int
	Fg   ansi.Color
	Bg   ansi.Color
	Attr AttrMask
}

func blankAt(pen Cell) Cell { return Cell{R: ' ', W: 1, Fg: pen.Fg, Bg: pen.Bg} }

func blankRow(w int, pen Cell) []Cell {
	row := make([]Cell, w)
	for i := range row {
		row[i] = blankAt(pen)
	}
	return row
}

func blankRowN(w int) []Cell { return blankRow(w, Cell{}) }

func cloneRow(row []Cell) []Cell { return append([]Cell(nil), row...) }

func rowBlank(row []Cell) bool {
	for _, c := range row {
		if c.R != ' ' && c.R != 0 {
			return false
		}
	}
	return true
}

// --- 虚拟屏幕 -----------------------------------------------------------

// Screen 是一台 h×w 的字符终端。非并发安全: 由 Pane.mu 罩住。
type Screen struct {
	w, h int

	grid          [][]Cell // 当前画面(main 或 alt)
	main, altGrid [][]Cell
	alt           bool // alt-screen(?1049/?1047) 激活中, 滚出的行不进回滚

	top, bot       int // DECSTBM 滚动区(闭区间), 默认全屏
	x, y           int // 光标(0 基, 恒钳制在界内)
	savedX, savedY int
	mcx, mcy       int // 进入 alt 前保存的主屏光标

	pen       Cell // 当前画笔(只取 Fg/Bg/Attr)
	wrapPend  bool // xterm 延迟换行标记
	autowrap  bool // DECAWM(?7)
	CursorVis bool // DECTCEM(?25), UI 可忽略

	// 子程序自己请求的鼠标上报模式(xterm 私有模式), UI 据此决定是否透传:
	// mouseBits 按位记录 ?1000/?1002/?1003 是否置位(高层级隐含低层级的点击上报);
	// mouseSGR = ?1006 用 SGR 坐标编码(否则用经典 X10 编码)。
	mouseBits uint8
	mouseSGR  bool

	sb    [][]Cell // 回滚缓冲(屏底滚出的主屏行)
	sbMax int
	tail  [][]Cell // 屏幕内容之后的注入行(退出横幅等, 恒排在网格之后)

	// Reply 回应终端查询(6n/c/DECRQM)。由 Pane 注入(写 PTY master)。
	Reply func(s string)
}

// NewScreen 创建仿真器; sbMax ≤ 0 用默认 500 行回滚。初始 0×0, 由 Resize 激活。
func NewScreen(sbMax int) *Screen {
	if sbMax <= 0 {
		sbMax = 500
	}
	return &Screen{sbMax: sbMax, autowrap: true, CursorVis: true, top: 0, bot: -1}
}

// NewParser 返回接好线的 x/ansi 解析器: 字节流直接驱动本 Screen。
func (s *Screen) NewParser() *ansi.Parser {
	p := ansi.NewParser()
	p.SetHandler(ansi.Handler{
		Print:     s.Print,
		Execute:   s.Execute,
		HandleCsi: s.csi,
		HandleEsc: s.esc,
	})
	return p
}

// Resize 重设网格尺寸, 保留现有内容(左上对齐裁剪), 钳制光标与滚动区。
func (s *Screen) Resize(w, h int) {
	w, h = max(w, 1), max(h, 1)
	if s.grid != nil && w == s.w && h == s.h {
		return
	}
	s.w, s.h = w, h
	s.main = resizeGrid(s.main, w, h)
	s.altGrid = resizeGrid(s.altGrid, w, h)
	s.grid = pick(s.alt, s.altGrid, s.main)
	s.top, s.bot = 0, h-1
	s.wrapPend = false
	s.clamp()
}

func pick(alt bool, a, m [][]Cell) [][]Cell {
	if alt {
		return a
	}
	return m
}

// resizeGrid 把旧网格复制进 w×h 新网格: 左上对齐, 超出裁剪、不足补空行。
func resizeGrid(old [][]Cell, w, h int) [][]Cell {
	if old == nil {
		old = [][]Cell{}
	}
	g := make([][]Cell, h)
	for y := range g {
		g[y] = blankRowN(w)
		if y < len(old) {
			copy(g[y], old[y][:min(len(old[y]), w)])
		}
	}
	return g
}

// --- 写入原语 -----------------------------------------------------------

// Print 写入一个可打印字符(处理延迟换行与宽字符)。
func (s *Screen) Print(r rune) {
	if s.w == 0 {
		return
	}
	w := uniseg.StringWidth(string(r))
	if w <= 0 {
		return // 独立零宽字符简化丢弃
	}
	if s.wrapPend {
		s.wrapPend = false
		s.x = 0
		s.lineFeed()
	}
	if s.x+w > s.w { // 宽字符放不下整行 → 先搬到下行行首
		s.x = 0
		s.lineFeed()
	}
	row := s.grid[s.y]
	row[s.x] = Cell{R: r, W: w, Fg: s.pen.Fg, Bg: s.pen.Bg, Attr: s.pen.Attr}
	if w == 2 && s.x+1 < s.w {
		row[s.x+1] = Cell{W: 0, Bg: s.pen.Bg, Attr: s.pen.Attr & ReverseAttr}
	}
	s.x += w
	if s.x >= s.w {
		s.x = s.w - 1
		if s.autowrap {
			s.wrapPend = true
		}
	}
}

// Execute 处理 C0 控制符。
func (s *Screen) Execute(b byte) {
	switch b {
	case '\n':
		s.lineFeed()
	case '\r':
		s.x = 0
		s.wrapPend = false
	case '\b':
		if s.x > 0 {
			s.x--
		}
		s.wrapPend = false
	case '\t':
		nx := (s.x/8 + 1) * 8
		s.x = min(nx, s.w-1)
		s.wrapPend = false
	default: // BEL/ENQ 等忽略
	}
}

// lineFeed: 未到屏底只下移; 屏底则滚动区上滚一行(全屏主屏时屏顶行入回滚)。
func (s *Screen) lineFeed() {
	if s.h == 0 {
		return
	}
	if s.y < s.bot {
		s.y++
		return
	}
	s.scrollUp(s.top, s.bot, 1)
}

func (s *Screen) scrollUp(top, bot, n int) {
	for ; n > 0; n-- {
		if top == 0 && bot == s.h-1 && !s.alt {
			s.pushSB(s.grid[0])
		}
		copy(s.grid[top:bot], s.grid[top+1:bot+1])
		s.grid[bot] = blankRow(s.w, s.pen)
	}
}

func (s *Screen) scrollDown(top, bot, n int) {
	for ; n > 0; n-- {
		copy(s.grid[top+1:bot+1], s.grid[top:bot])
		s.grid[top] = blankRow(s.w, s.pen)
	}
}

func (s *Screen) pushSB(row []Cell) {
	s.sb = append(s.sb, cloneRow(row))
	if n := len(s.sb); n > s.sbMax {
		s.sb = s.sb[n-s.sbMax:]
	}
}

func (s *Screen) fillRow(row []Cell, from, to int) {
	for i := from; i < to && i < len(row); i++ {
		row[i] = blankAt(s.pen)
	}
}

func (s *Screen) eraseLine(m int) {
	switch m {
	case 0:
		s.fillRow(s.grid[s.y], s.x, s.w)
	case 1:
		s.fillRow(s.grid[s.y], 0, s.x+1)
	case 2:
		s.fillRow(s.grid[s.y], 0, s.w)
	}
}

func (s *Screen) eraseDisplay(m int) {
	switch m {
	case 0:
		s.eraseLine(0)
		for j := s.y + 1; j < s.h; j++ {
			s.fillRow(s.grid[j], 0, s.w)
		}
	case 1:
		s.eraseLine(1)
		for j := 0; j < s.y; j++ {
			s.fillRow(s.grid[j], 0, s.w)
		}
	case 2:
		for j := 0; j < s.h; j++ {
			s.fillRow(s.grid[j], 0, s.w)
		}
	case 3:
		s.sb = s.sb[:0] // 清回滚缓冲(ED 3)
	}
}

func (s *Screen) clamp() {
	s.x = min(max(s.x, 0), max(s.w-1, 0))
	s.y = min(max(s.y, 0), max(s.h-1, 0))
}

func (s *Screen) setTopBot(t, b int) {
	s.top, s.bot = max(t, 0), min(b, s.h-1)
	if s.top >= s.bot {
		s.top, s.bot = 0, s.h-1
	}
}

// --- CSI ----------------------------------------------------------------

// csi 分发 CSI 序列。cmd 编码: 末字节 | 私有前缀(<<?=>) <<8 | 中间字节 <<16。
func (s *Screen) csi(cmd ansi.Cmd, params ansi.Params) {
	final := byte(cmd & 0xff)
	priv := byte((cmd >> 8) & 0xff)
	inter := byte((cmd >> 16) & 0xff)
	p1 := pdef(params, 0, 1)

	switch final {
	case 'A':
		s.y = max(s.y-max(p1, 1), s.top)
	case 'B':
		s.y = min(s.y+max(p1, 1), s.bot)
	case 'C':
		s.x = min(s.x+max(p1, 1), s.w-1)
	case 'D':
		s.x = max(s.x-max(p1, 1), 0)
	case 'E':
		s.y, s.x = min(s.y+max(p1, 1), s.bot), 0
	case 'F':
		s.y, s.x = max(s.y-max(p1, 1), s.top), 0
	case 'G', 'd':
		if final == 'G' {
			s.x = min(p1-1, s.w-1)
		} else {
			s.y = min(p1-1, s.h-1)
		}
	case 'H', 'f':
		s.y = min(max(pdef(params, 0, 1)-1, 0), s.h-1)
		s.x = min(max(pdef(params, 1, 1)-1, 0), s.w-1)
	case 'J':
		s.eraseDisplay(pdef(params, 0, 0))
	case 'K':
		s.eraseLine(pdef(params, 0, 0))
	case 'L':
		s.scrollDown(s.y, s.bot, max(p1, 1)) // IL: 在光标行插入空行
	case 'M':
		s.scrollUp(s.y, s.bot, max(p1, 1)) // DL
	case '@':
		s.insertChars(max(p1, 1))
	case 'P':
		s.deleteChars(max(p1, 1))
	case 'S':
		s.scrollUp(s.top, s.bot, max(p1, 1))
	case 'T':
		s.scrollDown(s.top, s.bot, max(p1, 1))
	case 'r':
		s.setTopBot(pdef(params, 0, 1)-1, pdef(params, 1, s.h)-1)
		s.x, s.y = 0, s.top
	case 'm':
		s.sgr(params)
	case 's':
		s.savedX, s.savedY = s.x, s.y
	case 'u':
		s.x, s.y = s.savedX, s.savedY
		s.clamp()
	case 'h', 'l':
		s.mode(params, final == 'h', priv)
		return // mode 不动 wrapPend
	case 'n':
		s.dsr(p1)
	case 'c':
		s.replyDA(priv)
	case 'p':
		if inter == '$' && priv == '?' { // DECRQM: 按 xterm 规范逐模式应答
			var resp string
			for i := range params {
				m := pdef(params, i, 0)
				set, known := s.modeState(m)
				if !known {
					continue
				}
				pu := 11 // 认识但未置位
				if set {
					pu = 10 // 已置位
				}
				resp += fmt.Sprintf("\x1b[?%d;%d$y", m, pu)
			}
			if resp != "" {
				s.reply(resp)
			}
		}
	}
	s.wrapPend = false
}

// scrollDownAt/Up 复用: IL/DL 的区间滚动(屏顶入回滚的条件由 scrollUp 判定)。

func (s *Screen) insertChars(n int) {
	row := s.grid[s.y]
	if s.x+n >= s.w {
		s.fillRow(row, s.x, s.w)
		return
	}
	copy(row[s.x+n:], row[s.x:s.w-n])
	s.fillRow(row, s.x, s.x+n)
}

func (s *Screen) deleteChars(n int) {
	row := s.grid[s.y]
	if s.x+n >= s.w {
		s.fillRow(row, s.x, s.w)
		return
	}
	copy(row[s.x:], row[s.x+n:])
	s.fillRow(row, s.w-n, s.w)
}

// sgr 解析 SGR 参数并更新画笔(颜色 + 属性; 38/48 支持 ;5n 与 ;2;r;g;b, 含 : 子参)。
func (s *Screen) sgr(params ansi.Params) {
	if len(params) == 0 {
		s.pen = Cell{}
		return
	}
	for i := 0; i < len(params); i++ {
		v := pdef(params, i, 0)
		switch {
		case v == 0:
			s.pen = Cell{}
		case v == 1:
			s.pen.Attr |= BoldAttr
		case v == 2:
			s.pen.Attr |= FaintAttr
		case v == 3:
			s.pen.Attr |= ItalicAttr
		case v == 4:
			s.pen.Attr |= UnderlineAttr
		case v == 5, v == 6:
			s.pen.Attr |= BlinkAttr
		case v == 7:
			s.pen.Attr |= ReverseAttr
		case v == 8:
			s.pen.Attr |= HiddenAttr
		case v == 9:
			s.pen.Attr |= StrikeAttr
		case v >= 21 && v <= 29: // 关属性组: 21/22 粗体, 23 斜, 24 下划, 25 闪, 27 反, 28 隐, 29 删
			off := map[int]AttrMask{21: BoldAttr, 22: BoldAttr | FaintAttr, 23: ItalicAttr, 24: UnderlineAttr,
				25: BlinkAttr, 27: ReverseAttr, 28: HiddenAttr, 29: StrikeAttr}[v]
			s.pen.Attr &^= off
		case v >= 30 && v <= 37:
			s.pen.Fg = ansi.BasicColor(v - 30)
		case v == 38:
			c, n := extColor(params, i+1)
			s.pen.Fg = c
			i += n
		case v == 39:
			s.pen.Fg = nil
		case v >= 40 && v <= 47:
			s.pen.Bg = ansi.BasicColor(v - 40)
		case v == 48:
			c, n := extColor(params, i+1)
			s.pen.Bg = c
			i += n
		case v == 58:
			_, n := extColor(params, i+1) // 下划线颜色: 解析但忽略
			i += n
		case v == 59:
			// 下划线颜色回默认, 忽略
		case v >= 90 && v <= 97:
			s.pen.Fg = ansi.BasicColor(v - 90 + 8)
		case v >= 100 && v <= 107:
			s.pen.Bg = ansi.BasicColor(v - 100 + 8)
		}
	}
}

// extColor 从 j 处读 5;n 或 2;r;g;b(含 : 子参数形态), 返回颜色与消耗的参数个数。
func extColor(params ansi.Params, j int) (ansi.Color, int) {
	if j >= len(params) {
		return nil, 0
	}
	switch pdef(params, j, 0) {
	case 5:
		if j+1 < len(params) {
			return ansi.IndexedColor(pdef(params, j+1, 0) & 0xff), 2
		}
		return nil, 1
	case 2:
		if j+3 < len(params) {
			r, g, b := uint32(pdef(params, j+1, 0)), uint32(pdef(params, j+2, 0)), uint32(pdef(params, j+3, 0))
			return ansi.TrueColor(r<<16 | g<<8 | b), 4
		}
		return nil, 1
	default:
		return nil, 1
	}
}

func (s *Screen) mode(params ansi.Params, on bool, priv byte) {
	if priv != '?' {
		return
	}
	for i := range params {
		switch pdef(params, i, 0) {
		case 7:
			s.autowrap = on
		case 25:
			s.CursorVis = on
		case 47, 1047:
			s.altScreen(on, false)
		case 1049:
			s.altScreen(on, true)
		case 1000:
			setBit(&s.mouseBits, 0, on)
		case 1002:
			setBit(&s.mouseBits, 1, on)
		case 1003:
			setBit(&s.mouseBits, 2, on)
		case 1006:
			s.mouseSGR = on
		}
	}
}

func setBit(v *uint8, bit uint, on bool) {
	if on {
		*v |= 1 << bit
	} else {
		*v &^= 1 << bit
	}
}

// MouseLevel 返回子程序请求的鼠标上报级别: 0=不上报, 1=点击(?1000),
// 2=拖拽(?1002), 3=任意移动(?1003)。高优先级模式隐含点击上报。
func (s *Screen) MouseLevel() int {
	switch {
	case s.mouseBits&(1<<2) != 0:
		return 3
	case s.mouseBits&(1<<1) != 0:
		return 2
	case s.mouseBits&1 != 0:
		return 1
	default:
		return 0
	}
}

// MouseSGR 报告子程序是否请求 ?1006 SGR 坐标编码(false 则用经典 X10)。
func (s *Screen) MouseSGR() bool { return s.mouseSGR }

// modeState 报告 ?-模式的当前值与本仿真器是否认识它(DECRQM 应答依据)。
// 认识但行为未全仿真的(如 ?1005/?1015 旧编码)答"未置位", 程序可自行选择。
// vim 等程序靠此应答决定是否启用 xterm 鼠标, 应答不当会导致鼠标整体失效。
func (s *Screen) modeState(m int) (set, known bool) {
	switch m {
	case 1, 12, 66, 67: // 键盘键/光标闪烁/数字键盘类: 恒关但认识
		return false, true
	case 7:
		return s.autowrap, true
	case 25:
		return s.CursorVis, true
	case 47, 1047, 1049:
		return s.alt, true
	case 1000:
		return s.mouseBits&1 != 0, true
	case 1002:
		return s.mouseBits&(1<<1) != 0, true
	case 1003:
		return s.mouseBits&(1<<2) != 0, true
	case 1006:
		return s.mouseSGR, true
	case 1001, 1005, 1015, 1025: // 认识但不启用: 答"未置位"让程序改用主流编码
		return false, true
	case 1048:
		return true, true
	case 2004, 2026:
		return false, true
	}
	return false, false
}

// altScreen 进出备用屏幕。saveMain=true 对应 ?1049(退出恢复主屏+光标);
// false 对应 ?47/?1047(主屏保持原样)。alt 期间滚出的行不进回滚缓冲。
func (s *Screen) altScreen(on, saveMain bool) {
	if on && !s.alt {
		s.mcx, s.mcy = s.x, s.y
		s.alt = true
		s.grid = s.altGrid
		s.x, s.y = 0, 0
		if !saveMain { // 1047: 主屏内容保留在 alt 里(简单处理为不清)
			s.mcx, s.mcy = 0, 0
		}
	} else if !on && s.alt {
		s.alt = false
		s.grid = s.main
		if saveMain {
			s.x, s.y = s.mcx, s.mcy
		} else {
			s.x, s.y = 0, 0
		}
		s.clamp()
	}
	s.top, s.bot = 0, s.h-1
	s.wrapPend = false
}

func (s *Screen) dsr(p int) {
	switch p {
	case 6:
		s.reply(fmt.Sprintf("\x1b[%d;%dR", s.y+1, s.x+1))
	case 5:
		s.reply("\x1b[0n")
	}
}

func (s *Screen) replyDA(priv byte) {
	if priv == '>' {
		s.reply("\x1b[>1;10;0c") // DA2: VT100 带高级键盘
		return
	}
	s.reply("\x1b[?62;22c") // DA1: VT220 级, 支持彩色
}

func (s *Screen) reply(str string) {
	if s.Reply != nil {
		s.Reply(str)
	}
}

// --- ESC ----------------------------------------------------------------

// esc 分发 ESC 简单序列(cmd 末字节: M/D/E/7/8, 字符集指定等落到 default 忽略)。
func (s *Screen) esc(cmd ansi.Cmd) {
	switch byte(cmd & 0xff) {
	case 'M': // RI 反向换行
		if s.y == s.top {
			s.scrollDown(s.top, s.bot, 1)
		} else {
			s.y--
		}
		s.wrapPend = false
	case 'D': // IND
		s.lineFeed()
		s.wrapPend = false
	case 'E': // NEL
		s.x = 0
		s.lineFeed()
		s.wrapPend = false
	case '7': // DECSC
		s.savedX, s.savedY = s.x, s.y
	case '8': // DECRC
		s.x, s.y = s.savedX, s.savedY
		s.clamp()
		s.wrapPend = false
	}
}

// AppendPlain 追加一行纯文本注入内容(退出横幅、错误提示), 排在屏幕内容**之后**。
func (s *Screen) AppendPlain(text string) {
	w := max(s.w, 1)
	row := blankRowN(w)
	x := 0
	for _, r := range text {
		cw := uniseg.StringWidth(string(r))
		if cw <= 0 {
			continue
		}
		if x+cw > w {
			break
		}
		row[x] = Cell{R: r, W: cw}
		if cw == 2 && x+1 < w {
			row[x+1] = Cell{W: 0}
		}
		x += cw
	}
	s.tail = append(s.tail, row)
	if n := len(s.tail); n > s.sbMax {
		s.tail = s.tail[n-s.sbMax:]
	}
}

// --- 读出 ---------------------------------------------------------------

// cursorForTest 暴露光标位置给包内测试。
func (s *Screen) cursorForTest() int { return s.x }

// ContentRows 返回显示用行序列 = 回滚缓冲 + 网格到"最后一个非空行"
// (再往下的空行与默认画面不可区分, 藏起来保持旧版回滚语义)。
func (s *Screen) ContentRows() [][]Cell {
	last := -1
	for i, row := range s.grid {
		if !rowBlank(row) {
			last = i
		}
	}
	out := make([][]Cell, 0, len(s.sb)+last+1+len(s.tail))
	for _, row := range s.sb {
		out = append(out, row)
	}
	for i := 0; i <= last; i++ {
		out = append(out, s.grid[i])
	}
	return append(out, s.tail...)
}

// pdef 安全取参数 i(缺省 def; 0 也当"未提供"处理时由调用方自行 max)。
func pdef(params ansi.Params, i, def int) int {
	if i >= len(params) {
		return def
	}
	v, _, ok := params.Param(i, def)
	if !ok {
		return def
	}
	return v
}
