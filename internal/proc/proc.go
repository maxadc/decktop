// Package proc 扫描 /proc/[pid] 的进程标识与计数器(CPU ticks、RSS),
// 供 cpu / mem 两个监视器共用。只读 procfs, 无外部进程。
package proc

import (
	"os"
	"strconv"
	"strings"
)

// Process 是一个进程本 tick 的原始计数器; CPU 差分由调用方完成。
type Process struct {
	PID      int
	Name     string // comm, 取 stat 第一个 '(' 与最后一个 ')' 之间
	CPUTicks uint64 // utime + stime (USER_HZ, Linux 恒 100)
	RSSKB    uint64 // statm 驻留页 × 页大小; statm 不可读为 0
	Fds      int    // 打开的 fd 数(句柄近似); -1=不可读(Linux 才有; 其余平台恒 0)
}

// Scan 的平台实现在 proc_linux.go(/proc)与 proc_windows.go(Toolhelp32)。

// parseStat 提取 comm 与 utime+stime。字段号以最后一个 ')' 之后重新起算:
// state=0, …, utime=11, stime=12(内核文档 field 3/14/15)。
func parseStat(line string, pid int) (Process, bool) {
	open := strings.IndexByte(line, '(')
	close := strings.LastIndexByte(line, ')')
	if open < 0 || close <= open {
		return Process{}, false
	}
	f := strings.Fields(line[close+1:])
	if len(f) < 13 {
		return Process{}, false
	}
	ut, err1 := strconv.ParseUint(f[11], 10, 64)
	st, err2 := strconv.ParseUint(f[12], 10, 64)
	if err1 != nil || err2 != nil {
		return Process{}, false
	}
	return Process{PID: pid, Name: line[open+1 : close], CPUTicks: ut + st}, true
}

// parseStatmRSS: statm 第 2 列是驻留页数(系统页大小)。
func parseStatmRSS(s string) uint64 {
	f := strings.Fields(s)
	if len(f) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(f[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize()) / 1024
}
