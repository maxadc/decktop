package disk

import (
	"math"
	"time"
)

var nan = math.NaN()

// Disk 是一块物理盘的区间指标 + 标识信息。
type Disk struct {
	Name    string  // 内核设备名, 如 nvme0n1
	Model   string  // 型号(可空)
	Mount   string  // 主挂载点(可空)
	BusyPct float64 // 0-100
	RespMs  float64 // NaN = 区间无 IO
	RBps    float64
	WBps    float64
	Temp    float64 // °C; NaN = 缺测(SATA 无 sysfs 源)
	// 终值(口径根治: 后端算好, UI/Web 纯渲染); NaN = 未就绪。
	Avg5R float64
	Avg5W float64
	PeakR float64
	PeakW float64
}

// Snapshot 是一份不可变的渲染视图, 附带每盘活动时间历史(0-100)与
// 每盘读/写速率历史(带采样时刻, 供信息带"5s均/峰"读数纯派生, PRD io-net-readout §3.1)。
type Snapshot struct {
	At    time.Time
	Disks []Disk
	Hist  map[string][]float64
	Rates map[string][]RatePoint
	Ready bool // 至少完成过一轮"两帧差分", 指标可信
	Err   string
}

func (s Snapshot) HasData() bool { return len(s.Disks) > 0 }

func trimOldest[T any](v []T, max int) []T {
	if len(v) > max {
		return append([]T(nil), v[len(v)-max:]...)
	}
	return v
}

// finalizeDiskDeriv 每盘 5s均/峰 终值(唯一口径源; 本地/远程两端同源同函数)。
func finalizeDiskDeriv(disks []Disk, rates map[string][]RatePoint) {
	for i := range disks {
		ps := rates[disks[i].Name]
		disks[i].Avg5R, disks[i].Avg5W = Avg5Read(ps), Avg5Write(ps)
		disks[i].PeakR, disks[i].PeakW = PeakRead(ps), PeakWrite(ps)
	}
}
