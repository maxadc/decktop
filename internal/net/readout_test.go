package net

import (
	"math"
	"testing"
	"time"
)

// 5s均按墙上时间窗(锚定末帧), 非"最后 N 个点": 点间隔刻意非均匀。
func TestAvg5WallClockWindow(t *testing.T) {
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return t0.Add(d) }
	ps := []RatePoint{
		{At: at(0), Bps: 90},
		{At: at(2 * time.Second), Bps: 0},
		{At: at(5 * time.Second), Bps: 30},
		{At: at(6 * time.Second), Bps: 50},
		{At: at(7 * time.Second), Bps: 70},
	}
	// 窗 (2s,7s] = {30,50,70} → 50; "最后5个点"会得 (90+0+30+50+70)/5=48。
	if got := Avg5(ps); got != 50 {
		t.Fatalf("5s均应按墙上时间=50, got %v", got)
	}
	// 覆盖 <5s → –
	if got := Avg5([]RatePoint{{At: at(0)}, {At: at(4 * time.Second), Bps: 1}}); !math.IsNaN(got) {
		t.Errorf("覆盖不足 5s 应 –, got %v", got)
	}
	// -i 5s 退化单点 = 当前值
	if got := Avg5([]RatePoint{{At: at(0), Bps: 9}, {At: at(5 * time.Second), Bps: 7}}); got != 7 {
		t.Errorf("-i 5s 应退化为末帧值 7, got %v", got)
	}
	if got := Avg5(nil); !math.IsNaN(got) {
		t.Errorf("空历史应 –, got %v", got)
	}
}

func TestPeakAndVals(t *testing.T) {
	t0 := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	ps := []RatePoint{{At: t0, Bps: 3}, {At: t0.Add(time.Second), Bps: 94}, {At: t0.Add(3 * time.Second), Bps: 8}}
	if got := Peak(ps); got != 94 {
		t.Errorf("峰应=序列最大值 94, got %v", got)
	}
	if got := Peak([]RatePoint{{At: t0}, {At: t0.Add(time.Second)}}); !math.IsNaN(got) {
		t.Errorf("窗口内从未有流量峰应 –(–≠0), got %v", got)
	}
	if got := Peak(nil); !math.IsNaN(got) {
		t.Errorf("空历史峰应 –, got %v", got)
	}
	if v := Vals(ps); len(v) != 3 || v[1] != 94 {
		t.Errorf("Vals 摊平错误: %v", v)
	}
}
