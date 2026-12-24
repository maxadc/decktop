//go:build linux

// P1 windows-platform-prd(GWT-W1/W6): Linux 进程名读 /proc/<pid>/comm, 原样保留。
package gpu

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// procName 读 /proc/<pid>/comm; 失败回退数字串。
func (m *Monitor) procName(pid int) string {
	raw, err := os.ReadFile(filepath.Join(m.procRoot, strconv.Itoa(pid), "comm"))
	if err != nil {
		return strconv.Itoa(pid)
	}
	return strings.TrimSpace(string(raw))
}
