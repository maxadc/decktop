package net

import (
	"math"
	"time"
)

var nan = math.NaN()

// RatePoint 是一块网卡某方向一帧的速率。At 记录差分采样的墙上时刻,
// 供读数"5s均"按最近 5 秒**墙上时间窗**过滤(同 disk.RatePoint, PRD §3.2)。
type RatePoint struct {
	At  time.Time
	Bps float64
}

// Vals 把点位序列摊平成纯数值序列(曲线绘制层只需要数值)。
func Vals(ps []RatePoint) []float64 {
	out := make([]float64, len(ps))
	for i, p := range ps {
		out[i] = p.Bps
	}
	return out
}

// avg5Win 是"5s均"读数的墙上时间窗宽(PRD §3.2 焊死, 不随 -i 变)。
const avg5Win = 5 * time.Second

// Avg5 墙上时间最近 5 秒内采样帧速率的简单平均, 窗锚定末帧采样时刻
// (纯派生, 暂停冻结快照重画数值不变)。历史覆盖不足 5 秒或窗内无点
// 返回 NaN(渲染 –); -i 5s 时退化为等于当前值(非 bug)。
func Avg5(ps []RatePoint) float64 {
	if len(ps) == 0 {
		return nan
	}
	first, last := ps[0], ps[len(ps)-1]
	if last.At.Sub(first.At) < avg5Win {
		return nan // 有效历史不足 5 秒, 均值不可信
	}
	cut := last.At.Add(-avg5Win)
	var sum float64
	var n int
	for _, p := range ps {
		if p.At.After(cut) { // 恰好压线的一帧不计(-i 5s 时窗内只剩末帧)
			sum += p.Bps
			n++
		}
	}
	if n == 0 {
		return nan
	}
	return sum / float64(n)
}

// Peak 曲线显示窗口(整个留存历史)内速率最大值, 与曲线最高点互证;
// 窗口内从未有流量(全 0)返回 NaN(渲染 –, –≠0 红线)。
func Peak(ps []RatePoint) float64 {
	best := 0.0
	for _, p := range ps {
		if p.Bps > best {
			best = p.Bps
		}
	}
	if best <= 0 {
		return nan
	}
	return best
}
