// Package cpu 通过 procfs/sysfs 周期采集 CPU 使用率、每核占用、事件速率、
// 温度/频率与每进程 CPU 占用, 维护历史曲线。零外部进程。
package cpu

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// times 是一段采样窗口内的 CPU 时间累加值(内核 tick)。
// user 含 nice; system 含 irq+softirq; busy = total − idle − iowait。
type times struct {
	total, busy, user, system, iowait float64
}

// parseStat 解析 /proc/stat: 聚合行 + 每核行 + ctxt/intr/softirq 总计数。
func parseStat(s string) (agg times, per []times, ctxt, intr, sirq float64, err error) {
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch {
		case f[0] == "cpu":
			agg = sumTimes(f[1:])
		case strings.HasPrefix(f[0], "cpu"):
			per = append(per, sumTimes(f[1:]))
		case f[0] == "ctxt", f[0] == "intr", f[0] == "softirq":
			v, _ := strconv.ParseFloat(f[1], 64)
			switch f[0] {
			case "ctxt":
				ctxt = v
			case "intr":
				intr = v
			default:
				sirq = v
			}
		}
	}
	if len(per) == 0 {
		return agg, nil, 0, 0, 0, errors.New("proc/stat 缺少 cpu 行")
	}
	return agg, per, ctxt, intr, sirq, nil
}

// sumTimes 累加 cpu 行字段(内核老版本字段可缺, 缺为 0)。
func sumTimes(f []string) times {
	var v [10]float64
	for i := 0; i < len(f) && i < 10; i++ {
		v[i], _ = strconv.ParseFloat(f[i], 64)
	}
	t := times{
		user:   v[0] + v[1],
		system: v[2] + v[5] + v[6],
		iowait: v[4],
	}
	for _, x := range v {
		t.total += x
	}
	t.busy = t.total - v[3] - v[4] // 减 idle 与 iowait
	return t
}

// usageOf 区间使用率%; 窗口无增量返回 NaN。
func usageOf(prev, cur times) float64 {
	d := cur.total - prev.total
	if d <= 0 {
		return math.NaN()
	}
	return (cur.busy - prev.busy) / d * 100
}

// shareOf 区间内某分项(如 user/system/iowait)占 CPU 总时间的百分比。
func shareOf(prev, cur times, sel func(times) float64) float64 {
	d := cur.total - prev.total
	if d <= 0 {
		return math.NaN()
	}
	return (sel(cur) - sel(prev)) / d * 100
}

// parseLoadavg 解析 "l1 l5 l15 run/total lastpid"。
func parseLoadavg(s string) (l1, l5, l15 float64, run, tot int, err error) {
	f := strings.Fields(s)
	if len(f) < 4 {
		return 0, 0, 0, 0, 0, errors.New("loadavg 字段不足")
	}
	pf := func(x string) float64 { v, _ := strconv.ParseFloat(x, 64); return v }
	l1, l5, l15 = pf(f[0]), pf(f[1]), pf(f[2])
	rt := strings.SplitN(f[3], "/", 2)
	if len(rt) == 2 {
		run, _ = strconv.Atoi(rt[0])
		tot, _ = strconv.Atoi(rt[1])
	}
	return l1, l5, l15, run, tot, nil
}

// parseUptime 取第一个字段(系统运行秒)。
func parseUptime(s string) (float64, error) {
	f := strings.Fields(s)
	if len(f) < 1 {
		return 0, errors.New("uptime 为空")
	}
	return strconv.ParseFloat(f[0], 64)
}
