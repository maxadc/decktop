package disk

import (
	"math"
	"testing"
)

func TestParseDiskstats(t *testing.T) {
	data := ` 259       0 nvme1n1 327 0 12886 40 0 0 0 0 0 32 40 0 0 0 0 0 0
 259       1 nvme1n1p1 116 0 5056 16 0 0 0 0 0 12 16 0 0 0 0 0 0
   7       0 loop0 1 2 3 4 5 6 7 8 9 10 11
   8       0 sda 100 0 2048 50 200 0 4096 80 0 99 130 0 0 0 0 0 0
`
	m := parseDiskstats(data)
	if len(m) != 4 {
		t.Fatalf("应保留全部原始行(过滤在 isPhysical 做), got %d", len(m))
	}
	c := m["sda"]
	if c.rOps != 100 || c.rSect != 2048 || c.rMs != 50 || c.wOps != 200 || c.wSect != 4096 || c.wMs != 80 || c.busyMs != 99 {
		t.Fatalf("sda 字段解析错误: %+v", c)
	}
	if _, ok := m["nvme1n1p1"]; !ok {
		t.Fatal("分区行也应解析(由 isPhysical 过滤)")
	}
}

func TestIsPhysical(t *testing.T) {
	yes := []string{"sda", "sdb", "vda", "xvdf", "nvme0n1", "nvme1n1", "sdz", "sdaa"}
	no := []string{"sda1", "sda2p1", "nvme0n1p1", "nvme0n1p12", "loop0", "ram1", "dm-0", "zram0", "mmcblk0p1", "sr0"}
	for _, n := range yes {
		if !isPhysical(n) {
			t.Errorf("应判定为物理盘: %s", n)
		}
	}
	for _, n := range no {
		if isPhysical(n) {
			t.Errorf("不应判定为物理盘: %s", n)
		}
	}
}

func TestIsMD(t *testing.T) {
	for _, n := range []string{"md0", "md127"} {
		if !isMD(n) {
			t.Errorf("应判定为软件 RAID 阵列: %s", n)
		}
	}
	for _, n := range []string{"md", "md0p1", "md0p2", "sda", "dm-0"} {
		if isMD(n) {
			t.Errorf("不应判定为软件 RAID 阵列: %s", n)
		}
	}
}

func TestDiffMetrics(t *testing.T) {
	prev := counters{rOps: 100, rSect: 2048, rMs: 50, wOps: 200, wSect: 4096, wMs: 80, busyMs: 130}
	cur := counters{rOps: 200, rSect: 2048 + 2048, rMs: 150, wOps: 300, wSect: 4096 + 4096, wMs: 280, busyMs: 630}
	// dt = 1s: busyΔ=500ms → 50%; IO 增量 200 次, 耗时增量 300ms → 1.5ms; 读 1MB, 写 2MB
	m := diff(prev, cur, 1.0)
	if math.Abs(m.BusyPct-50) > 1e-9 {
		t.Errorf("BusyPct 应 50, got %v", m.BusyPct)
	}
	if math.Abs(m.RespMs-1.5) > 1e-9 {
		t.Errorf("RespMs 应 1.5, got %v", m.RespMs)
	}
	if math.Abs(m.RBps-1048576) > 1e-9 {
		t.Errorf("RBps 应 1MB, got %v", m.RBps)
	}
	if math.Abs(m.WBps-2*1048576) > 1e-9 {
		t.Errorf("WBps 应 2MB, got %v", m.WBps)
	}
}

func TestDiffIdleRespNaN(t *testing.T) {
	c := counters{rOps: 10, rSect: 8, rMs: 3, wOps: 4, wSect: 16, wMs: 9, busyMs: 40}
	m := diff(c, c, 1.0)
	if !math.IsNaN(m.RespMs) {
		t.Errorf("无 IO 时 RespMs 应为 NaN, got %v", m.RespMs)
	}
	if m.BusyPct != 0 || m.RBps != 0 || m.WBps != 0 {
		t.Errorf("空闲时其余应为 0: %+v", m)
	}
}

// 计数器回绕(拔插/重置)不得产生巨大尖峰。
func TestDiffCounterWraparound(t *testing.T) {
	prev := counters{rOps: 1 << 40, rSect: 1 << 40, rMs: 1 << 30, wOps: 100, wSect: 100, wMs: 100, busyMs: 1 << 30}
	cur := counters{rOps: 5, rSect: 40, rMs: 2, wOps: 1, wSect: 8, wMs: 1, busyMs: 3}
	m := diff(prev, cur, 1.0)
	if m.BusyPct > 100 || m.BusyPct < 0 {
		t.Errorf("回绕后 BusyPct 应被钳制, got %v", m.BusyPct)
	}
}

func TestParseMountsAndPick(t *testing.T) {
	mounts := parseMounts(`/dev/nvme1n1p2 / ext4 rw 0 0
/dev/nvme1n1p5 /data ext4 rw 0 0
/dev/sda1 /backup ext4 rw 0 0
/dev/sdb swap swap defaults 0 0
overlay /run/k3s overlay rw 0 0
`)
	if got := pickMount(mounts, "nvme1n1"); got != "/" {
		t.Errorf("两个挂载点应取最短路径 /, got %q", got)
	}
	if got := pickMount(mounts, "sda"); got != "/backup" {
		t.Errorf("分区应归属物理盘 sda, got %q", got)
	}
	if got := pickMount(mounts, "sdb"); got != "" {
		t.Errorf("swap 挂载应忽略, got %q", got)
	}
	if got := pickMount(mounts, "nvme0n1"); got != "" {
		t.Errorf("无挂载应返回空, got %q", got)
	}
}
