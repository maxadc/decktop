// P1 remote-web-prd §3.2(进程表前 N)/GWT-R12(每主机 ≤20KB/s)/红线4(不含命令行)。
// 回归锁: 增量帧/全量帧的进程表条数封顶、排序口径、帧体积。
package agent

import (
	"encoding/json"
	"testing"
	"time"

	cpumon "decktop/internal/cpu"
	gpumem "decktop/internal/mem"
)

func manyProcs(n int) []cpumon.Proc {
	out := make([]cpumon.Proc, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, cpumon.Proc{
			PID: 1000 + i, Name: "proc-" + string(rune('a'+i%26)),
			CPUPct: float64(i % 100), RSSKB: uint64(1000 + i*7),
		})
	}
	return out
}

// 进程表 top-N: cpu 侧按 CPU% 降序 ≤20, mem 侧按 RSS 降序 ≤20; 帧 JSON 体积不随进程总数涨。
func TestProcsTopNAndFrameSize(t *testing.T) {
	s := NewLocalSource(time.Second, 120)
	now := time.Now()
	ps := manyProcs(518)
	cs := cpumon.Snapshot{At: now, Ready: true, Usage: 10, NCPU: 16, Procs: ps}
	mps := make([]gpumem.Proc, 0, len(ps))
	for _, p := range ps {
		mps = append(mps, gpumem.Proc{PID: p.PID, Name: p.Name, CPUPct: p.CPUPct, RSSKB: p.RSSKB})
	}
	ms := gpumem.Snapshot{At: now, Ready: true, UsedPct: 50, Procs: mps}
	s.store(cs)
	s.store(ms)
	f := s.FullFrame()
	if f.CPU == nil || f.Mem == nil {
		t.Fatal("cpu/mem 段缺失")
	}
	if len(f.CPU.Procs) > procsTopN || len(f.Mem.Procs) > procsTopN {
		t.Fatalf("进程表未封顶: cpu=%d mem=%d (上限 %d)", len(f.CPU.Procs), len(f.Mem.Procs), procsTopN)
	}
	// 排序: cpu 首条应是 CPUPct 最大(99); mem 首条应是 RSSKB 最大(1000+517*7)。
	if got, want := f.CPU.Procs[0].PID, 1000+99; got != want {
		t.Fatalf("cpu procs 应按 CPU%% 降序, 首条 PID=%d want %d", got, want)
	}
	if got, want := f.Mem.Procs[0].PID, 1000+517; got != want {
		t.Fatalf("mem procs 应按 RSS 降序, 首条 PID=%d want %d", got, want)
	}
	// 红线3/红线4: 不带命令行(ProcW 无 cmdline 字段)。
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	raw := string(b)
	for _, bad := range []string{"cmdline", "/usr/bin", "argv"} {
		if contains(raw, bad) {
			t.Fatalf("帧含命令行痕迹 %q", bad)
		}
	}
	// GWT-R12: 默认 1s 采样, 帧体 ≤ 20KB(单帧 ≲ 全量历史首帧不计; 此处只含标量+20+20 进程)。
	if len(b) > 12*1024 {
		t.Fatalf("帧体积 %d B 超预算(应 ≤12KB)", len(b))
	}
	// 增量帧同样封顶。
	f2 := s.buildFrame(true)
	if f2.CPU != nil && (len(f2.CPU.Procs) > procsTopN || len(f2.Mem.Procs) > procsTopN) {
		t.Fatalf("增量帧进程表未封顶: %d/%d", len(f2.CPU.Procs), len(f2.Mem.Procs))
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
