// PDH GPU 计数器实例名解析(平台中立, 任意 OS 可单测)。
// 实例名形如:
//
//	"pid_1234_luid_0x00000000_0x00005678_phys_0_eng_0_engtype_3D" (GPU Engine)
//	"pid_1234_luid_0x00000000_0x00005678_phys_0"                  (GPU Process Memory)
//	"luid_0x00000000_0x00005678_phys_0"                           (GPU Adapter Memory)
package gpu

import (
	"strconv"
	"strings"
)

// parsePDHInstance 拆出进程 pid(无则 -1)与适配器键(luid_..._phys_N)。
func parsePDHInstance(s string) (pid int, adapter string) {
	pid = -1
	if rest, ok := strings.CutPrefix(s, "pid_"); ok {
		before, after, ok2 := strings.Cut(rest, "_")
		if ok2 {
			pid, _ = strconv.Atoi(before)
			s = after
		}
	}
	if i := strings.Index(s, "_eng_"); i >= 0 {
		s = s[:i]
	}
	return pid, s
}

// pdhPhysOf 取适配器键里的 phys 编号(用于排序与 Index); 解析失败 ok=false。
func pdhPhysOf(adapter string) (int, bool) {
	if i := strings.LastIndex(adapter, "phys_"); i >= 0 {
		if n, err := strconv.Atoi(adapter[i+len("phys_"):]); err == nil {
			return n, true
		}
	}
	return 0, false
}
