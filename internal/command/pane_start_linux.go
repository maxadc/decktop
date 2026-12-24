//go:build linux

// P1 windows-platform-prd(GWT-W1/W8/W10): Linux 命令页 /bin/sh -c 行为零改动,
// 只加 build tag; Windows 侧见 pane_start_windows.go。
package command

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"decktop/internal/pty"
)

// Start 在 PTY 中拉起子进程（/bin/sh -c）并开始读取输出。
func (p *Pane) Start(w, h int) error {
	p.w, p.h = w, h
	p.scr.Resize(w, h)
	cmd := exec.Command("/bin/sh", "-c", p.CmdLine)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")
	pt, err := pty.New(max(h, 2), max(w, 20))
	if err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pt.Slave, pt.Slave, pt.Slave
	if err := cmd.Start(); err != nil {
		_ = pt.Slave.Close()
		_ = pt.Master.Close()
		return err
	}
	_ = pt.Slave.Close() // 父进程不再需要 slave；子进程退出后 master 读端会 EOF
	p.ptm, p.shell = pt, cmd
	go p.readLoop()
	go func() {
		err := cmd.Wait()
		p.mu.Lock()
		if err != nil {
			p.scr.AppendPlain(fmt.Sprintf("─── %s 已退出: %v ───", p.Name, err))
		} else {
			p.scr.AppendPlain(fmt.Sprintf("─── %s 已退出 ───", p.Name))
		}
		p.exited = true
		p.rev++
		p.mu.Unlock()
	}()
	p.started = true
	return nil
}
