package gpu

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

// writeCard 在夹具根下铺一张假 DRM 卡: <root>/<card>/device/{uevent,...files}。
func writeCard(t *testing.T, root, card string, files map[string]string) {
	t.Helper()
	dev := filepath.Join(root, card, "device")
	if err := os.MkdirAll(dev, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(dev, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const ueventAMD = "DRIVER=amdgpu\nPCI_ID=1002:7D0\n"

// sysfs 后端: amdgpu 全指标解析(单位换算)、nvidia 卡跳过、
// i915 缺显存/温度时显 0/NaN、无 uevent 的卡跳过、驱动版本经符号链接读取。
func TestSysfsSourceParse(t *testing.T) {
	root := t.TempDir()
	writeCard(t, root, "card0", map[string]string{
		"uevent":                       ueventAMD,
		"gpu_busy_percent":             "42\n",
		"mem_info_vram_used":           "8589934592\n", // 8 GiB
		"mem_info_vram_total":          "17179869184\n",
		"hwmon/hwmon1/power1_average":  "123456789\n", // µW
		"hwmon/hwmon1/power1_cap":      "200000000\n",
		"hwmon/hwmon1/temp1_input":     "56789\n", // µ°C
	})
	// 驱动版本符号链接: device/driver → drv/amdgpu, 读 module/version
	if err := os.MkdirAll(filepath.Join(root, "drv", "amdgpu", "module"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "drv", "amdgpu", "module", "version"), []byte("6.12.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "drv", "amdgpu"), filepath.Join(root, "card0", "device", "driver")); err != nil {
		t.Fatal(err)
	}
	writeCard(t, root, "card1", map[string]string{"uevent": "DRIVER=nvidia\n", "gpu_busy_percent": "10\n"})
	writeCard(t, root, "card2", map[string]string{
		"uevent":                    "DRIVER=i915\nPCI_ID=8086:7D55\n",
		"gpu_busy_percent":          "7\n",
		"hwmon/hwmon1/power1_input": "23000\n", // mW 上报路径: <0.1W 启发式还原为 23W
	})
	writeCard(t, root, "card3", map[string]string{"gpu_busy_percent": "5\n"}) // 无 uevent

	states, procs, err := (&sysfsSource{drmRoot: root}).sampleAlt()
	if err != nil {
		t.Fatal(err)
	}
	if procs != nil {
		t.Fatalf("sysfs 后端无进程表, got %+v", procs)
	}
	if len(states) != 2 {
		t.Fatalf("应 2 块卡(amdgpu+i915), got %+v", states)
	}
	amd := states[0]
	if amd.Index != 0 || amd.Name != "amdgpu 1002:7D0" || amd.DriverVer != "6.12.9" {
		t.Fatalf("amdgpu 卡字段: %+v", amd)
	}
	if amd.Util != 42 || amd.MemUsed != 8192 || amd.MemTotal != 16384 {
		t.Fatalf("amdgpu 数值: %+v", amd)
	}
	if math.Abs(amd.Power-123.456789) > 1e-6 || amd.PowerLim != 200 || math.Abs(amd.Temp-56.789) > 1e-6 {
		t.Fatalf("amdgpu 功率/温度: %+v", amd)
	}
	intel := states[1]
	if intel.Index != 2 || intel.Name != "i915 8086:7D55" || intel.Util != 7 {
		t.Fatalf("i915 卡字段: %+v", intel)
	}
	if intel.MemUsed != 0 || intel.MemTotal != 0 || math.Abs(intel.Power-23) > 1e-6 || !math.IsNaN(intel.Temp) {
		t.Fatalf("i915 缺测应 0/NaN, mW 启发式还原应 23W: %+v", intel)
	}
}

// 夹具目录不存在时不算错误(无卡)。
func TestSysfsSourceNoRoot(t *testing.T) {
	states, _, err := (&sysfsSource{drmRoot: filepath.Join(t.TempDir(), "none")}).sampleAlt()
	if err != nil || states != nil {
		t.Fatalf("缺目录应静默无卡: %v %+v", err, states)
	}
}