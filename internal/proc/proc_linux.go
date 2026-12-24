//go:build linux

// P1 windows-platform-prd(GWT-W1/W5): Linux 采集原样保留, 只加 build tag;
// 与 proc_windows.go 导出签名一一对应(Scan(procRoot) []Process)。
package proc

import (
	"os"
	"strconv"
)

// Scan 枚举 procRoot 下全部可读数字目录; 消失/无权限的进程静默跳过。
func Scan(procRoot string) []Process {
	dirs, err := os.ReadDir(procRoot)
	if err != nil {
		return nil
	}
	out := make([]Process, 0, len(dirs))
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(d.Name())
		if err != nil {
			continue
		}
		base := procRoot + "/" + d.Name()
		raw, err := os.ReadFile(base + "/stat")
		if err != nil {
			continue
		}
		p, ok := parseStat(string(raw), pid)
		if !ok {
			continue
		}
		if raw, err := os.ReadFile(base + "/statm"); err == nil {
			p.RSSKB = parseStatmRSS(string(raw))
		}
		if fds, err := os.ReadDir(base + "/fd"); err == nil {
			p.Fds = len(fds)
		} else {
			p.Fds = -1
		}
		out = append(out, p)
	}
	return out
}
