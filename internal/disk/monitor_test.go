//go:build linux

package disk

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 用临时 procfs/sysfs 夹具验证端到端差分。
func writeFixture(t *testing.T, dir, diskstats, mounts string) string {
	t.Helper()
	root := filepath.Join(dir, "proc")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "diskstats"), []byte(diskstats), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "mounts"), []byte(mounts), 0o644); err != nil {
		t.Fatal(err)
	}
	sys := filepath.Join(dir, "sys", "block", "nvme0n1", "device")
	if err := os.MkdirAll(sys, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sys, "model"), []byte("TW PRO 1TB \n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestMonitorTwoFrames(t *testing.T) {
	const ds1 = ` 259 0 nvme0n1 100 0 2048 50 200 0 4096 80 0 130 0 0 0 0 0 0
 259 1 nvme0n1p1 90 0 1024 40 100 0 2048 30 0 90 0 0 0 0 0 0
   7 0 loop0 1 0 2 3 0 0 0 0 0 9 0 0 0 0 0 0
`
	const ds2 = ` 259 0 nvme0n1 300 0 6144 250 400 0 12288 480 0 1130 0 0 0 0 0 0
 259 1 nvme0n1p1 91 0 1032 41 100 0 2048 30 0 91 0 0 0 0 0 0
   7 0 loop0 1 0 2 3 0 0 0 0 0 9 0 0 0 0 0 0
`
	const mts = `/dev/nvme0n1p1 / ext4 rw 0 0
`
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeFixture(t, dir, ds1, mts)
	m.sysRoot = filepath.Join(dir, "sys")

	m.sample()
	s1 := m.snapshot()
	if s1.Ready {
		t.Fatal("首帧不应 Ready")
	}

	m.sample()
	if err := os.WriteFile(filepath.Join(m.procRoot, "diskstats"), []byte(ds2), 0o644); err != nil {
		t.Fatal(err)
	}
	m.prevTime = time.Now().Add(-2 * time.Second) // 让第二帧的 dt 精确为 2s
	m.sample()
	s2 := m.snapshot()
	if !s2.Ready {
		t.Fatalf("第二帧应 Ready: %+v", s2)
	}
	if len(s2.Disks) != 1 {
		t.Fatalf("应只有 1 块物理盘(loop/分区被过滤), got %d", len(s2.Disks))
	}
	d := s2.Disks[0]
	if d.Name != "nvme0n1" || d.Model != "TW PRO 1TB" || d.Mount != "/" {
		t.Fatalf("标识错误: %+v", d)
	}
	if d.BusyPct > 50.0 { // busyΔ=1000ms/2s = 50%; dt 实测略大于 2s, 只会更小
		t.Fatalf("BusyPct 应约 50, got %v", d.BusyPct)
	}
	if d.RBps <= 0 || d.WBps <= 0 {
		t.Fatalf("速率应非零: %+v", d)
	}
	h := s2.Hist["nvme0n1"]
	if len(h) != 2 || h[1] < 40 {
		t.Fatalf("历史应有 2 点且末点≈50, got %v", h)
	}
	// 读/写速率历史(信息带数据前置): 与活动%同帧同池, 点必须带采样时刻
	rs := s2.Rates["nvme0n1"]
	if len(rs) != 2 {
		t.Fatalf("读/写速率历史应 2 点, got %d: %+v", len(rs), rs)
	}
	if rs[1].RBps <= 0 || rs[1].WBps <= 0 {
		t.Fatalf("末帧速率应非零: %+v", rs[1])
	}
	if rs[1].At.IsZero() || !rs[1].At.After(rs[0].At) {
		t.Fatalf("速率点必须带递增的采样时刻: %+v", rs)
	}
	// Snapshot 是不可变拷贝: 改快照不得回流采集器
	rs[0].RBps = -1
	if m.snapshot().Rates["nvme0n1"][0].RBps == -1 {
		t.Fatal("Rates 必须是深拷贝")
	}
}

