//go:build windows

// P1 windows-platform-prd(GWT-W1/W6): 进程名用 QueryFullProcessImageName
// (OpenProcess QUERY_LIMITED_INFORMATION, 无需管理员); 失败回退数字串。
// 纯 syscall 无 cgo。
package gpu

import (
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// procName 取映像名(chrome.exe); 打不开进程回退数字串。
func (m *Monitor) procName(pid int) string {
	h, err := windows.OpenProcess(0x1000, false, uint32(pid)) // QUERY_LIMITED_INFORMATION
	if err != nil {
		return strconv.Itoa(pid)
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 260)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return strconv.Itoa(pid)
	}
	name := strings.TrimSpace(syscall.UTF16ToString(buf[:size]))
	if name == "" {
		return strconv.Itoa(pid)
	}
	return filepath.Base(name)
}
