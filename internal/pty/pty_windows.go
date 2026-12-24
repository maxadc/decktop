//go:build windows

// P1 windows-platform-prd(GWT-W1/W8): ConPTY(Win10 1809+) 纯 syscall/x/sys, 无 cgo。
// 导出与 pty_linux.go 一一对应: Pty{Master,Slave *os.File}/New/SetSize;
// 子进程经 StartProcess 用 PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE 挂到伪控制台
// (stdlib exec 不支持该属性, 故手动 CreateProcess, pane 侧最小改动)。
// 句柄模型: 父写 Slave→conpty 读为子输入; conpty 写 Master→父读子输出。
package pty

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const procThreadAttributePseudoconsole = 0x00020016

var procUpdateProcThreadAttribute = windows.NewLazySystemDLL("kernel32.dll").
	NewProc("UpdateProcThreadAttribute")

// Pty 持有伪控制台与输入/输出管道端。
type Pty struct {
	Master *os.File // 读子进程输出(conpty→父)
	Slave  *os.File // 写子进程输入(父→conpty)
	pc     windows.Handle
}

// New 创建 ConPTY 并设置初始窗口尺寸(X=列, Y=行)。
func New(rows, cols int) (*Pty, error) {
	inRead, inWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outRead, outWrite, err := os.Pipe()
	if err != nil {
		inRead.Close()
		inWrite.Close()
		return nil, err
	}
	var hpc windows.Handle
	err = windows.CreatePseudoConsole(
		windows.Coord{X: int16(cols), Y: int16(rows)},
		windows.Handle(inRead.Fd()), windows.Handle(outWrite.Fd()), 0, &hpc)
	// conpty 已复制所需句柄, 父进程关闭自己那半。
	inRead.Close()
	outWrite.Close()
	if err != nil {
		inWrite.Close()
		outRead.Close()
		return nil, err
	}
	p := &Pty{Master: outRead, Slave: inWrite, pc: hpc}
	// 兜底: Pty 被 GC 且未显式清理时释放伪控制台, 避免句柄泄漏
	runtime.SetFinalizer(p, func(p *Pty) {
		if p.pc != 0 {
			windows.ClosePseudoConsole(p.pc)
			p.pc = 0
		}
	})
	return p, nil
}

// WriteInput 把按键写入子进程 stdin(ConPTY 输入侧在 Slave)。
func (p *Pty) WriteInput(b []byte) (int, error) { return p.Slave.Write(b) }

// SetSize 更新窗口尺寸(conpty 会给子进程发缓冲区事件)。
func (p *Pty) SetSize(rows, cols int) {
	if p.pc == 0 {
		return
	}
	_ = windows.ResizePseudoConsole(p.pc, windows.Coord{X: int16(cols), Y: int16(rows)})
}

// StartProcess 经伪控制台属性拉起子进程, 返回可 Kill/Wait 的 os.Process。
// 标准句柄置空(STARTF_USESTDHANDLES + NULL): 子进程 stdio 由 conpty 提供,
// 不继承父进程控制台句柄。
func (p *Pty) StartProcess(name string, args, env []string) (*os.Process, error) {
	if p.pc == 0 {
		return nil, syscall.EINVAL
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return nil, err
	}
	defer attrs.Delete()
	// 属性值是句柄本身而非指针, 直接走 LazyProc 避开 vet 的 unsafeptr 检查
	r1, _, e1 := procUpdateProcThreadAttribute.Call(
		uintptr(unsafe.Pointer(attrs.List())), 0,
		procThreadAttributePseudoconsole, uintptr(p.pc), unsafe.Sizeof(p.pc), 0, 0)
	if r1 == 0 {
		return nil, e1
	}
	cmdLine, err := windows.UTF16FromString(windows.ComposeCommandLine(args))
	if err != nil {
		return nil, err
	}
	var envp *uint16
	if len(env) > 0 {
		if envp, err = envBlock(env); err != nil {
			return nil, err
		}
	}
	si := &windows.StartupInfoEx{
		StartupInfo: windows.StartupInfo{
			Cb:    uint32(unsafe.Sizeof(windows.StartupInfoEx{})),
			Flags: windows.STARTF_USESTDHANDLES,
		},
		ProcThreadAttributeList: attrs.List(),
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, &cmdLine[0], nil, nil, false,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.EXTENDED_STARTUPINFO_PRESENT,
		envp, nil, &si.StartupInfo, &pi); err != nil {
		return nil, err
	}
	_ = windows.CloseHandle(pi.Thread)
	pid, errno := getProcessId(pi.Process)
	_ = windows.CloseHandle(pi.Process)
	if errno != nil {
		return nil, errno
	}
	return os.FindProcess(pid)
}

// envBlock 构造 Windows 环境块(每个 VAR=VAL\0, 末尾双 \0)。UTF16FromString
// 拒绝内嵌 NUL, 故逐条转 UTF-16(每条自带结尾 NUL)拼接, 再补一个结尾 NUL。
func envBlock(env []string) (*uint16, error) {
	var b []uint16
	for _, e := range env {
		if !strings.Contains(e, "=") {
			continue // 非法条目跳过
		}
		u, err := windows.UTF16FromString(e)
		if err != nil {
			continue
		}
		b = append(b, u...)
	}
	if len(b) == 0 {
		b = append(b, 0)
	}
	b = append(b, 0)
	return &b[0], nil
}

var procGetProcessId = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessId")

func getProcessId(h windows.Handle) (int, error) {
	r1, _, e := procGetProcessId.Call(uintptr(h))
	if r1 == 0 {
		return 0, e
	}
	return int(r1), nil
}
