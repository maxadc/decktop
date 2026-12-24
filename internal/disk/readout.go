package disk

import "time"

// RatePoint 是一块盘一帧的读/写速率。At 记录差分采样的墙上时刻, 供读数
// "5s均"按最近 5 秒**墙上时间窗**过滤(io-net-readout PRD §3.2: 不是"最后5个点")。
type RatePoint struct {
	At   time.Time
	RBps float64
	WBps float64
}

// avg5Win 是"5s均"读数的墙上时间窗宽(PRD §3.2 焊死, 不随 -i 变)。
const avg5Win = 5 * time.Second

// Avg5Read/Avg5Write: 墙上时间最近 5 秒内采样帧速率的简单平均, 窗锚定末帧
// 采样时刻(纯派生、与渲染时刻无关 → 暂停冻结快照重画数值不变)。
// 历史覆盖不足 5 秒返回 NaN(渲染 –, 不造数); -i 5s 时窗内仅末帧一点,
// 退化为等于当前值(PRD §4: 非 bug)。
func Avg5Read(ps []RatePoint) float64  { return avg5(ps, selR) }
func Avg5Write(ps []RatePoint) float64 { return avg5(ps, selW) }

// PeakRead/PeakWrite: 曲线显示窗口(整个留存历史)内该方向速率最大值,
// 与曲线最高点互证。窗口内从未有 IO(全 0)返回 NaN(渲染 –;
// –=无可信数据, 0=测得空闲, 两个承诺不得混用, PRD §4 红线)。
func PeakRead(ps []RatePoint) float64  { return peak(ps, selR) }
func PeakWrite(ps []RatePoint) float64 { return peak(ps, selW) }

var (
	selR = func(p RatePoint) float64 { return p.RBps }
	selW = func(p RatePoint) float64 { return p.WBps }
)

func avg5(ps []RatePoint, sel func(RatePoint) float64) float64 {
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
			sum += sel(p)
			n++
		}
	}
	if n == 0 {
		return nan
	}
	return sum / float64(n)
}

func peak(ps []RatePoint, sel func(RatePoint) float64) float64 {
	best := 0.0
	for _, p := range ps {
		if v := sel(p); v > best {
			best = v
		}
	}
	if best <= 0 {
		return nan // 窗口内从未有 IO
	}
	return best
}
