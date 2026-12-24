package cpu

import (
	"math"
	"sort"
	"time"
)

const clkTck = 100 // USER_HZ, Linux 用户态恒定 100; Windows 侧按 10ms/tick 对齐

// Proc 是一份进程渲染项; CPUPct 单核口径(100% = 吃满一核, 同 top),
// NaN = 差分未就绪(新进程首 tick)。
type Proc struct {
	PID    int
	Name   string
	CPUPct float64
	RSSKB  uint64
}

// Snapshot 是一份不可变渲染视图。缺测值一律 NaN, UI 渲染为 `–`。
type Snapshot struct {
	At    time.Time
	Ready bool
	Err   string

	Model    string
	NCPU     int
	Temp     float64 // °C
	CurGHz   float64
	MaxGHz   float64
	Governor string

	Usage             float64 // 总使用率 %
	UserP, SysP, IOWP float64
	Per               []float64 // 每核使用率 %

	Load                   [3]float64
	Run, Tot               int
	RunKnown               bool // Run 是否可信(Linux loadavg 有运行数; Win 只有总线程数)
	Handles, NProcs        int  // 句柄/进程数; 0=无源(UI 显 –)
	CtxtPS, IntrPS, SirqPS float64
	UptimeS                float64

	Procs []Proc
	Hist  []float64 // 总使用率历史
}

// TopCPU 返回按 CPU% 降序的前 n 个进程(同值按 PID 稳定)。
func (s Snapshot) TopCPU(n int) []Proc {
	v := append([]Proc(nil), s.Procs...)
	sort.SliceStable(v, func(i, j int) bool {
		if math.IsNaN(v[i].CPUPct) {
			return false
		}
		if math.IsNaN(v[j].CPUPct) {
			return true
		}
		if v[i].CPUPct != v[j].CPUPct {
			return v[i].CPUPct > v[j].CPUPct
		}
		return v[i].PID < v[j].PID
	})
	return head(v, n)
}

func trimOldest(v []float64, max int) []float64 {
	if len(v) > max {
		return append([]float64(nil), v[len(v)-max:]...)
	}
	return v
}

func head(v []Proc, n int) []Proc {
	if len(v) > n {
		return v[:n]
	}
	return v
}
