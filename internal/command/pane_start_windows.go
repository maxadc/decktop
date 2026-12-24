//go:build windows

// P1 windows-platform-prd(GWT-W1/W8): 命令页换 ConPTY + PowerShell
// (pwsh 优先, PATH 有则用; 否则 powershell.exe 兜底)。默认 shell 选择与
// Linux 的 /bin/sh -c 语义对等(-Command); 退出横幅/读循环复用 pane.go。
package command

import (
	"fmt"
	"os"
	"os/exec"

	"decktop/internal/pty"
)

// Start 在 ConPTY 中拉起子进程并开始读取输出。
func (p *Pane) Start(w, h int) error {
	p.w, p.h = w, h
	p.scr.Resize(w, h)
	shell := defaultShell()
	pt, err := pty.New(max(h, 2), max(w, 20))
	if err != nil {
		return err
	}
	proc, err := pt.StartProcess(shell,
		[]string{shell, "-NoProfile", "-NoLogo", "-Command", p.CmdLine},
		append(os.Environ(), "TERM=xterm-256color"))
	if err != nil {
		_ = pt.Slave.Close()
		_ = pt.Master.Close()
		return err
	}
	p.ptm, p.proc = pt, proc
	go p.readLoop()
	go func() {
		_, err := proc.Wait()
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

// defaultShell: pwsh 优先(PATH 探测), powershell.exe 兜底(PRD §3.5 约定)。
func defaultShell() string {
	if _, err := exec.LookPath("pwsh"); err == nil {
		return "pwsh"
	}
	return "powershell.exe"
}
