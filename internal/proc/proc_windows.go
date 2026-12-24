//go:build windows

// P1 windows-platform-prd(GWT-W1/W5): CreateToolhelp32Snapshot 枚举进程,
// OpenProcess+GetProcessTimes+GetProcessMemoryInfo 取计数器; 打不开跳过不崩。
// 口径: CPUTicks 与 Linux USER_HZ=100 对齐(100ns→10ms/tick), RSSKB=工作集/1024,
// Name=映像名(如 chrome.exe, 任务管理器"名称"列口径)。纯 syscall, 无 cgo。
package proc

import (
	"path/filepath"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const th32CSSnapProcess = 0x00000002

// OpenProcess 访问权: 查询+读内存(取时间/工作集) + limited query(取映像名)。
const processQueryAll = 0x0410 | 0x1000

type processEntry32W struct {
	Size         uint32
	Usage        uint32
	PID          uint32
	DefaultHeap  uintptr
	ModuleID     uint32
	Threads      uint32
	ParentPID    uint32
	PriorityBase int32
	Flags        uint32
	ExeFile      [260]uint16
}

type procMemoryCounters struct {
	Cb                uint32
	PageFaultCount    uint32
	PeakWorkingSet    uintptr
	WorkingSet        uintptr
	QuotaPeakPaged    uintptr
	QuotaPaged        uintptr
	QuotaPeakNonPaged uintptr
	QuotaNonPaged     uintptr
	PagefileUsage     uintptr
	PeakPagefileUsage uintptr
	PrivateUsage      uintptr
}

var (
	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	psapi                     = windows.NewLazySystemDLL("psapi.dll")
	procCreateToolhelp32Snap  = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First        = kernel32.NewProc("Process32FirstW")
	procProcess32Next         = kernel32.NewProc("Process32NextW")
	procGetProcessMemoryInfo2 = psapi.NewProc("GetProcessMemoryInfo")
)

// Scan 枚举全部进程; procRoot 参数在 Windows 无意义(保持与 Linux 同签名)。
// 打不开/已消失的进程静默跳过(GWT-W5: 受保护进程不崩不空表)。
func Scan(procRoot string) []Process {
	snap, _, _ := procCreateToolhelp32Snap.Call(th32CSSnapProcess, 0)
	if snap == 0 || snap == ^uintptr(0) {
		return nil
	}
	defer windows.CloseHandle(windows.Handle(snap))

	var out []Process
	var ent processEntry32W
	ent.Size = uint32(unsafe.Sizeof(ent))
	r1, _, _ := procProcess32First.Call(snap, uintptr(unsafe.Pointer(&ent)))
	if r1 == 0 {
		return nil
	}
	for {
		if p, ok := oneProcess(ent.PID); ok {
			out = append(out, p)
		}
		r1, _, _ := procProcess32Next.Call(snap, uintptr(unsafe.Pointer(&ent)))
		if r1 == 0 {
			break
		}
	}
	return out
}

func oneProcess(pid uint32) (Process, bool) {
	h, err := windows.OpenProcess(processQueryAll, false, pid)
	if err != nil {
		return Process{}, false // 受保护进程等: 跳过
	}
	defer windows.CloseHandle(h)

	p := Process{PID: int(pid)}
	var creation, exit, kt, ut windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kt, &ut); err == nil {
		// 100ns → USER_HZ=100 ticks(每 tick 10ms), 与 Linux 口径对齐
		ns := kt.Nanoseconds() + ut.Nanoseconds()
		if ns > 0 {
			p.CPUTicks = uint64(ns / 10_000_000)
		}
	}
	var pmc procMemoryCounters
	pmc.Cb = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procGetProcessMemoryInfo2.Call(uintptr(h), uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.Cb))
	if r1 != 0 && pmc.WorkingSet > 0 {
		p.RSSKB = uint64(pmc.WorkingSet) / 1024
	}
	// 映像名(chrome.exe); 失败回退 PID 数字串
	buf := make([]uint16, 260)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil && size > 0 {
		p.Name = filepath.Base(syscall.UTF16ToString(buf[:size]))
	} else {
		p.Name = strconv.Itoa(int(pid))
	}
	return p, true
}
