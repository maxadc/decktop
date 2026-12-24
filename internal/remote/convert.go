// P1 remote-web-prd 红线4(口径归 Go 一份)——把协议帧翻译成现有页面的
// 原生 Snapshot 形状, 页面代码零改动复用; 序列时刻用 agent 下发时刻(不用本机时钟),
// 页面内纯函数派生(5s均/峰)因此与 agent 同刻一致。GWT-R5。
package remote

import (
	"strconv"
	"time"

	"decktop/internal/agent"
	cpumon "decktop/internal/cpu"
	diskmon "decktop/internal/disk"
	"decktop/internal/gpu"
	gpumem "decktop/internal/mem"
	gpunet "decktop/internal/net"
)

// Snapshots 返回五份原生快照(顺序: cpu, mem, disk, net, gpu); ok=false 表示尚无数据。
func (c *Client) Snapshots() (cp cpumon.Snapshot, mm gpumem.Snapshot, dd diskmon.Snapshot, nn gpunet.Snapshot, gg gpu.Snapshot, ok bool) {
	c.mu.Lock()
	f := c.last
	has := !c.lastAt.IsZero()
	histCpu := append([]float64(nil), c.histCpu...)
	histMem := append([]float64(nil), c.histMem...)
	diskBusy := c.diskBusy
	diskRate := c.diskRate
	netRX, netTX := c.netRX, c.netTX
	gpuU, gpuM, gpuP := c.gpuU, c.gpuM, c.gpuP
	c.mu.Unlock()
	if !has {
		return
	}
	ok = true

	if f.CPU != nil {
		p := f.CPU
		cp = cpumon.Snapshot{
			At: time.UnixMilli(p.At), Ready: p.Ready, Err: p.Err,
			Model: p.Model, NCPU: p.NCPU,
			Usage: p.Usage, UserP: p.UserP, SysP: p.SysP, IOWP: p.IOWP,
			Per: p.Per, Temp: agent.Fv(p.Temp), CurGHz: agent.Fv(p.CurGHz),
			MaxGHz: agent.Fv(p.MaxGHz), Governor: p.Governor,
			Run: p.Run, Tot: p.Tot, RunKnown: p.RunKnown,
			Handles: p.Handles, NProcs: p.NProcs,
			CtxtPS: agent.Fv(p.CtxtPS), IntrPS: agent.Fv(p.IntrPS), SirqPS: agent.Fv(p.SirqPS),
			UptimeS: f.Host.UptimeS, Hist: histCpu,
		}
		for i := range p.Load {
			cp.Load[i] = agent.Fv(p.Load[i])
		}
		for _, pr := range p.Procs {
			cp.Procs = append(cp.Procs, cpumon.Proc{PID: pr.PID, Name: pr.Name,
				CPUPct: agent.Fv(pr.CPU), RSSKB: pr.RSSKB})
		}
	}

	if f.Mem != nil {
		p := f.Mem
		mm = gpumem.Snapshot{
			At: time.UnixMilli(p.At), Ready: p.Ready, Err: p.Err,
			Info: gpumem.Info{
				TotalKB: p.TotalKB, AvailKB: p.AvailKB, CachedKB: p.CachedKB,
				SReclaimKB: p.SReclaimKB,
				ShmemKB:    p.ShmemKB, KernelStackKB: p.KernelStackKB,
				PageTablesKB: p.PageTablesKB, VmallocKB: p.VmallocKB,
				CommittedKB: p.CommittedKB, CommitLimitKB: p.CommitLimitKB,
				SwapTotalKB: p.SwapTotalKB, SwapFreeKB: p.SwapFreeKB,
			},
			UsedPct: p.UsedPct, Hist: histMem,
			UsedKB: p.UsedKB, CacheSumKB: p.CacheSumKB, SwapUsedKB: p.SwapUsedKB,
			CommitPct: agent.Fv(p.CommitPct),
		}
		// 旧 agent(无终值字段)回落: 客户端补算, 保证升级期混版不显 0。
		if mm.Info.TotalKB > mm.Info.AvailKB && mm.UsedKB == 0 {
			mm.UsedKB = mm.Info.TotalKB - mm.Info.AvailKB
		}
		if mm.CacheSumKB == 0 {
			mm.CacheSumKB = mm.Info.CachedKB + mm.Info.SReclaimKB
		}
		if mm.SwapUsedKB == 0 && mm.Info.SwapTotalKB > mm.Info.SwapFreeKB {
			mm.SwapUsedKB = mm.Info.SwapTotalKB - mm.Info.SwapFreeKB
		}
		for _, pr := range p.Procs {
			mm.Procs = append(mm.Procs, gpumem.Proc{PID: pr.PID, Name: pr.Name,
				CPUPct: agent.Fv(pr.CPU), RSSKB: pr.RSSKB})
		}
	}

	if f.Disk != nil {
		dd = diskmon.Snapshot{At: time.UnixMilli(f.Disk.At), Ready: f.Disk.Ready, Err: f.Disk.Err,
			Hist: map[string][]float64{}, Rates: map[string][]diskmon.RatePoint{}}
		for _, w := range f.Disk.Disks {
			dd.Disks = append(dd.Disks, diskmon.Disk{
				Name: w.Name, Model: w.Model, Mount: w.Mount,
				BusyPct: w.BusyPct, RespMs: agent.Fv(w.RespMs),
				RBps: w.RBps, WBps: w.WBps, Temp: agent.Fv(w.Temp),
				Avg5R: agent.Fv(w.Deriv.R5), Avg5W: agent.Fv(w.Deriv.W5),
				PeakR: agent.Fv(w.Deriv.RPk), PeakW: agent.Fv(w.Deriv.WPk),
			})
		}
		for name, h := range diskBusy {
			dd.Hist[name] = append([]float64(nil), h...)
		}
		for name, pts := range diskRate {
			var out []diskmon.RatePoint
			for _, p := range pts {
				out = append(out, diskmon.RatePoint{At: time.UnixMilli(p.At), RBps: p.R, WBps: p.W})
			}
			dd.Rates[name] = out
		}
	}

	if f.Net != nil {
		nn = gpunet.Snapshot{At: time.UnixMilli(f.Net.At), Ready: f.Net.Ready, Err: f.Net.Err,
			TCP: f.Net.TCP, UDP: f.Net.UDP,
			HistRX: map[string][]gpunet.RatePoint{}, HistTX: map[string][]gpunet.RatePoint{}}
		for _, w := range f.Net.Ifaces {
			nn.Ifaces = append(nn.Ifaces, gpunet.Iface{
				Name: w.Name, Down: w.Down, IP: w.IP, RBps: w.RBps, TBps: w.TBps,
				Avg5Down: agent.Fv(w.Deriv.R5), PeakDown: agent.Fv(w.Deriv.RPk),
				Avg5Up: agent.Fv(w.Deriv.W5), PeakUp: agent.Fv(w.Deriv.WPk),
			})
		}
		for name, pts := range netRX {
			var out []gpunet.RatePoint
			for _, p := range pts {
				out = append(out, gpunet.RatePoint{At: time.UnixMilli(p.At), Bps: p.R})
			}
			nn.HistRX[name] = out
		}
		for name, pts := range netTX {
			var out []gpunet.RatePoint
			for _, p := range pts {
				out = append(out, gpunet.RatePoint{At: time.UnixMilli(p.At), Bps: p.R})
			}
			nn.HistTX[name] = out
		}
	}

	if f.GPU != nil {
		gg = gpu.Snapshot{Driver: f.GPU.Driver, Cuda: f.GPU.Cuda, Err: f.GPU.Err,
			Ready: f.GPU.Ready, HistU: map[int][]float64{}, HistM: map[int][]float64{},
			HistP: map[int][]float64{}, Procs: map[int][]gpu.Proc{}}
		for _, w := range f.GPU.States {
			gg.States = append(gg.States, gpu.State{
				Index: w.Index, Name: w.Name, DriverVer: w.DriverVer,
				Util: w.Util, MemUsed: w.MemUsed, MemTotal: w.MemTotal,
				Power: agent.Fv(w.Power), PowerLim: agent.Fv(w.PowerLim), Temp: agent.Fv(w.Temp),
			})
		}
		for k, h := range gpuU {
			if i, err := strconv.Atoi(k); err == nil {
				gg.HistU[i] = append([]float64(nil), h...)
			}
		}
		for k, h := range gpuM {
			if i, err := strconv.Atoi(k); err == nil {
				gg.HistM[i] = append([]float64(nil), h...)
			}
		}
		for k, h := range gpuP {
			if i, err := strconv.Atoi(k); err == nil {
				gg.HistP[i] = append([]float64(nil), h...)
			}
		}
		for k, ps := range f.GPU.Procs {
			i, err := strconv.Atoi(k)
			if err != nil {
				continue
			}
			for _, pr := range ps {
				gg.Procs[i] = append(gg.Procs[i], gpu.Proc{PID: pr.PID, Name: pr.Name, MemMiB: pr.MemMiB})
			}
		}
	}
	return
}
