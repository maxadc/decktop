//go:build linux

// Package pty 提供 Linux 伪终端的最小实现（纯 syscall，无 cgo）。
//
// P1 windows-platform-prd(GWT-W1/W8): Linux 实现原样保留; Windows 侧
// ConPTY 在 pty_windows.go, 导出类型/方法一一对应。
//
// 不用 creack/pty：其 v1.1.7 的 Start 在 Go ≥1.21 会报
// "Setctty set but Ctty not valid in child"。这里让 slave 接到
// 子进程的 stdin(=Ctty)/stdout/stderr，语义直接正确。
package pty

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// TIOCGPTN 在新旧内核上编号不同（老 x86 内核 0x8004540F，
// 新内核统一为 asm-generic 的 0x80045430），两个都试。
const (
	tiocgPtnGeneric = 0x80045430 // _IOR('T', 0x30, unsigned int)
	tiocgPtnLegacy  = 0x8004540F
	tiocsPtlck      = 0x40045431 // _IOW('T', 0x31, int)
)

type winsize struct {
	rows, cols, x, y uint16
}

// Pty 持有一对主/从设备。
type Pty struct {
	Master *os.File
	Slave  *os.File
}

// New 创建 PTY 并设置初始窗口尺寸。
func New(rows, cols int) (*Pty, error) {
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, err
	}
	if err := ioctlPtr(master.Fd(), tiocsPtlck, unsafe.Pointer(new(int32))); err != nil { // 写 0 = 解锁
		master.Close()
		return nil, err
	}
	n, err := ptsnameNum(master)
	if err != nil {
		master.Close()
		return nil, err
	}
	slave, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		master.Close()
		return nil, err
	}
	p := &Pty{Master: master, Slave: slave}
	p.SetSize(rows, cols)
	return p, nil
}

// WriteInput 把按键写入子进程 stdin(Linux 的 master 可读写)。
func (p *Pty) WriteInput(b []byte) (int, error) { return p.Master.Write(b) }

// SetSize 更新窗口尺寸（内核会给子进程前台组发 SIGWINCH）。
func (p *Pty) SetSize(rows, cols int) {
	if p.Master == nil {
		return
	}
	ws := winsize{rows: uint16(rows), cols: uint16(cols)}
	_ = ioctlPtr(p.Master.Fd(), syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
}

func ptsnameNum(f *os.File) (uint32, error) {
	var n uint32
	if err := ioctlPtr(f.Fd(), tiocgPtnGeneric, unsafe.Pointer(&n)); err == nil {
		return n, nil
	}
	err := ioctlPtr(f.Fd(), tiocgPtnLegacy, unsafe.Pointer(&n))
	return n, err
}

func ioctlPtr(fd, req uintptr, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}
