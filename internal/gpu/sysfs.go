// DRM sysfs 后端: 读非 NVIDIA 卡(amdgpu/i915/xe)的利用率/显存/功率/温度。
// 纯文件读取, 平台中立实现(drmRoot 注入夹具即可单测, 不依赖真机)。
package gpu

import (
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// sysfsSource 遍历 <drmRoot>/card*/device 读指标。
// 生产 drmRoot=/sys/class/drm(见 alt_linux.go)。
type sysfsSource struct{ drmRoot string }

func (s *sysfsSource) sampleAlt() ([]State, map[int][]Proc, error) {
	cards, err := filepath.Glob(filepath.Join(s.drmRoot, "card[0-9]*"))
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(cards) // card0/card1/.../card10 字典序无碍, 稳定即可
	var out []State
	for i, c := range cards {
		if st, ok := readSysfsCard(c, i); ok {
			out = append(out, st)
		}
	}
	if len(out) == 0 {
		return nil, nil, nil // 无卡不是错误
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil, nil
}

// readSysfsCard 读一张卡。ok=false 表示该卡不归本后端管
// (驱动是 nvidia/读不到 uevent)或没有利用率接口(不可监控)。
func readSysfsCard(cardDir string, enumIdx int) (State, bool) {
	dev := filepath.Join(cardDir, "device")
	uevent, err := os.ReadFile(filepath.Join(dev, "uevent"))
	if err != nil {
		return State{}, false
	}
	driver, pciID := "", ""
	for _, line := range strings.Split(string(uevent), "\n") {
		if v, ok := strings.CutPrefix(line, "DRIVER="); ok {
			driver = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "PCI_ID="); ok {
			pciID = strings.TrimSpace(v)
		}
	}
	if driver == "" || driver == "nvidia" {
		return State{}, false // nvidia 卡由 nvidia-smi 负责
	}
	busy, err := os.ReadFile(filepath.Join(dev, "gpu_busy_percent"))
	if err != nil {
		return State{}, false // 无利用率接口 → 不可监控
	}
	idx := enumIdx
	if n, cerr := strconv.Atoi(strings.TrimPrefix(filepath.Base(cardDir), "card")); cerr == nil {
		idx = n
	}
	name := driver
	if pciID != "" {
		name = driver + " " + pciID // sysfs 无商品名, 用驱动+PCI ID 标识
	}
	st := State{
		Index:     idx,
		Name:      name,
		DriverVer: driverVer(dev),
		Util:      parseF(strings.TrimSpace(string(busy))),
		Temp:      math.NaN(), // 缺测显 –, 与 nvidia [N/A] 行为一致
	}
	// 显存(amdgpu 才有; 缺失显 0, 与 nvidia [N/A]→0 一致)
	if b, err := os.ReadFile(filepath.Join(dev, "mem_info_vram_used")); err == nil {
		st.MemUsed = parseF(strings.TrimSpace(string(b))) / (1024 * 1024)
	}
	if b, err := os.ReadFile(filepath.Join(dev, "mem_info_vram_total")); err == nil {
		st.MemTotal = parseF(strings.TrimSpace(string(b))) / (1024 * 1024)
	}
	// hwmon: 功率 µW→W, 温度 µ°C→°C; 各 hwmon 目录独立找, 找到即止。
	// 功率名因内核/驱动而异: 优先 power1_average, 回退 power1_input。
	for _, hw := range hwmonDirs(dev) {
		if st.Power == 0 {
			for _, n := range [...]string{"power1_average", "power1_input"} {
				if b, err := os.ReadFile(filepath.Join(hw, n)); err == nil {
					w := parseF(strings.TrimSpace(string(b))) / 1e6
					// 单位启发式: 按 µW 算 <0.1W 不可能是活跃 GPU,
					// 实测部分 amdgpu 平台以 mW 上报 → ×1000 还原。
					if w > 0 && w < 0.1 {
						w *= 1000
					}
					st.Power = w
					break
				}
			}
		}
		if st.PowerLim == 0 {
			if b, err := os.ReadFile(filepath.Join(hw, "power1_cap")); err == nil {
				st.PowerLim = parseF(strings.TrimSpace(string(b))) / 1e6
			}
		}
		if math.IsNaN(st.Temp) {
			if b, err := os.ReadFile(filepath.Join(hw, "temp1_input")); err == nil {
				st.Temp = parseF(strings.TrimSpace(string(b))) / 1000
			}
		}
		if st.Power > 0 && st.PowerLim > 0 && !math.IsNaN(st.Temp) {
			break
		}
	}
	return st, true
}

// driverVer 读 <dev>/driver/module/version(经 driver 符号链接); 缺则 ""。
func driverVer(dev string) string {
	b, err := os.ReadFile(filepath.Join(dev, "driver", "module", "version"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func hwmonDirs(dev string) []string {
	hws, err := filepath.Glob(filepath.Join(dev, "hwmon", "hwmon*"))
	if err != nil {
		return nil
	}
	var out []string
	for _, h := range hws {
		if fi, err := os.Stat(h); err == nil && fi.IsDir() {
			out = append(out, h)
		}
	}
	return out
}
