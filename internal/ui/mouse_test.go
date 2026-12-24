package ui

import (
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// 内容区矩形: 屏幕 (1,2) 起 98×25。
const (
	rx, ry, rw, rh = 1, 2, 98, 25
)

func TestMouseSGREncoding(t *testing.T) {
	ev := tcell.NewEventMouse(4, 6, tcell.ButtonMask(0), tcell.ModNone) // → 子屏 (4,5)
	cases := []struct {
		name  string
		act   tview.MouseAction
		level int
		want  string
	}{
		{"wheel up", tview.MouseScrollUp, 1, "\x1b[<64;4;5M"},
		{"wheel down", tview.MouseScrollDown, 1, "\x1b[<65;4;5M"},
		{"left down", tview.MouseLeftDown, 1, "\x1b[<0;4;5M"},
		{"left up", tview.MouseLeftUp, 1, "\x1b[<0;4;5m"},
		{"right down", tview.MouseRightDown, 1, "\x1b[<2;4;5M"},
		{"middle up", tview.MouseMiddleUp, 1, "\x1b[<1;4;5m"},
	}
	for _, c := range cases {
		got := string(mouseBytes(ev, c.act, rx, ry, rw, rh, c.level, true))
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMouseLegacyX10Encoding(t *testing.T) {
	ev := tcell.NewEventMouse(4, 6, tcell.ButtonMask(0), tcell.ModNone) // → 子屏 (4,5)
	// 滚轮上: b=64+32=96, x=4+32=36, y=5+32=37
	want := []byte{'\x1b', '[', 'M', 96, 36, 37}
	got := mouseBytes(ev, tview.MouseScrollUp, rx, ry, rw, rh, 1, false)
	if string(got) != string(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	// 坐标 > 127 必须仍是单字节(经典编码逐字节, 不许 UTF-8 化)
	far := tcell.NewEventMouse(rx+150, ry+150, tcell.ButtonMask(0), tcell.ModNone)
	got = mouseBytes(far, tview.MouseScrollDown, rx, ry, 200, 200, 1, false)
	if len(got) != 6 {
		t.Fatalf("长坐标应 6 字节, got %d: %v", len(got), got)
	}
	if got[4] != 151+32 || got[5] != 151+32 {
		t.Fatalf("坐标字节错: %v", got)
	}
	// 释放: X10 不区分按键, b=3+32
	up := mouseBytes(ev, tview.MouseLeftUp, rx, ry, rw, rh, 1, false)
	if up[3] != 3+32 {
		t.Fatalf("X10 释放 b 应为 35, got %d", up[3])
	}
}

func TestMouseMoveGating(t *testing.T) {
	// 带左键拖拽: 级别 1 不发, 级别 2 发 b=0|32=32
	drag := tcell.NewEventMouse(4, 6, tcell.Button1, tcell.ModNone)
	if got := mouseBytes(drag, tview.MouseMove, rx, ry, rw, rh, 1, true); got != nil {
		t.Errorf("级别 1 拖拽不应发送, got %q", got)
	}
	if got := string(mouseBytes(drag, tview.MouseMove, rx, ry, rw, rh, 2, true)); got != "\x1b[<32;4;5M" {
		t.Errorf("级别 2 拖拽: got %q", got)
	}
	// 无键移动: 级别 2 不发, 级别 3 发 b=3|32=35
	hover := tcell.NewEventMouse(4, 6, tcell.ButtonNone, tcell.ModNone)
	if got := mouseBytes(hover, tview.MouseMove, rx, ry, rw, rh, 2, true); got != nil {
		t.Errorf("级别 2 无键移动不应发送, got %q", got)
	}
	if got := string(mouseBytes(hover, tview.MouseMove, rx, ry, rw, rh, 3, true)); got != "\x1b[<35;4;5M" {
		t.Errorf("级别 3 无键移动: got %q", got)
	}
}

func TestMouseSkipAndBounds(t *testing.T) {
	ev := tcell.NewEventMouse(4, 6, tcell.ButtonMask(0), tcell.ModNone)
	if got := mouseBytes(ev, tview.MouseScrollUp, rx, ry, rw, rh, 0, true); got != nil {
		t.Errorf("未请求鼠标应返回 nil, got %q", got)
	}
	// Tab 行(内容区上方)不转发
	if got := mouseBytes(tcell.NewEventMouse(10, 0, tcell.WheelUp, tcell.ModNone),
		tview.MouseScrollUp, rx, ry, rw, rh, 1, true); got != nil {
		t.Errorf("Tab 行滚轮应留给上层, got %q", got)
	}
	// Click 由 Down+Up 表达, 不重复发
	if got := mouseBytes(ev, tview.MouseLeftClick, rx, ry, rw, rh, 1, true); got != nil {
		t.Errorf("Click 不应重复发送, got %q", got)
	}
}

func TestMouseModifiers(t *testing.T) {
	ev := tcell.NewEventMouse(4, 6, tcell.ButtonMask(0), tcell.ModCtrl)
	if got := string(mouseBytes(ev, tview.MouseLeftDown, rx, ry, rw, rh, 1, true)); got != "\x1b[<16;4;5M" {
		t.Errorf("Ctrl+按下应 b=16, got %q", got)
	}
}
