// P1 remote-web-prd §3.1/§3.2(一个二进制三角色 / 只读协议)。
// 约束对照: 红线4(口径归 Go 一份: 派生读数在 agent 算好随帧下发), U3(原始序列不平滑),
// U4(NaN→null→`–`), GWT-R4(首帧全量+历史, 之后增量)。
// LocalSource 复用现有五个采集 Monitor(gpu/cpu/mem/disk/net), 每采样周期把
// 快照翻译成线协议 Frame: 全量帧含完整历史, 增量帧只带新点(序列按长度/时刻差分)。
package agent

import (
	"context"
	"math"
	"os"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"

	cpumon "decktop/internal/cpu"
	diskmon "decktop/internal/disk"
	"decktop/internal/gpu"
	gpumem "decktop/internal/mem"
	gpunet "decktop/internal/net"
)

// Feed 是服务器依赖的帧源抽象(便于单测注入假源)。
type Feed interface {
	FullFrame() Frame                  // 当前全量帧(含 history_size 点历史)
	Subscribe() (<-chan Frame, func()) // 后续增量帧; 第二返回值退订
}

// LocalSource 本机采集源: 拥有并驱动五个 Monitor, 周期出帧并广播给订阅者。
type LocalSource struct {
	interval    time.Duration
	historySize int

	mu   sync.Mutex
	cpu  *cpumon.Snapshot
	mem  *gpumem.Snapshot
	disk *diskmon.Snapshot
	net  *gpunet.Snapshot
	gpu  *gpu.Snapshot

	subsMu sync.Mutex
	subs   map[chan Frame]struct{}

	// 增量差分基准(全量帧建立基准, 增量帧消费; diffMu 保护)。
	diffMu      sync.Mutex
	prevHistLen map[string]int
	prevAt      map[string]int64
	seq         int64
	closed      chan struct{}
	once        sync.Once
}

func NewLocalSource(interval time.Duration, historySize int) *LocalSource {
	return &LocalSource{
		interval:    interval,
		historySize: historySize,
		subs:        map[chan Frame]struct{}{},
		prevHistLen: map[string]int{},
		prevAt:      map[string]int64{},
		closed:      make(chan struct{}),
	}
}

// Run 阻塞: 起五个 Monitor 消费 + builder 周期把增量帧广播给订阅者, ctx 取消时返回。
func (s *LocalSource) Run(ctx context.Context) {
	gpuCh := make(chan gpu.Snapshot, 1)
	cpuCh := make(chan cpumon.Snapshot, 1)
	memCh := make(chan gpumem.Snapshot, 1)
	diskCh := make(chan diskmon.Snapshot, 1)
	netCh := make(chan gpunet.Snapshot, 1)

	go gpu.NewMonitor(s.historySize).Run(ctx, s.interval, gpuCh)
	go cpumon.NewMonitor(s.historySize).Run(ctx, s.interval, cpuCh)
	go gpumem.NewMonitor(s.historySize).Run(ctx, s.interval, memCh)
	go diskmon.NewMonitor(s.historySize).Run(ctx, s.interval, diskCh)
	go gpunet.NewMonitor(s.historySize).Run(ctx, s.interval, netCh)

	// Monitor.Run 阻塞发送(cap=1), 必须有消费循环持续排空存入 latest。
	stop := make(chan struct{})
	var wg sync.WaitGroup
	consume := func(ch chan any) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case v := <-ch:
					s.store(v)
				case <-stop:
					return
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	consume(wrapCh(gpuCh))
	consume(wrapCh(cpuCh))
	consume(wrapCh(memCh))
	consume(wrapCh(diskCh))
	consume(wrapCh(netCh))

	t := time.NewTicker(s.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			close(stop)
			wg.Wait()
			return
		case <-s.closed:
			close(stop)
			wg.Wait()
			return
		case <-t.C:
			f := s.buildFrame(true) // 增量帧
			s.broadcast(f)
		}
	}
}

// Subscribe 注册一个增量帧订阅; 缓冲满时丢帧(客户端靠帧龄判离线, 不背压)。
func (s *LocalSource) Subscribe() (<-chan Frame, func()) {
	ch := make(chan Frame, 4)
	s.subsMu.Lock()
	s.subs[ch] = struct{}{}
	s.subsMu.Unlock()
	return ch, func() {
		s.subsMu.Lock()
		delete(s.subs, ch)
		s.subsMu.Unlock()
	}
}

