package gpu

import (
	"errors"
	"strings"
	"testing"
)

type fakeAlt struct {
	states []State
	procs  map[int][]Proc
	err    error
}

func (f *fakeAlt) sampleAlt() ([]State, map[int][]Proc, error) {
	return f.states, f.procs, f.err
}

// 混合机器: nvidia-smi 卡 + alt 卡并存, alt 索引偏移 nvMax+1 防碰撞。
func TestMonitorAltMerge(t *testing.T) {
	m := NewMonitor(10)
	m.alt = &fakeAlt{states: []State{{
		Index: 0, Name: "amdgpu 1002:7D0", Util: 30, MemUsed: 1024, MemTotal: 8192,
	}}}
	m.smi = func(args ...string) ([]byte, error) {
		return []byte("0,RTX 4080,620.70,16,32768,32768,50,320,62,GPU-abc\n"), nil
	}
	m.sample()
	s := m.snapshot()
	if len(s.States) != 2 {
		t.Fatalf("应 2 块卡, got %+v", s.States)
	}
	if s.States[0].Index != 0 || s.States[1].Index != 1 {
		t.Fatalf("索引应 0(nv)+1(alt 偏移), got %d,%d", s.States[0].Index, s.States[1].Index)
	}
	if s.States[1].Name != "amdgpu 1002:7D0" {
		t.Fatalf("alt 卡名: %+v", s.States[1])
	}
	if len(s.HistU[1]) != 1 || s.HistU[1][0] != 30 {
		t.Fatalf("alt 利用率历史: %v", s.HistU[1])
	}
}

// smi 失败不影响 alt 路径; alt 进程表补进程名(读 procRoot 夹具)。
func TestMonitorAltOnlyAndProcs(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(10)
	m.procRoot = dir
	m.alt = &fakeAlt{
		states: []State{{Index: 0, Name: "i915 8086:7D55", Util: 7}},
		procs:  map[int][]Proc{0: {{PID: 4242, MemMiB: 512}, {PID: 4243, MemMiB: 64}}},
	}
	m.smi = func(args ...string) ([]byte, error) {
		return []byte("nvidia-smi: not found"), errors.New("exec: nvidia-smi: not found")
	}
	m.sample()
	s := m.snapshot()
	if !s.Ready || !s.HasData() {
		t.Fatalf("alt 成功应 Ready+有卡: %+v", s)
	}
	if s.States[0].Index != 0 || s.States[0].Name != "i915 8086:7D55" {
		t.Fatalf("alt 卡: %+v", s.States[0])
	}
	if s.Err == "" || !strings.Contains(s.Err, "nvidia-smi") {
		t.Fatalf("smi 错误应保留在 Err: %q", s.Err)
	}
	ps := s.Procs[0]
	if len(ps) != 2 || ps[0].MemMiB != 512 || ps[1].MemMiB != 64 {
		t.Fatalf("alt 进程表应显存降序: %+v", ps)
	}
	if ps[0].Name == "" {
		t.Fatal("alt 进程名应经 procName 补齐")
	}
}

// alt 出错时错误并入 lastErr, 不影响已有 nvidia 状态。
func TestMonitorAltError(t *testing.T) {
	m := NewMonitor(10)
	m.alt = &fakeAlt{err: errors.New("pdh boom")}
	m.smi = func(args ...string) ([]byte, error) {
		return []byte("0,RTX,620,16,1,1,50,320,62,GPU-abc\n"), nil
	}
	m.sample()
	if !strings.Contains(m.lastErr, "pdh boom") {
		t.Fatalf("lastErr 应含 alt 错误: %q", m.lastErr)
	}
	if len(m.states) != 1 {
		t.Fatalf("nvidia 状态应保留: %+v", m.states)
	}
}