// 速率历史留存与 history_size 同池(超限裁旧, 不无限增长)。
func TestMonitorRateHistoryTrim(t *testing.T) {
	const ds = ` 259 0 nvme0n1 100 0 2048 50 200 0 4096 80 0 130 0 0 0 0 0 0
`
	dir := t.TempDir()
	m := NewMonitor(2) // 只留 2 点
	m.procRoot = writeFixture(t, dir, ds, "/dev/nvme0n1p1 / ext4 rw 0 0\n")
	m.sysRoot = filepath.Join(dir, "sys")
	for i := 0; i < 4; i++ {
		m.sample()
	}
	if got := len(m.snapshot().Rates["nvme0n1"]); got != 2 {
		t.Fatalf("速率历史应裁到 history_size=2, got %d", got)
	}
	if got := len(m.snapshot().Hist["nvme0n1"]); got != 2 {
		t.Fatalf("活动%%历史裁剪同池, got %d", got)
	}
}

// 软件 RAID 阵列(md*)与物理盘同列, 挂载点/RAID 级别/差分指标/历史齐全。
func TestMonitorSoftwareRAID(t *testing.T) {
	const ds1 = `   8       0 sda 100 0 2048 50 200 0 4096 80 0 130 0 0 0 0 0 0
   8      16 sdb 100 0 2048 50 200 0 4096 80 0 130 0 0 0 0 0 0
   9       0 md0 100 0 2048 50 200 0 4096 80 0 130 0 0 0 0 0 0
`
	const ds2 = `   8       0 sda 300 0 6144 250 400 0 12288 480 0 1130 0 0 0 0 0 0
   8      16 sdb 300 0 6144 250 400 0 12288 480 0 1130 0 0 0 0 0 0
   9       0 md0 300 0 6144 250 400 0 12288 480 0 1130 0 0 0 0 0 0
`
	const mts = "/dev/md0 /mnt/models_2 ext4 rw 0 0\n"
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeFixture(t, dir, ds1, mts)
	m.sysRoot = filepath.Join(dir, "sys")
	mdDir := filepath.Join(m.sysRoot, "block", "md0", "md")
	if err := os.MkdirAll(mdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mdDir, "level"), []byte("raid0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.sample()
	if err := os.WriteFile(filepath.Join(m.procRoot, "diskstats"), []byte(ds2), 0o644); err != nil {
		t.Fatal(err)
	}
	m.prevTime = time.Now().Add(-2 * time.Second)
	m.sample()
	s := m.snapshot()
	if len(s.Disks) != 3 {
		t.Fatalf("应含 2 物理盘 + 1 软阵列, got %d: %+v", len(s.Disks), s.Disks)
	}
	if s.Disks[0].Name != "md0" {
		t.Fatalf("字典序 md0 应排首位, got %s", s.Disks[0].Name)
	}
	d := s.Disks[0]
	if d.Model != "软阵列 raid0" || d.Mount != "/mnt/models_2" {
		t.Fatalf("软阵列标识错误: %+v", d)
	}
	if d.RBps <= 0 || d.WBps <= 0 || len(s.Rates["md0"]) != 1 || len(s.Hist["md0"]) != 1 {
		t.Fatalf("软阵列指标/历史应同物理盘采集: %+v hist=%v rates=%v", d, s.Hist["md0"], s.Rates["md0"])
	}
}

func TestMonitorNoDisks(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeFixture(t, dir, "   7 0 loop0 1 0 2 3 0 0 0 0 0 9 0 0 0 0 0 0\n", "")
	m.sysRoot = filepath.Join(dir, "sys")
	m.sample()
	s := m.snapshot()
	if s.HasData() || s.Err != "" {
		t.Fatalf("仅 loop 设备时应为空态无错误: %+v", s)
	}
}

func TestMonitorReadErrorKeepsLast(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeFixture(t, dir, " 259 0 nvme0n1 1 0 2 3 0 0 0 0 0 9 0 0 0 0 0 0\n", "")
	m.sysRoot = filepath.Join(dir, "sys")
	m.sample()
	// 破坏 procfs, 再采一次: 应保留上次数据并带 Err
	if err := os.RemoveAll(m.procRoot); err != nil {
		t.Fatal(err)
	}
	m.sample()
	s := m.snapshot()
	if s.Err == "" {
		t.Fatal("读取失败应带 Err")
	}
	if !s.HasData() {
		t.Fatal("读取失败应沿用上次数值")
	}
}
