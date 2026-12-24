package ui

import (
	"github.com/gdamore/tcell/v2"
)

// KeyBytes 把一个按键事件转换成写给子进程 PTY 的原始字节。
// 子进程处于 raw 语义下，需要转义序列/控制字节而不是逻辑键名。
func KeyBytes(e *tcell.EventKey) []byte {
	switch e.Key() {
	case tcell.KeyRune:
		r := e.Rune()
		if r < 0x20 { // Ctrl+字母等以 KeyRune 上报的情况
			return []byte{byte(r)}
		}
		buf := make([]byte, 0, 4)
		return appendRune(buf, r)
	case tcell.KeyEnter:
		return []byte("\r")
	case tcell.KeyTab:
		return []byte("\t")
	case tcell.KeyBacktab:
		return []byte("\x1b[Z")
	case tcell.KeyBackspace, tcell.KeyBackspace2:
		return []byte{0x7f}
	case tcell.KeyEscape:
		return []byte{0x1b}
	case tcell.KeyUp:
		return []byte("\x1b[A")
	case tcell.KeyDown:
		return []byte("\x1b[B")
	case tcell.KeyRight:
		return []byte("\x1b[C")
	case tcell.KeyLeft:
		return []byte("\x1b[D")
	case tcell.KeyHome:
		return []byte("\x1b[H")
	case tcell.KeyEnd:
		return []byte("\x1b[F")
	case tcell.KeyPgUp:
		return []byte("\x1b[5~")
	case tcell.KeyPgDn:
		return []byte("\x1b[6~")
	case tcell.KeyCtrlSpace:
		return []byte{0}
	}
	return nil
}

func appendRune(buf []byte, r rune) []byte {
	switch {
	case r < 0x80:
		return append(buf, byte(r))
	case r < 0x800:
		return append(buf, byte(0xc0|r>>6), byte(0x80|r&0x3f))
	case r < 0x10000:
		return append(buf, byte(0xe0|r>>12), byte(0x80|r>>6&0x3f), byte(0x80|r&0x3f))
	default:
		return append(buf, byte(0xf0|r>>18), byte(0x80|r>>12&0x3f), byte(0x80|r>>6&0x3f), byte(0x80|r&0x3f))
	}
}
