package command

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// newTestPane 构造一个不启动进程的 Pane(80×20 网格), 直接喂字节测仿真器。
func newTestPane() *Pane {
	p := New("t", "true", 50)
	p.scr.Resize(80, 20)
	return p
}

func TestPlainLines(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("hello\r\nworld\n"))
	if got, want := p.View(10), "hello\nworld"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCRoverwrite(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("abcdef\rXY\n"))
	if got, want := p.View(10), "XYcdef"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestColorAndAltScreen(t *testing.T) {
	p := newTestPane()
	// 主屏写 "red " → 进 alt 屏(?1049h) → 写 "end": 只显示 alt 屏内容
	p.feed([]byte("\x1b[31mred \x1b[0m\x1b[?1049h\x1b]0;title\x07end\n"))
	if got, want := p.View(10), "end"; got != want {
		t.Fatalf("alt 屏应只见新内容, got %q", got)
	}
}

func TestAltScreenRestore(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("MAIN\x1b[?1049hALT\x1b[?1049l"))
	if got, want := p.View(10), "MAIN"; got != want {
		t.Fatalf("退出 alt 屏应恢复主屏, got %q", got)
	}
}

func TestCharsetDesignationStripped(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("a\x1b(Bb\n"))
	if got, want := p.View(10), "ab"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWideCJKWidth(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("ab\r\x1b[0m显\n"))
	if got, want := p.View(10), "显"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	row := p.scr.grid[0]
	if row[0].R != '显' || row[0].W != 2 || row[1].W != 0 {
		t.Fatalf("宽字符应占 2 格且第 2 格为续格, got %+v %+v", row[0], row[1])
	}
}

func TestSplitEscapeAcrossChunks(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("x\x1b[3"))
	p.feed([]byte("1m y\n"))
	if got, want := p.View(10), "x y"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestScrollClampShortContent(t *testing.T) {
	p := newTestPane()
	// 真 PTY 从端默认 ONLCR: 程序写 \n 到 master 变 \r\n, 测试按实际字节喂
	p.feed([]byte("l1\r\nl2\r\nl3\r\n"))
	p.ScrollBy(-100, 10)
	if got, want := p.View(10), "l1\nl2\nl3"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestScrollAndBackToBottom(t *testing.T) {
	p := newTestPane()
	var b bytes.Buffer
	for i := 1; i <= 20; i++ {
		b.WriteString("l" + string(rune('0'+i/10)) + string(rune('0'+i%10)) + "\r\n")
	}
	p.feed(b.Bytes())

	p.ScrollBy(-5, 10) // 回滚 5 行: 底部少显示 5 行
	if got := p.View(10); !strings.HasSuffix(got, "l15") {
		t.Fatalf("回滚后应止于 l15: %q", got)
	}
	p.ScrollBy(0, 10) // 回到底部
	if got := p.View(10); !strings.HasSuffix(got, "l20") {
		t.Fatalf("应回到底部 l20: %q", got)
	}
}

func TestScrollbackCap(t *testing.T) {
	p := New("t", "true", 3) // 回滚缓冲封顶 3 行(网格自身另有 h 行)
	p.scr.Resize(80, 20)
	for i := 0; i < 40; i++ {
		p.feed([]byte("x\r\n"))
	}
	if n := len(p.scr.sb); n != 3 {
		t.Fatalf("回滚缓冲应封顶 3 行, got %d", n)
	}
	if got := strings.Count(p.View(60), "x"); got != 22 { // 3 回滚 + 19 网格(光标行空被藏)
		t.Fatalf("可见内容应为 22 行 x, got %d", got)
	}
}

// --- 全屏定向覆写(curses 程序核心场景) ---------------------------------

func TestCursesInPlaceRepaint(t *testing.T) {
	// iotop 刷新画面: 写一帧 → 光标上移回顶部 → 原地覆写, 不应追加新行
	p := newTestPane()
	p.feed([]byte("HEADER 1\r\nrow2\r\n"))
	p.feed([]byte("\x1b[2AHDR2\r\n")) // 上移 2 行覆写首行
	if got := cellsString(p.scr.grid[0]); got != "HDR2ER 1" {
		t.Fatalf("首行应被原地覆写前 4 列, got %q", got)
	}
	if n := len(p.scr.sb); n != 0 {
		t.Fatalf("全屏覆写不应产生回滚堆积, got %d", n)
	}
}

func TestCUPAndEL(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("hello world\r\n\x1b[2;1H\x1b[1K")) // 第二行起点 EL1 → 清空第二行
	if got := cellsString(p.scr.grid[0]); got != "hello world" {
		t.Fatalf("首行不应被波及, got %q", got)
	}
	if got := strings.TrimSpace(cellsString(p.scr.grid[1])); got != "" {
		t.Fatalf("次行应被 EL 清空, got %q", got)
	}
	p.feed([]byte("\x1b[1;7H\x1b[K")) // 首行 col7 起擦到行尾
	if got := cellsString(p.scr.grid[0]); got != "hello" {
		t.Fatalf("EL0 后应剩 'hello'(裁尾), got %q", got)
	}
}

