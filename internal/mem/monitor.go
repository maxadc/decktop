// Package mem 通过 procfs 周期采集内存仪表值(已用/可用/缓存/提交/内核内存)
// 与每进程 RSS, 维护使用率历史。零外部进程。
package mem

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const clkTck = 100

// Info 是 /proc/meminfo 关键字段(kB)。
type Info struct {
	TotalKB, AvailKB, FreeKB   uint64
	CachedKB, SReclaimKB       uint64
	BuffersKB, ShmemKB         uint64
	SwapTotalKB, SwapFreeKB    uint64
	CommittedKB, CommitLimitKB uint64
	KernelStackKB              uint64
	PageTablesKB               uint64
	VmallocKB                  uint64
}

// parseMeminfo 按 "Name: 值 kB" 提取字段; 缺失字段为 0。
func parseMeminfo(s string) Info {
	var m Info
	for _, line := range strings.Split(s, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		switch strings.TrimSpace(name) {
		case "MemTotal":
			m.TotalKB = v
		case "MemAvailable":
			m.AvailKB = v
		case "MemFree":
			m.FreeKB = v
		case "Cached":
			m.CachedKB = v
		case "SReclaimable":
			m.SReclaimKB = v
		case "Buffers":
			m.BuffersKB = v
		case "Shmem":
			m.ShmemKB = v
		case "SwapTotal":
			m.SwapTotalKB = v
		case "SwapFree":
			m.SwapFreeKB = v
		case "Committed_AS":
			m.CommittedKB = v
		case "CommitLimit":
			m.CommitLimitKB = v
		case "KernelStack":
			m.KernelStackKB = v
		case "PageTables":
			m.PageTablesKB = v
		case "VmallocUsed":
			m.VmallocKB = v
		}
	}
	return m
}

// deriveDisplay 终值计算(唯一口径源): 已用/缓存和/swap已用/提交率。
// 两平台 sample() 共用; UI/Web 只渲染这些终值, 不再自行计算。
func deriveDisplay(info *Info) (usedKB, cacheSumKB, swapUsedKB uint64, commitPct float64) {
	if info.TotalKB > info.AvailKB {
		usedKB = info.TotalKB - info.AvailKB
	}
	cacheSumKB = info.CachedKB + info.SReclaimKB
	if info.SwapTotalKB > info.SwapFreeKB {
		swapUsedKB = info.SwapTotalKB - info.SwapFreeKB
	}
	commitPct = math.NaN()
	if info.CommitLimitKB > 0 {
		commitPct = float64(info.CommittedKB) / float64(info.CommitLimitKB) * 100
	}
	return usedKB, cacheSumKB, swapUsedKB, commitPct
}

// Proc 是进程渲染项; CPUPct 单核口径, NaN = 差分未就绪。
type Proc struct {
	PID    int
	Name   string
	CPUPct float64
	RSSKB  uint64
}

// Snapshot 是一份不可变渲染视图。
type Snapshot struct {
	At    time.Time
	Ready bool
	Err   string

	Info
	UsedPct float64   // (Total−Available)/Total, 首帧即有
	Hist    []float64 // 使用率历史
	// 终值字段(后端算好, UI/Web 纯渲染 — 口径根治 2026-12-25):
	UsedKB     uint64  // Total−Avail(已用)
	CacheSumKB uint64  // Cached+SReclaimable(缓存和)
	SwapUsedKB uint64  // SwapTotal−SwapFree
	CommitPct  float64 // Committed/CommitLimit*100; NaN=无上限源
	Procs      []Proc
}

// TopRSS 返回按驻留内存降序的前 n 个进程(同值按 PID 稳定)。
func trimOldest(v []float64, max int) []float64 {
	if len(v) > max {
		return append([]float64(nil), v[len(v)-max:]...)
	}
	return v
}

func (s Snapshot) TopRSS(n int) []Proc {
	v := append([]Proc(nil), s.Procs...)
	sort.SliceStable(v, func(i, j int) bool {
		if v[i].RSSKB != v[j].RSSKB {
			return v[i].RSSKB > v[j].RSSKB
		}
		return v[i].PID < v[j].PID
	})
	if len(v) > n {
		return v[:n]
	}
	return v
}
