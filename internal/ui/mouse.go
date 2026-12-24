package ui

import (
	"fmt"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"
)

// mouse.go 把 tview/tcell 的鼠标事件重新编码为托管子程序自己请求的 xterm
// 鼠标序列(经典 X10 或 ?1006 SGR), 实现 tmux 式透传: 子程序(如 tview 应用、
// vim、htop)打开鼠标模式后, 滚轮/点击由它自己处理; 没打开的程序返回 nil,
// 滚轮仍由 decktop 做回滚。

// mouseBytes 编码一个事件; rx,ry,rw,rh 为 pane 内容区在屏幕上的绝对矩形,
// 落在区外(如 Tab 行)或事件类型无需发送时返回 nil 交给上层处理。
// level/sgr 来自 Pane.Mouse()(xterm ?1000/?1002/?1003 与 ?1006)。
func mouseBytes(e *tcell.EventMouse, act tview.MouseAction, rx, ry, rw, rh, level int, sgr bool) []byte {
	if level == 0 || rw < 1 || rh < 1 {
		return nil
	}
	ex, ey := e.Position()
	cx, cy := ex-rx+1, ey-ry+1 // 子程序屏幕的 1 基坐标
	if cx < 1 || cy < 1 || cx > rw || cy > rh {
		return nil
	}

	// xterm 按钮编码: 0 左 1 中 2 右, 64..67 滚轮四向; |32 表示伴随拖动。
	// tcell 侧 Button1=左 Button2=右 Button3=中(v2 语义), 需换位映射。
	var code int
	kind := "press" // press | release | motion
	switch act {
	case tview.MouseLeftDown:
		code = 0
	case tview.MouseMiddleDown:
		code = 1
	case tview.MouseRightDown:
		code = 2
	case tview.MouseLeftUp:
		code, kind = 0, "release"
	case tview.MouseMiddleUp:
		code, kind = 1, "release"
	case tview.MouseRightUp:
		code, kind = 2, "release"
	case tview.MouseScrollUp:
		code = 64
	case tview.MouseScrollDown:
		code = 65
	case tview.MouseScrollLeft:
		code = 66
	case tview.MouseScrollRight:
		code = 67
	case tview.MouseMove:
		kind = "motion"
		btn := e.Buttons()
		switch {
		case btn&tcell.Button1 != 0:
			code = 0
		case btn&tcell.Button3 != 0:
			code = 1
		case btn&tcell.Button2 != 0:
			code = 2
		default: // 无键移动需 ?1003(级别 3); 带键拖拽需 ?1002(级别 2)
			code, kind = 3, "motion-none"
		}
		if kind == "motion" && level < 2 {
			return nil
		}
		if kind == "motion-none" {
			if level < 3 {
				return nil
			}
			kind = "motion"
		}
	default: // Click/DoubleClick/中键双击等: Down+Up 已发过, 跳过防重复
		return nil
	}

	switch kind {
	case "motion":
		code |= 32
	case "release":
		if !sgr {
			code = 3 // 经典编码不区分哪个键抬起, 统一 b=3
		}
	}

	if mod := e.Modifiers(); mod != 0 { // xterm 修饰键位: shift=4 meta=8 ctrl=16
		if mod&tcell.ModShift != 0 {
			code |= 4
		}
		if mod&(tcell.ModMeta|tcell.ModAlt) != 0 {
			code |= 8
		}
		if mod&tcell.ModCtrl != 0 {
			code |= 16
		}
	}

	if sgr { // ?1006: ESC [ < b ; x ; y M/m (M=按下/动作, m=抬起)
		if kind == "release" {
			return []byte(fmt.Sprintf("\x1b[<%d;%d;%dm", code, cx, cy))
		}
		return []byte(fmt.Sprintf("\x1b[<%d;%d;%dM", code, cx, cy))
	}
	// 经典 X10: ESC [ M b+32 x+32 y+32, 坐标钳到 222(单字节上限)。
	// 逐字节拼装, 避免 %c 把 >127 的值编成 UTF-8 双字节。
	return []byte{'\x1b', '[', 'M', byte(code) + 32,
		byte(min(cx, 222) + 32), byte(min(cy, 222) + 32)}
}