func TestSGRColors(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("\x1b[31mR\x1b[38;5;208mO\x1b[38;2;255;128;0mX\x1b[0m\x1b[1mB"))
	g := p.scr.grid[0]
	if fg, ok := g[0].Fg.(ansi.BasicColor); !ok || fg != ansi.Red {
		t.Fatalf("31m → BasicColor(Red), got %#v", g[0].Fg)
	}
	if fg, ok := g[1].Fg.(ansi.IndexedColor); !ok || fg != 208 {
		t.Fatalf("38;5;208 → IndexedColor(208), got %#v", g[1].Fg)
	}
	if fg, ok := g[2].Fg.(ansi.TrueColor); !ok || fg != 0xFF8000 {
		t.Fatalf("38;2 → TrueColor(FF8000), got %#v", g[2].Fg)
	}
	if g[3].Fg != nil || g[3].Attr&BoldAttr == 0 {
		t.Fatalf("0m 重置后 1m 应只带粗体, got %+v", g[3])
	}
}

func TestDeferWrap(t *testing.T) {
	p := New("t", "true", 50)
	p.scr.Resize(3, 4)
	p.feed([]byte("abcd"))
	if got := cellsString(p.scr.grid[0]); got != "abc" {
		t.Fatalf("首行应 3 列截满, got %q", got)
	}
	if got := cellsString(p.scr.grid[1]); got != "d" {
		t.Fatalf("第 4 字符应延迟换行到次行行首, got %q", got)
	}
}

func TestTabStops(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("\tx"))
	// 'x' 落在列 8, 打印后光标停在列 9
	if p.scr.grid[0][8].R != 'x' || p.scr.cursorForTest() != 9 {
		t.Fatalf("tab+'x' 应落在列 8(光标 9), got col=%d", p.scr.cursorForTest())
	}
}

func TestQueryReplies(t *testing.T) {
	var got []string
	p := newTestPane()
	p.scr.Reply = func(s string) { got = append(got, s) }
	p.feed([]byte("\x1b[2;3H\x1b[6n\x1b[c\x1b[>c"))
	want := []string{"\x1b[2;3R", "\x1b[?62;22c", "\x1b[>1;10;0c"}
	if len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("查询回应不对: %q", got)
	}
}

func TestResizeKeepsContent(t *testing.T) {
	p := newTestPane()
	p.feed([]byte("keep me\n"))
	p.scr.Resize(4, 20) // 变窄: 左上裁剪
	if got := cellsString(p.scr.grid[0]); got != "keep" {
		t.Fatalf("resize 应保留并裁剪内容, got %q", got)
	}
}

func TestExitBannerAfterScreen(t *testing.T) {
	// 退出横幅必须排在屏幕内容之后(不是回滚缓冲前端)
	p := newTestPane()
	p.feed([]byte("OUT-1\r\nOUT-2\r\n"))
	p.scr.AppendPlain("─── t 已退出 ───")
	got := p.View(10)
	if !strings.HasSuffix(got, "─── t 已退出 ───") {
		t.Fatalf("横幅应在最末行, got %q", got)
	}
	if !strings.HasPrefix(got, "OUT-1") {
		t.Fatalf("屏幕内容应在最前, got %q", got)
	}
}

func TestMouseModeTracking(t *testing.T) {
	p := newTestPane()
	if lv, sgr := p.Mouse(); lv != 0 || sgr {
		t.Fatalf("初始不应请求鼠标, got %d %v", lv, sgr)
	}
	p.feed([]byte("\x1b[?1000;1006h"))
	if lv, sgr := p.Mouse(); lv != 1 || !sgr {
		t.Fatalf("?1000;1006h 应得 (1,true), got (%d,%v)", lv, sgr)
	}
	p.feed([]byte("\x1b[?1002h"))
	if lv, _ := p.Mouse(); lv != 2 {
		t.Fatalf("?1002h 后应为级别 2, got %d", lv)
	}
	p.feed([]byte("\x1b[?1003h\x1b[?1000l"))
	if lv, _ := p.Mouse(); lv != 3 {
		t.Fatalf("?1003 置位时关 ?1000 仍是 3, got %d", lv)
	}
	p.feed([]byte("\x1b[?1003l\x1b[?1002l\x1b[?1006l"))
	if lv, sgr := p.Mouse(); lv != 0 || sgr {
		t.Fatalf("全部关闭应得 (0,false), got (%d,%v)", lv, sgr)
	}
}
