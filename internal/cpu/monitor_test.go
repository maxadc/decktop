//go:build linux

package cpu

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 搭建伪 /proc 与 /sys: 2 核 stat 两帧 + loadavg/uptime/cpuinfo +
// cpufreq 两核 + hwmon(nvme 干扰 + k10temp) + 两个进程帧。
func writeTree(t *testing.T, dir string) string {
	t.Helper()
	proc := filepath.Join(dir, "proc")
	if err := os.MkdirAll(proc, 0o755); err != nil {
		t.Fatal(err)
	}
	sys := filepath.Join(dir, "sys")
	for _, f := range [][2]string{
		{filepath.Join(proc, "loadavg"), "0.50 0.40 0.30 2/345 999\n"},
		{filepath.Join(proc, "uptime"), "12345.67 23456.78\n"},
		{filepath.Join(proc, "cpuinfo"), "processor\t: 0\nmodel name\t: AMD Ryzen 9 7950X\n\nprocessor\t: 1\nmodel name\t: AMD Ryzen 9 7950X\n"},
	} {
		if err := os.MkdirAll(filepath.Dir(f[0]), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f[0], []byte(f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for core, freq := range []string{"4000000", "3500000"} {
		d := filepath.Join(sys, "devices", "system", "cpu", "cpu"+string(rune('0'+core)), "cpufreq")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range map[string]string{"scaling_cur_freq": freq, "cpuinfo_max_freq": "5700000", "scaling_governor": "powersave"} {
			if err := os.WriteFile(filepath.Join(d, name), []byte(v+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, want := range map[string]string{"hwmon0": "nvme", "hwmon1": "k10temp"} {
		d := filepath.Join(sys, "class", "hwmon", name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "name"), []byte(want+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "temp1_input"), []byte("60875\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writePIDStat(t, proc, "1", "14", "44", "1523470 2495 291 0 0 0 0")
	return proc
}

func writePIDStat(t *testing.T, proc, pid, utime, stime, statm string) {
	t.Helper()
	d := filepath.Join(proc, pid)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	stat := pid + " (job) S 0 0 0 0 0 0 0 0 0 0 " + utime + " " + stime + " 0 0 20 0 1 0 1 1 0"
	if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "statm"), []byte(statm), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMonitorTwoFrames(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeTree(t, dir)
	m.sysRoot = filepath.Join(dir, "sys")

	if err := os.WriteFile(filepath.Join(m.procRoot, "stat"), []byte(stat1), 0o644); err != nil {
		t.Fatal(err)
	}
	m.sample()
	s1 := m.snapshot()
	if s1.Ready {
		t.Fatal("首帧不应 Ready")
	}
	if s1.Model != "AMD Ryzen 9 7950X" {
		t.Errorf("型号应在首帧就位: %q", s1.Model)
	}
	if math.IsNaN(s1.Temp) || s1.Temp < 60.8 || s1.Temp > 60.9 {
		t.Errorf("k10temp 应被探测到 ~60.875°C, got %v", s1.Temp)
	}
	if s1.MaxGHz < 5.69 || s1.MaxGHz > 5.71 || s1.CurGHz < 3.99 || s1.CurGHz > 4.01 {
		t.Errorf("频率错误: max=%v cur=%v", s1.MaxGHz, s1.CurGHz)
	}
	if s1.Governor != "powersave" {
		t.Errorf("调度器错误: %q", s1.Governor)
	}

	writePIDStat(t, m.procRoot, "1", "114", "44", "1523470 2495 291 0 0 0 0") // delta 100 ticks
	writePIDStat(t, m.procRoot, "4321", "10", "10", "1000 500 100 0 0 0 0")   // 新增
	if err := os.WriteFile(filepath.Join(m.procRoot, "stat"), []byte(stat2), 0o644); err != nil {
		t.Fatal(err)
	}
	m.prevTime = time.Now().Add(-2 * time.Second)
	m.sample()
	s2 := m.snapshot()
	if !s2.Ready {
		t.Fatal("第二帧应 Ready")
	}
	if !almost(s2.Usage, 25) {
		t.Errorf("总使用率应 25, got %v", s2.Usage)
	}
	if !almost(s2.UserP, 12.5) || !almost(s2.SysP, 12.5) {
		t.Errorf("细分错误: U=%v S=%v", s2.UserP, s2.SysP)
	}
	if len(s2.Per) != 2 || !almost(s2.Per[0], 100) || !almost(s2.Per[1], 0) {
		t.Errorf("每核错误: %+v", s2.Per)
	}
	// dt 走真实墙钟(≈2s), 速率类断言放 ±0.1% 容差
	tol := func(v, want float64) bool { return math.Abs(v-want) <= want*0.001 }
	if !tol(s2.CtxtPS, 1000) || !tol(s2.IntrPS, 500) || !tol(s2.SirqPS, 100) {
		t.Errorf("事件速率错误: ctxt=%v intr=%v sirq=%v", s2.CtxtPS, s2.IntrPS, s2.SirqPS)
	}
	if s2.Run != 2 || s2.Tot != 345 {
		t.Errorf("loadavg 线程数错误: %d/%d", s2.Run, s2.Tot)
	}
	if len(s2.Hist) != 1 || !almost(s2.Hist[0], 25) {
		t.Errorf("历史错误: %+v", s2.Hist)
	}
	// 进程差分: pid1 delta 100 ticks / 100Hz / 2s = 50%(单核口径); 新 pid 应 NaN
	pm := map[int]Proc{}
	for _, p := range s2.Procs {
		pm[p.PID] = p
	}
	if p, ok := pm[1]; !ok || math.Abs(p.CPUPct-50) > 0.05 || p.Name != "job" {
		t.Errorf("pid1 差分错误: %+v", pm[1])
	}
	if p, ok := pm[4321]; !ok || !math.IsNaN(p.CPUPct) {
		t.Errorf("新进程 CPU%% 应 NaN: %+v", pm[4321])
	}
}

func TestMonitorTempMissing(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeTree(t, dir)
	m.sysRoot = filepath.Join(dir, "sys-nohw") // hwmon 不存在 → NaN
	if err := os.WriteFile(filepath.Join(m.procRoot, "stat"), []byte(stat1), 0o644); err != nil {
		t.Fatal(err)
	}
	m.sample()
	if !math.IsNaN(m.snapshot().Temp) {
		t.Error("无 hwmon 时温度应 NaN")
	}
}
