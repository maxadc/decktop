package cpu

import (
	"math"
	"testing"
)

const stat1 = `cpu  100 0 100 800 0 0 0 0 0 0
cpu0 50 0 50 400 0 0 0 0 0 0
cpu1 50 0 50 400 0 0 0 0 0 0
intr 1000 1 2 3
ctxt 5000
processes 10
procs_running 1
procs_blocked 0
softirq 300 1 2
btime 1700000000
`

const stat2 = `cpu  200 0 200 1400 0 0 0 0 0 0
cpu0 100 0 100 400 0 0 0 0 0 0
cpu1 50 0 50 1000 0 0 0 0 0 0
intr 2000 1 2 3
ctxt 7000
processes 12
procs_running 3
procs_blocked 1
softirq 500 1 2
btime 1700000000
`

func TestParseStat(t *testing.T) {
	agg, per, ctxt, intr, sirq, err := parseStat(stat1)
	if err != nil {
		t.Fatal(err)
	}
	if agg.total != 1000 || agg.busy != 200 {
		t.Errorf("聚合行 total/busy 应为 1000/200, got %v/%v", agg.total, agg.busy)
	}
	if len(per) != 2 || per[0].total != 500 {
		t.Errorf("per-cpu 解析错误: %+v", per)
	}
	if ctxt != 5000 || intr != 1000 || sirq != 300 {
		t.Errorf("ctxt/intr/sirq 错误: %v %v %v", ctxt, intr, sirq)
	}
	if _, _, _, _, _, err := parseStat("garbage"); err == nil {
		t.Error("无 cpu 行应报错")
	}
}

func almost(v, want float64) bool { return math.Abs(v-want) < 1e-9 }

func TestDiffUsage(t *testing.T) {
	pa, perA, _, _, _, _ := parseStat(stat1)
	pb, perB, c2, i2, s2, _ := parseStat(stat2)

	if u := usageOf(pa, pb); !almost(u, 25) { // busyD 200 / totalD 800
		t.Errorf("总使用率应 25%%, got %v", u)
	}
	if u := usageOf(pa, pa); !math.IsNaN(u) {
		t.Errorf("dt=0 应 NaN, got %v", u)
	}
	// 每核: cpu0 busyD 100/totalD 100 = 100%; cpu1 busyD 0 → 0%
	if u := usageOf(perA[0], perB[0]); !almost(u, 100) {
		t.Errorf("cpu0 应 100%%, got %v", u)
	}
	if u := usageOf(perA[1], perB[1]); !almost(u, 0) {
		t.Errorf("cpu1 应 0%%, got %v", u)
	}
	// 细分份额: U=(100)/800=12.5, S=(100)/800=12.5, W=0
	if s := shareOf(pa, pb, func(x times) float64 { return x.user }); !almost(s, 12.5) {
		t.Errorf("U%% 应 12.5, got %v", s)
	}
	if s := shareOf(pa, pb, func(x times) float64 { return x.system }); !almost(s, 12.5) {
		t.Errorf("S%% 应 12.5, got %v", s)
	}
	if s := shareOf(pa, pb, func(x times) float64 { return x.iowait }); !almost(s, 0) {
		t.Errorf("W%% 应 0, got %v", s)
	}
	if !almost(c2-5000, 2000) || !almost(i2-1000, 1000) || !almost(s2-300, 200) {
		t.Errorf("计数器差分错误: %v %v %v", c2, i2, s2)
	}
}

func TestParseLoadavgUptime(t *testing.T) {
	l1, l5, l15, run, tot, err := parseLoadavg("0.50 0.40 0.30 2/345 999\n")
	if err != nil || !almost(l1, 0.5) || !almost(l5, 0.4) || !almost(l15, 0.3) || run != 2 || tot != 345 {
		t.Errorf("loadavg 解析错误: %v %v %v %v/%v %v", l1, l5, l15, run, tot, err)
	}
	if _, _, _, _, _, err := parseLoadavg("x"); err == nil {
		t.Error("坏 loadavg 应报错")
	}
	u, err := parseUptime("12345.67 23456.78\n")
	if err != nil || !almost(u, 12345.67) {
		t.Errorf("uptime 解析错误: %v %v", u, err)
	}
}