func (s *LocalSource) broadcast(f Frame) {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	for ch := range s.subs {
		select {
		case ch <- f:
		default: // 满则丢, 不阻塞其它订阅者
		}
	}
}

// Close 停止源(消费循环退出)。
func (s *LocalSource) Close() { s.once.Do(func() { close(s.closed) }) }

func (s *LocalSource) store(v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch x := v.(type) {
	case gpu.Snapshot:
		s.gpu = &x
	case cpumon.Snapshot:
		s.cpu = &x
	case gpumem.Snapshot:
		s.mem = &x
	case diskmon.Snapshot:
		s.disk = &x
	case gpunet.Snapshot:
		s.net = &x
	}
}

func wrapCh[T any](ch chan T) chan any {
	out := make(chan any, cap(ch))
	go func() {
		for v := range ch {
			out <- v
		}
		close(out)
	}()
	return out
}

// --- 帧构建 -------------------------------------------------------------

func (s *LocalSource) snapshot() (cpu *cpumon.Snapshot, mem *gpumem.Snapshot, disk *diskmon.Snapshot, net *gpunet.Snapshot, gpuS *gpu.Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cpu, s.mem, s.disk, s.net, s.gpu
}

// FullFrame 由最新快照构建全量帧(含完整历史), 供流客户端接入时补历史;
// 同时把当前序列尾/长度记为增量基准(首个增量帧只带其后的新点)。
func (s *LocalSource) FullFrame() Frame {
	c, m, d, n, g := s.snapshot()
	f := s.meta()
	f.Full = true
	if c != nil {
		f.CPU = cpuPart(c, nil) // s=nil → 历史全量直出
	} else {
		f.CPU = &CPUPart{}
	}
	if m != nil {
		f.Mem = memPart(m, nil)
	} else {
		f.Mem = &MemPart{}
	}
	if d != nil {
		f.Disk = diskPart(d, nil)
	} else {
		f.Disk = &DiskPart{}
	}
	if n != nil {
		f.Net = netPart(n, nil)
	} else {
		f.Net = &NetPart{}
	}
	if g != nil {
		f.GPU = gpuPart(g, nil)
	}
	s.markBaseline(c, m, d, n, g)
	return f
}

// markBaseline 以当前各序列的尾部时刻/长度为增量基准。
func (s *LocalSource) markBaseline(c *cpumon.Snapshot, m *gpumem.Snapshot, d *diskmon.Snapshot, n *gpunet.Snapshot, g *gpu.Snapshot) {
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	if c != nil {
		s.prevHistLen["cpu"] = len(c.Hist)
	}
	if m != nil {
		s.prevHistLen["mem"] = len(m.Hist)
	}
	if d != nil {
		for name, rates := range d.Rates {
			if len(rates) > 0 {
				s.prevAt["disk-rate:"+name] = milli(rates[len(rates)-1].At)
			}
		}
		for name, h := range d.Hist {
			s.prevHistLen["disk-busy:"+name] = len(h)
		}
	}
	if n != nil {
		for name, ps := range n.HistRX {
			if len(ps) > 0 {
				s.prevAt["net-rx:"+name] = milli(ps[len(ps)-1].At)
			}
		}
		for name, ps := range n.HistTX {
			if len(ps) > 0 {
				s.prevAt["net-tx:"+name] = milli(ps[len(ps)-1].At)
			}
		}
	}
	if g != nil {
		for i, h := range g.HistU {
			s.prevHistLen["gpu-u:"+strconv.Itoa(i)] = len(h)
		}
		for i, h := range g.HistM {
			s.prevHistLen["gpu-m:"+strconv.Itoa(i)] = len(h)
		}
		for i, h := range g.HistP {
			s.prevHistLen["gpu-p:"+strconv.Itoa(i)] = len(h)
		}
	}
}

func (s *LocalSource) meta() Frame {
	hn, _ := os.Hostname()
	f := Frame{
		Proto:       Proto,
		IntervalMS:  s.interval.Milliseconds(),
		WindowSec:   s.interval.Seconds() * float64(s.historySize),
		HistorySize: s.historySize,
		Host: HostInfo{
			Name: hn,
			OS:   runtime.GOOS,
			Arch: runtime.GOARCH,
		},
	}
	if c, _, _, _, _ := s.snapshot(); c != nil {
		f.Host.UptimeS = c.UptimeS
	}
	return f
}

