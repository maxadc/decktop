//go:build linux

package mem

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

const meminfo1 = `MemTotal:       1000000 kB
MemFree:         100000 kB
MemAvailable:    500000 kB
Buffers:           9000 kB
Cached:          300000 kB
Shmem:            50000 kB
SReclaimable:     20000 kB
SwapTotal:            0 kB
SwapFree:             0 kB
Committed_AS:   1350000 kB
CommitLimit:    500000 kB
KernelStack:      18000 kB
PageTables:        2200 kB
VmallocUsed:       7500 kB
HugePages_Total:       0
`

func TestParseMeminfo(t *testing.T) {
	m := parseMeminfo(meminfo1)
	if m.TotalKB != 1000000 || m.AvailKB != 500000 || m.FreeKB != 100000 {
		t.Errorf("基础字段错误: %+v", m)
	}
	if m.CachedKB != 300000 || m.SReclaimKB != 20000 || m.ShmemKB != 50000 {
		t.Errorf("缓存字段错误: %+v", m)
	}
	if m.SwapTotalKB != 0 || m.CommittedKB != 1350000 || m.CommitLimitKB != 500000 {
		t.Errorf("提交/swap 字段错误: %+v", m)
	}
	if m.KernelStackKB != 18000 || m.PageTablesKB != 2200 || m.VmallocKB != 7500 {
		t.Errorf("内核内存字段错误: %+v", m)
	}
}

func writeTree(t *testing.T, dir string) string {
	t.Helper()
	proc := filepath.Join(dir, "proc")
	if err := os.MkdirAll(proc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proc, "meminfo"), []byte(meminfo1), 0o644); err != nil {
		t.Fatal(err)
	}
	d := filepath.Join(proc, "1")
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	stat := "1 (job) S 0 0 0 0 0 0 0 0 0 0 14 44 0 0 20 0 1 0 1 1 0"
	for _, f := range [][2]string{{"stat", stat}, {"statm", "1523470 2495 291 0 0 0 0"}} {
		if err := os.WriteFile(filepath.Join(d, f[0]), []byte(f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return proc
}

func TestMonitorSnapshot(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeTree(t, dir)

	m.sample()
	s := m.snapshot()
	if !s.Ready {
		t.Fatal("meminfo 是仪表型数据, 首帧即应 Ready")
	}
	if math.Abs(s.UsedPct-50) > 1e-9 {
		t.Errorf("已用率应 50%%, got %v", s.UsedPct)
	}
	if len(s.Hist) != 1 {
		t.Errorf("历史应写入 1 点: %+v", s.Hist)
	}
	if s.CommittedKB != 1350000 || s.CommitLimitKB != 500000 {
		t.Errorf("提交量错误: %v/%v", s.CommittedKB, s.CommitLimitKB)
	}
	tops := s.TopRSS(8)
	if len(tops) != 1 || tops[0].Name != "job" || tops[0].RSSKB == 0 {
		t.Fatalf("进程表错误: %+v", tops)
	}
	if !math.IsNaN(tops[0].CPUPct) {
		t.Errorf("新进程 CPU%% 应 NaN, got %v", tops[0].CPUPct)
	}

	// 读失败沿用上帧
	if err := os.RemoveAll(m.procRoot); err != nil {
		t.Fatal(err)
	}
	m.sample()
	s2 := m.snapshot()
	if s2.Err == "" || s2.TotalKB == 0 {
		t.Fatalf("读失败应带 Err 且沿用旧值: %+v", s2)
	}
}
