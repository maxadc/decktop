//go:build linux

package gpu

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 端到端(注入假 nvidia-smi): 主查询温度 [N/A] → NaN; 进程表按显存降序、
// 进程名读 /proc/<pid>/comm; 快照带 HistU 与 Ready。
func TestMonitorSampleTempProcs(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "1234"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "1234", "comm"), []byte("python\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewMonitor(10)
	m.procRoot = dir
	m.alt = nil // 隔离平台 alt 后端, 单测不依赖真机显卡
	m.smi = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "--query-gpu="):
			return []byte("0,RTX 4080 SUPER,620.70.10,16,32768,32768,50,320,[N/A],GPU-abc\n"), nil
		case strings.Contains(joined, "--query-compute-apps="):
			return []byte("20,GPU-abc,100\n10,GPU-abc,900\n"), nil
		default:
			return []byte("CUDA Version: 13.50\n"), nil
		}
	}
	m.sample()
	s := m.snapshot()
	if !s.Ready {
		t.Fatal("采样成功应 Ready")
	}
	if len(s.States) != 1 {
		t.Fatalf("应 1 块卡, got %+v", s.States)
	}
	if !math.IsNaN(s.States[0].Temp) {
		t.Fatalf("温度 [N/A] 应 NaN, got %v", s.States[0].Temp)
	}
	if len(s.HistU[0]) != 1 || s.HistU[0][0] != 16 {
		t.Fatalf("util 历史应 [16], got %v", s.HistU[0])
	}
	ps := s.Procs[0]
	if len(ps) != 2 {
		t.Fatalf("应 2 个进程, got %+v", ps)
	}
	if ps[0].MemMiB != 900 || ps[0].Name != "10" { // 无 comm 文件回退数字串
		t.Fatalf("进程应显存降序: %+v", ps)
	}
	if ps[1].PID != 20 || ps[1].MemMiB != 100 {
		t.Fatalf("进程序错误: %+v", ps)
	}
}

// 进程名读 /proc/<pid>/comm; 卡消失时进程节同步移除。
func TestMonitorProcNameAndPrune(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "77"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "77", "comm"), []byte("train.py\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewMonitor(10)
	m.procRoot = dir
	m.alt = nil // 隔离平台 alt 后端, 单测不依赖真机显卡
	noCard := false
	m.smi = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "--query-compute-apps="):
			return []byte("77,GPU-a,512\n"), nil
		case strings.Contains(joined, "--query-gpu="):
			if noCard {
				return []byte(""), nil
			}
			return []byte("0,RTX,620,5,1024,2048,50,320,62,GPU-a\n"), nil
		}
		return nil, nil
	}
	m.sample()
	s := m.snapshot()
	if len(s.Procs[0]) != 1 || s.Procs[0][0].Name != "train.py" {
		t.Fatalf("进程名应读 comm: %+v", s.Procs[0])
	}
	// 拔卡: 主查询空 → 快照进程节同步移除
	noCard = true
	m.sample()
	s = m.snapshot()
	if s.HasData() {
		t.Fatalf("拔卡后应无卡: %+v", s.States)
	}
	if len(s.Procs) != 0 {
		t.Fatalf("拔卡后进程节应移除: %+v", s.Procs)
	}
}

// 假 nvidia-smi 注入 8 卡(乱序输出) → 快照严格按 Index 升序(多卡验收)。
func TestMonitorMultiCardOrder(t *testing.T) {
	m := NewMonitor(10)
	m.alt = nil // 隔离平台 alt 后端
	m.smi = func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		switch {
		case strings.Contains(joined, "--query-compute-apps="):
			return []byte(""), nil
		case strings.Contains(joined, "--query-gpu="):
			var b strings.Builder
			for _, idx := range []int{5, 0, 7, 2, 4, 1, 6, 3} { // 乱序
				fmt.Fprintf(&b, "%d,RTX %d,620,%d,1024,2048,50,320,62,GPU-%d\n", idx, idx, idx*3, idx)
			}
			return []byte(b.String()), nil
		}
		return []byte("CUDA Version: 13.50\n"), nil
	}
	m.sample()
	s := m.snapshot()
	if len(s.States) != 8 {
		t.Fatalf("应 8 卡, got %d", len(s.States))
	}
	for i, st := range s.States {
		if st.Index != i {
			t.Fatalf("应升序 GPU0..7: %+v", st)
		}
	}
}