// buildFrame 构建帧; inc=true 为增量帧(序列只带新点), inc=false 为全量。
// 未就绪的域也发兜底段(Ready=false), 保证 §3.2 必含节齐全。
func (s *LocalSource) buildFrame(inc bool) Frame {
	c, m, d, n, g := s.snapshot()
	f := s.meta()
	f.Full = !inc
	s.seq++
	f.Seq = s.seq
	var diff *LocalSource
	if inc {
		diff = s
	}
	if c != nil {
		f.CPU = cpuPart(c, diff)
	} else {
		f.CPU = &CPUPart{}
	}
	if m != nil {
		f.Mem = memPart(m, diff)
	} else {
		f.Mem = &MemPart{}
	}
	if d != nil {
		f.Disk = diskPart(d, diff)
	} else {
		f.Disk = &DiskPart{}
	}
	if n != nil {
		f.Net = netPart(n, diff)
	} else {
		f.Net = &NetPart{}
	}
	if g != nil {
		f.GPU = gpuPart(g, diff)
	}
	return f
}

// nextHist 增量: 按长度差取尾部新点; 环形缓冲满(长度不减)则取末 1 点。
// s==nil 为全量路径: 原样返回。
func nextHist(key string, cur []float64, s *LocalSource) []float64 {
	if s == nil {
		return cur
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	prev := s.prevHistLen[key]
	if len(cur) > prev && prev > 0 {
		out := append([]float64(nil), cur[len(cur)-(len(cur)-prev):]...)
		s.prevHistLen[key] = len(cur)
		return out
	}
	if len(cur) > 0 {
		s.prevHistLen[key] = len(cur)
		return []float64{cur[len(cur)-1]}
	}
	s.prevHistLen[key] = 0
	return nil
}

// nextAt 增量: 只保留 At 严格大于上次记录的时刻; 返回 nil 表示无新点。
// s==nil 为全量路径: 原样返回全部时刻。
func nextAt(key string, ats []int64, s *LocalSource) []int64 {
	if s == nil {
		return ats
	}
	s.diffMu.Lock()
	defer s.diffMu.Unlock()
	prev := s.prevAt[key]
	var out []int64
	for _, a := range ats {
		if a > prev {
			out = append(out, a)
		}
	}
	if len(out) > 0 {
		s.prevAt[key] = out[len(out)-1]
	}
	return out
}

func cpuPart(c *cpumon.Snapshot, s *LocalSource) *CPUPart {
	p := &CPUPart{
		Ready: c.Ready, Err: c.Err, At: milli(c.At),
		Model: c.Model, NCPU: c.NCPU,
		Usage: c.Usage, UserP: c.UserP, SysP: c.SysP, IOWP: c.IOWP,
		Per: c.Per, Procs: []ProcW{},
		Temp: F(c.Temp), CurGHz: F(c.CurGHz), MaxGHz: F(c.MaxGHz),
		Governor: c.Governor, Run: c.Run, Tot: c.Tot, RunKnown: c.RunKnown,
		Handles: c.Handles, NProcs: c.NProcs,
		CtxtPS: F(c.CtxtPS), IntrPS: F(c.IntrPS), SirqPS: F(c.SirqPS),
	}
	for i, l := range c.Load {
		p.Load[i] = F(l)
	}
	p.Hist = nextHist("cpu", c.Hist, s)
	// PRD §3.2: 进程表只发前 N(≤20), 按 CPU% 降序; 全量 518 条会打爆 GWT-R12 ≤20KB/s 带宽。
	rows := make([]procRow, 0, len(c.Procs))
	for _, pr := range c.Procs {
		rows = append(rows, procRow{PID: pr.PID, Name: pr.Name, CPUPct: pr.CPUPct, RSSKB: pr.RSSKB})
	}
	for _, pr := range topProcs(rows, procsTopN, false) {
		p.Procs = append(p.Procs, ProcW{PID: pr.PID, Name: pr.Name, CPU: F(pr.CPUPct), RSSKB: pr.RSSKB})
	}
	return p
}

func memPart(m *gpumem.Snapshot, s *LocalSource) *MemPart {
	p := &MemPart{
		Ready: m.Ready, Err: m.Err, At: milli(m.At),
		TotalKB: m.Info.TotalKB, AvailKB: m.Info.AvailKB,
		CachedKB: m.Info.CachedKB, SReclaimKB: m.Info.SReclaimKB,
		ShmemKB: m.Info.ShmemKB, KernelStackKB: m.Info.KernelStackKB,
		PageTablesKB: m.Info.PageTablesKB, VmallocKB: m.Info.VmallocKB,
		CommittedKB:   m.Info.CommittedKB,
		CommitLimitKB: m.Info.CommitLimitKB, SwapTotalKB: m.Info.SwapTotalKB,
		SwapFreeKB: m.Info.SwapFreeKB, UsedPct: m.UsedPct,
		UsedKB: m.UsedKB, CacheSumKB: m.CacheSumKB, SwapUsedKB: m.SwapUsedKB,
		CommitPct: F(m.CommitPct), Procs: []ProcW{},
	}
	p.Hist = nextHist("mem", m.Hist, s)
	// PRD §3.2: mem 侧只发按内存(RSS)降序前 N(≤20)。
	mrows := make([]procRow, 0, len(m.Procs))
	for _, pr := range m.Procs {
		mrows = append(mrows, procRow{PID: pr.PID, Name: pr.Name, CPUPct: pr.CPUPct, RSSKB: pr.RSSKB})
	}
	for _, pr := range topProcs(mrows, procsTopN, true) {
		p.Procs = append(p.Procs, ProcW{PID: pr.PID, Name: pr.Name, CPU: F(pr.CPUPct), RSSKB: pr.RSSKB})
	}
	return p
}

func diskPart(d *diskmon.Snapshot, s *LocalSource) *DiskPart {
	p := &DiskPart{Ready: d.Ready, Err: d.Err, At: milli(d.At), Disks: []DiskW{}}
	for _, dk := range d.Disks {
		rates := d.Rates[dk.Name]
		w := DiskW{
			Name: dk.Name, Model: dk.Model, Mount: dk.Mount,
			BusyPct: dk.BusyPct, RespMs: F(dk.RespMs),
			RBps: dk.RBps, WBps: dk.WBps, Temp: F(dk.Temp),
			BusyHist: nextHist("disk-busy:"+dk.Name, d.Hist[dk.Name], s),
			Deriv: DiskWDeriv{
				R: F(dk.RBps), R5: F(diskmon.Avg5Read(rates)), RPk: F(diskmon.PeakRead(rates)),
				W: F(dk.WBps), W5: F(diskmon.Avg5Write(rates)), WPk: F(diskmon.PeakWrite(rates)),
			},
		}
		var ats []int64
		for _, rp := range rates {
			ats = append(ats, milli(rp.At))
		}
		keep := nextAt("disk-rate:"+dk.Name, ats, s)
		if s != nil && len(keep) == 0 {
			w.RatePts = nil // 无新点
		} else {
			keepSet := map[int64]bool{}
			for _, a := range keep {
				keepSet[a] = true
			}
			for _, rp := range rates {
				if s != nil && !keepSet[milli(rp.At)] {
					continue
				}
				w.RatePts = append(w.RatePts, RatePtW{At: milli(rp.At), R: rp.RBps, W: rp.WBps})
			}
		}
		p.Disks = append(p.Disks, w)
	}
	return p
}

func netPart(n *gpunet.Snapshot, s *LocalSource) *NetPart {
	p := &NetPart{Ready: n.Ready, Err: n.Err, At: milli(n.At), TCP: n.TCP, UDP: n.UDP, Ifaces: []IfaceW{}}
	for _, ifi := range n.Ifaces {
		rx, tx := n.HistRX[ifi.Name], n.HistTX[ifi.Name]
		w := IfaceW{
			Name: ifi.Name, Down: ifi.Down, IP: ifi.IP,
			RBps: ifi.RBps, TBps: ifi.TBps,
			Deriv: IfaceWDeriv{
				R: F(ifi.RBps), R5: F(gpunet.Avg5(rx)), RPk: F(gpunet.Peak(rx)),
				W: F(ifi.TBps), W5: F(gpunet.Avg5(tx)), WPk: F(gpunet.Peak(tx)),
			},
		}
		w.RxPts = ratePtsW(rx, nextAt("net-rx:"+ifi.Name, milliPts(rx), s), s)
		w.TxPts = ratePtsW(tx, nextAt("net-tx:"+ifi.Name, milliPts(tx), s), s)
		p.Ifaces = append(p.Ifaces, w)
	}
	return p
}

func milliPts(ps []gpunet.RatePoint) []int64 {
	out := make([]int64, len(ps))
	for i, p := range ps {
		out[i] = milli(p.At)
	}
	return out
}

// ratePtsW: s==nil 全量直出; 增量时只保留 keep 时刻的点(keep 空 → nil)。
func ratePtsW(ps []gpunet.RatePoint, keep []int64, s *LocalSource) []RatePtW {
	if s == nil {
		var out []RatePtW
		for _, p := range ps {
			out = append(out, RatePtW{At: milli(p.At), R: p.Bps})
		}
		return out
	}
	if len(keep) == 0 {
		return nil
	}
	keepSet := map[int64]bool{}
	for _, a := range keep {
		keepSet[a] = true
	}
	var out []RatePtW
	for _, p := range ps {
		if keepSet[milli(p.At)] {
			out = append(out, RatePtW{At: milli(p.At), R: p.Bps})
		}
	}
	return out
}

func gpuPart(g *gpu.Snapshot, s *LocalSource) *GPUPart {
	p := &GPUPart{Ready: g.Ready, Err: g.Err, Driver: g.Driver, Cuda: g.Cuda}
	key := strconv.Itoa
	for _, st := range g.States {
		p.States = append(p.States, GPUStateW{
			Index: st.Index, Name: st.Name, DriverVer: st.DriverVer,
			Util: st.Util, MemUsed: st.MemUsed, MemTotal: st.MemTotal,
			Power: F(st.Power), PowerLim: F(st.PowerLim), Temp: F(st.Temp),
		})
	}
	if len(g.HistU) > 0 {
		p.HistU = map[string][]float64{}
		p.HistM = map[string][]float64{}
		p.HistP = map[string][]float64{}
		for i, h := range g.HistU {
			p.HistU[key(i)] = nextHist("gpu-u:"+key(i), h, s)
		}
		for i, h := range g.HistM {
			p.HistM[key(i)] = nextHist("gpu-m:"+key(i), h, s)
		}
		for i, h := range g.HistP {
			p.HistP[key(i)] = nextHist("gpu-p:"+key(i), h, s)
		}
	}
	if len(g.Procs) > 0 {
		p.Procs = map[string][]GPUProcW{}
		for i, ps := range g.Procs {
			var out []GPUProcW
			for _, pr := range ps {
				out = append(out, GPUProcW{PID: pr.PID, Name: pr.Name, MemMiB: pr.MemMiB})
			}
			p.Procs[key(i)] = out
		}
	}
	return p
}

// procsTopN 是每帧随带进程表的上限(PRD §3.2 "进程表前 N"; 带宽 GWT-R12)。
const procsTopN = 20

// procRow 是 cpu.Proc / mem.Proc 的公共投影(两包 Proc 结构同形但为不同类型)。
type procRow struct {
	PID    int
	Name   string
	CPUPct float64
	RSSKB  uint64
}

// topProcs 取前 n 条(byRSS=false 按 CPU% 降序, true 按 RSS 降序), 数值相等按 PID 稳定;
// NaN(新进程首 tick)排最后; 入参不修改。
func topProcs(in []procRow, n int, byRSS bool) []procRow {
	v := append([]procRow(nil), in...)
	sort.SliceStable(v, func(i, j int) bool {
		a, b := v[i], v[j]
		if byRSS {
			if a.RSSKB != b.RSSKB {
				return a.RSSKB > b.RSSKB
			}
			return a.PID < b.PID
		}
		an, bn := math.IsNaN(a.CPUPct), math.IsNaN(b.CPUPct)
		if an || bn {
			return !an && bn
		}
		if a.CPUPct != b.CPUPct {
			return a.CPUPct > b.CPUPct
		}
		return a.PID < b.PID
	})
	if len(v) > n {
		v = v[:n]
	}
	return v
}
