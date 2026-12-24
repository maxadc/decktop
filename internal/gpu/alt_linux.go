//go:build linux

// Linux 非 NVIDIA 后端: DRM sysfs(amdgpu/i915/xe), 实现见 sysfs.go。
package gpu

import "path/filepath"

func newAltSource() altSource {
	return &sysfsSource{drmRoot: "/sys/class/drm"}
}

// altAvailable 报告有没有至少一张非 NVIDIA 且带利用率接口的 DRM 卡。
func altAvailable() bool {
	cards, err := filepath.Glob("/sys/class/drm/card[0-9]*/device")
	if err != nil {
		return false
	}
	for i, c := range cards {
		if _, ok := readSysfsCard(filepath.Dir(c), i); ok {
			return true
		}
	}
	return false
}
