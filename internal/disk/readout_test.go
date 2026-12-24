package disk

import (
	"math"
	"testing"
	"time"
)

var t0 = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func at(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }

// 5s均必须按墙上时间窗过滤(锚定末帧时刻), 不是"最后 5 个点"——
// 夹具点间隔刻意非均匀(1/1/3/4/1/2/2s), 两种口径结果不同。
func TestAvg5WallClockWindow(t *testing.T) {
	ps := []RatePoint{
		{At: at(0), RBps: 100},
		{At: at(1), RBps: 0},
		{At: at(2), RBps: 0},
		{At: at(5), RBps: 0},
		{At: at(9), RBps: 0}, // 恰好压 5s 线(末帧 14s): 不计入
		{At: at(10), RBps: 20},
		{At: at(12), RBps: 40},
		{At: at(14), RBps: 60},
	}
	// 窗 (9s,14s] = {20,40,60} → 40; 若按"最后5个点"会得 (0+0+0+20+40)/5=12。
	if got := Avg5Read(ps); got != 40 {
		t.Fatalf("5s均应按墙上时间=40, got %v", got)
	}
	if got := Avg5Write(ps); got != 0 {
		t.Fatalf("写方向全 0 帧均值应=0(测得空闲, 显示 0 非 –), got %v", got)
	}
}

func TestAvg5CoverageBoundary(t *testing.T) {
	// 历史覆盖 4s(<5s)→ –(不造数)
	if got := Avg5Read([]RatePoint{{At: at(0), RBps: 50}, {At: at(4), RBps: 10}}); !math.IsNaN(got) {
		t.Errorf("覆盖不足 5s 应 –, got %v", got)
	}
	// -i 5s: 覆盖恰好 5s, 窗内只剩末帧一点 → 退化为当前值(PRD §4: 非 bug)
	if got := Avg5Read([]RatePoint{{At: at(0), RBps: 50}, {At: at(5), RBps: 12}}); got != 12 {
		t.Errorf("-i 5s 应退化为末帧值 12, got %v", got)
	}
	if got := Avg5Read(nil); !math.IsNaN(got) {
		t.Errorf("空历史应 –, got %v", got)
	}
	// 窗内点数与帧间隔无关: 2.5s 间隔的 3 个点同样入窗取均值
	ps := []RatePoint{{At: at(0), WBps: 9}, {At: at(2.5), WBps: 3}, {At: at(5), WBps: 6}}
	if got := Avg5Write(ps); got != 4.5 { // 窗 (0,5] = {3,6}
		t.Errorf("非均匀间隔应入窗 {3,6} 均值 4.5, got %v", got)
	}
}

func TestPeak(t *testing.T) {
	ps := []RatePoint{
		{At: at(0), RBps: 1e6, WBps: 5e6},
		{At: at(2), RBps: 253e6, WBps: 2e6},
		{At: at(4), RBps: 2e6, WBps: 9e6},
	}
	if got := PeakRead(ps); got != 253e6 {
		t.Errorf("读峰应=序列最大值 253e6, got %v", got)
	}
	if got := PeakWrite(ps); got != 9e6 {
		t.Errorf("写峰只看 WBps 应=9e6, got %v", got)
	}
	// 窗口内从未有 IO → –(NaN); –≠0 语义分离(PRD §4 红线)
	zero := []RatePoint{{At: at(0)}, {At: at(2), RBps: 0, WBps: 0}}
	if got := PeakRead(zero); !math.IsNaN(got) {
		t.Errorf("全 0 盘峰应 –, got %v", got)
	}
	if got := PeakWrite(zero); !math.IsNaN(got) {
		t.Errorf("全 0 盘写峰应 –, got %v", got)
	}
	if got := PeakRead(nil); !math.IsNaN(got) {
		t.Errorf("空历史峰应 –, got %v", got)
	}
}
