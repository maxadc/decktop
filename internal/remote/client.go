// P1 remote-web-prd §3.3/§3.4/红线1(离线显式过期)/红线4(口径归 Go)。
// 约束对照: 红线1(EOF ∪ 帧龄>2×周期 → offline, 保留最后快照), 红线4(派生读数随帧下发,
// 客户端只用 agent 时刻锚定的序列做纯函数派生, 不用本机时钟), GWT-R5/R7。
// Client 订阅一个远程 agent 的 NDJSON 流: 全量帧重置序列环, 增量帧追加;
// 断线/超时进入 offline(保留数据), 退避重连(1s→30s), 重连成功发 reset 事件(粘滞轴清零)。
package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"decktop/internal/agent"
)

// 主机连接状态(§3.3 状态机)。
const (
	StConnecting = "connecting"
	StLive       = "live"
	StOffline    = "offline"
	StAuth       = "auth-failed"
	StProto      = "proto-mismatch"
)

// Host 是一台远程主机配置(config.yml hosts: 节 / 运行时添加)。
type Host struct {
	Name  string
	Addr  string // http://host:port 或 host:port(补 scheme)
	Token string
}

// NormalizeAddr 补全 scheme 与默认端口(省略端口→7575, §3.5), 去掉路径部分。
func NormalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return ""
	}
	scheme := "http"
	rest := addr
	if i := strings.Index(addr, "://"); i >= 0 {
		scheme, rest = addr[:i], addr[i+3:]
	}
	if j := strings.Index(rest, "/"); j >= 0 {
		rest = rest[:j]
	}
	if !strings.HasPrefix(rest, "[") && strings.Count(rest, ":") == 0 {
		rest += ":7575"
	}
	return scheme + "://" + rest
}

// ErrAuth 表示 401/403。
var ErrAuth = errors.New("agent 鉴权失败(401/403)")

// ErrProto 表示协议版本不匹配。
var ErrProto = errors.New("协议版本不匹配")

// Client 管理一台远程主机的连接与最新数据。
type Client struct {
	Host Host

	mu       sync.Mutex
	status   string
	last     agent.Frame
	lastAt   time.Time
	offlineS time.Time // offline 起点(过期 N 按它累计)
	seq      int64

	// 序列环(增量帧追加, 全量帧重置; 供转原生 Snapshot)。
	histCpu, histMem []float64
	diskBusy         map[string][]float64
	diskRate         map[string][]agent.RatePtW
	netRX, netTX     map[string][]agent.RatePtW
	gpuU, gpuM, gpuP map[string][]float64
	historySize      int

	subsMu sync.Mutex
	subs   map[chan agent.Frame]struct{}

	resets chan struct{} // 重连成功=新上下文(粘滞轴清零信号)
	wake   chan struct{} // Retry() 手动重试唤醒
	closed chan struct{}
	once   sync.Once
	httpc  *http.Client
}

func NewClient(h Host) *Client {
	return &Client{
		Host:        Host{Name: h.Name, Addr: NormalizeAddr(h.Addr), Token: h.Token},
		status:      StConnecting,
		diskBusy:    map[string][]float64{},
		diskRate:    map[string][]agent.RatePtW{},
		netRX:       map[string][]agent.RatePtW{},
		netTX:       map[string][]agent.RatePtW{},
		gpuU:        map[string][]float64{},
		gpuM:        map[string][]float64{},
		gpuP:        map[string][]float64{},
		historySize: 120,
		resets:      make(chan struct{}, 1),
		wake:        make(chan struct{}, 1),
		closed:      make(chan struct{}),
		httpc:       &http.Client{Timeout: 0}, // 流式长连接; 超时由帧龄看门狗兜底
	}
}

// Close 停止连接循环。
func (c *Client) Close() { c.once.Do(func() { close(c.closed) }) }

// Retry 手动重试(r 键): 唤醒退避等待立即重连。
func (c *Client) Retry() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// Card 是主机总览一行/一卡所需的摘要(全部直取 agent 随帧值, 红线4 不重算)。
type Card struct {
	Has     bool
	HostNm  string // agent 上报主机名
	OS      string
	CPU     float64
	Mem     float64
	Disk    float64 // 最热盘 busy%
	HasDisk bool
	NetD    float64 // 全部 up 网卡下行合计
	NetU    float64
	HasNet  bool
	GPU     float64 // 首卡 util%; 无卡 NaN
	GPUPow  float64 // 首卡功率 W; 缺测 NaN
	HasGPU  bool
	WinSec  float64 // 窗口 W(=history_size×interval)
}

// Card 从最后一帧现算摘要(纯读取, 无重算口径)。
func (c *Client) Card() Card {
	c.mu.Lock()
	f, has := c.last, !c.lastAt.IsZero()
	c.mu.Unlock()
	out := Card{Has: has, GPU: math.NaN(), GPUPow: math.NaN()}
	if !has {
		return out
	}
	out.HostNm, out.OS = f.Host.Name, f.Host.OS
	out.WinSec = f.WindowSec
	if f.CPU != nil {
		out.CPU = f.CPU.Usage
	}
	if f.Mem != nil {
		out.Mem = f.Mem.UsedPct
	}
	if f.Disk != nil && len(f.Disk.Disks) > 0 {
		out.HasDisk = true
		for _, d := range f.Disk.Disks {
			if d.BusyPct > out.Disk {
				out.Disk = d.BusyPct
			}
		}
	}
	if f.Net != nil && len(f.Net.Ifaces) > 0 {
		for _, i := range f.Net.Ifaces {
			if i.Down {
				continue
			}
			out.HasNet = true
			out.NetD += i.RBps
			out.NetU += i.TBps
		}
	}
	if f.GPU != nil && len(f.GPU.States) > 0 {
		s := f.GPU.States[0]
		out.HasGPU = true
		out.GPU = s.Util
		if s.Power != nil {
			out.GPUPow = *s.Power
		}
	}
	return out
}

// Summary 返回总览行用的摘要: 总CPU%、内存已用%、是否已有数据。
func (c *Client) Summary() (cpuPct, memPct float64, ok bool) {
	c.mu.Lock()
	f := c.last
	has := !c.lastAt.IsZero()
	c.mu.Unlock()
	if !has {
		return -1, -1, false
	}
	if f.CPU != nil {
		cpuPct = f.CPU.Usage
	}
	if f.Mem != nil {
		memPct = f.Mem.UsedPct
	}
	return cpuPct, memPct, true
}

// Status 返回(状态, 离线秒数, 最后帧距今年龄秒, 是否有数据)。
func (c *Client) Status() (st string, offS, ageS float64, has bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	age := 0.0
	if !c.lastAt.IsZero() {
		age = time.Since(c.lastAt).Seconds()
	}
	if c.status == StOffline && !c.offlineS.IsZero() {
		offS = time.Since(c.offlineS).Seconds()
	}
	return c.status, offS, age, !c.lastAt.IsZero()
}

// Resets 返回重连成功事件流(带缓冲 1, 合并脉冲)。
func (c *Client) Resets() <-chan struct{} { return c.resets }

// Subscribe 注册帧订阅(增量+全量都转发); 第二返回值退订。
func (c *Client) Subscribe() (<-chan agent.Frame, func()) {
	ch := make(chan agent.Frame, 4)
	c.subsMu.Lock()
	if c.subs == nil {
		c.subs = map[chan agent.Frame]struct{}{}
	}
	c.subs[ch] = struct{}{}
	c.subsMu.Unlock()
	return ch, func() {
		c.subsMu.Lock()
		delete(c.subs, ch)
		c.subsMu.Unlock()
	}
}

func (c *Client) broadcast(f agent.Frame) {
	c.subsMu.Lock()
	defer c.subsMu.Unlock()
	for ch := range c.subs {
		select {
		case ch <- f:
		default:
		}
	}
}

// Run 阻塞连接循环: 连接→读流→断线退避重连; ctx/Close 退出。
func (c *Client) Run(ctx context.Context) {
	// 帧龄看门狗: 半开连接(无 EOF)也能 ≤2×周期判离线(D, GWT-R7)。
	stopWD := make(chan struct{})
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-stopWD:
				return
			case <-ctx.Done():
				return
			case <-c.closed:
				return
			case <-t.C:
				c.mu.Lock()
				ms := c.last.IntervalMS // 临界区内直读, 不得再调 intervalDur(会重入死锁)
				if c.status == StLive && !c.lastAt.IsZero() && ms > 0 &&
					time.Since(c.lastAt) > 2*time.Duration(ms)*time.Millisecond {
					c.status = StOffline
					if c.offlineS.IsZero() {
						c.offlineS = time.Now()
					}
				}
				c.mu.Unlock()
			}
		}
	}()
	defer close(stopWD)

	backoff := time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.closed:
			return
		default:
		}
		err := c.connOnce(ctx)
		c.mu.Lock()
		switch {
		case errors.Is(err, ErrAuth):
			c.status = StAuth
		case errors.Is(err, ErrProto):
			c.status = StProto
		default:
			if c.status != StOffline {
				c.status = StOffline
			}
			if c.offlineS.IsZero() {
				c.offlineS = time.Now()
			}
		}
		c.mu.Unlock()
		// 退避 1s→30s; 鉴权/协议错用长退避不刷屏。
		wait := backoff
		if errors.Is(err, ErrAuth) || errors.Is(err, ErrProto) {
			wait = 10 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-c.closed:
			return
		case <-c.wake:
			continue // 手动重试: 立即重连
		case <-time.After(wait):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) intervalDur() time.Duration {
	c.mu.Lock()
	ms := c.last.IntervalMS
	c.mu.Unlock()
	if ms <= 0 {
		return time.Second
	}
	return time.Duration(ms) * time.Millisecond
}

// connOnce 建立一次连接并消费到断开; 返回分类错误。
func (c *Client) connOnce(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", c.Host.Addr+"/api/v1/stream", nil)
	if err != nil {
		return err
	}
	if c.Host.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Host.Token)
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			select {
			case <-c.closed:
			default:
			}
		}
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrAuth
	case http.StatusOK:
	default:
		return fmt.Errorf("agent 返回 %d", resp.StatusCode)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024) // 全量帧可达数百 KB
	first := true
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var f agent.Frame
		if err := json.Unmarshal([]byte(line), &f); err != nil {
			continue // 坏行容忍
		}
		if f.Proto != agent.Proto {
			return ErrProto
		}
		c.applyFrame(f, first)
		first = false
		c.mu.Lock()
		wasOffline := c.status != StLive
		c.status = StLive
		c.last = f
		c.lastAt = time.Now()
		c.offlineS = time.Time{}
		c.mu.Unlock()
		if wasOffline { // 重连成功=新上下文(粘滞轴清零)
			select {
			case c.resets <- struct{}{}:
			default:
			}
		}
		c.broadcast(f)
	}
	err = sc.Err()
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// applyFrame 维护序列环: 全量帧重置, 增量帧追加并裁剪到 historySize。
func (c *Client) applyFrame(f agent.Frame, full bool) {
	if f.HistorySize > 0 {
		c.historySize = f.HistorySize
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if full || f.Full {
		if f.CPU != nil {
			c.histCpu = append([]float64(nil), f.CPU.Hist...)
		}
		if f.Mem != nil {
			c.histMem = append([]float64(nil), f.Mem.Hist...)
		}
		if f.Disk != nil {
			c.diskBusy = map[string][]float64{}
			c.diskRate = map[string][]agent.RatePtW{}
			for _, d := range f.Disk.Disks {
				c.diskBusy[d.Name] = append([]float64(nil), d.BusyHist...)
				c.diskRate[d.Name] = append([]agent.RatePtW(nil), d.RatePts...)
			}
		}
		if f.Net != nil {
			c.netRX = map[string][]agent.RatePtW{}
			c.netTX = map[string][]agent.RatePtW{}
			for _, i := range f.Net.Ifaces {
				c.netRX[i.Name] = append([]agent.RatePtW(nil), i.RxPts...)
				c.netTX[i.Name] = append([]agent.RatePtW(nil), i.TxPts...)
			}
		}
		if f.GPU != nil {
			c.gpuU = cloneGPUHist(f.GPU.HistU)
			c.gpuM = cloneGPUHist(f.GPU.HistM)
			c.gpuP = cloneGPUHist(f.GPU.HistP)
		}
		return
	}
	trim := func(s []float64, add []float64) []float64 {
		s = append(s, add...)
		if len(s) > c.historySize {
			s = s[len(s)-c.historySize:]
		}
		return s
	}
	trimRate := func(m map[string][]agent.RatePtW, name string, add []agent.RatePtW) {
		s := append(m[name], add...)
		if len(s) > c.historySize {
			s = s[len(s)-c.historySize:]
		}
		m[name] = s
	}
	if f.CPU != nil {
		c.histCpu = trim(c.histCpu, f.CPU.Hist)
	}
	if f.Mem != nil {
		c.histMem = trim(c.histMem, f.Mem.Hist)
	}
	if f.Disk != nil {
		for _, d := range f.Disk.Disks {
			if len(d.BusyHist) > 0 {
				c.diskBusy[d.Name] = trim(c.diskBusy[d.Name], d.BusyHist)
			}
			if len(d.RatePts) > 0 {
				trimRate(c.diskRate, d.Name, d.RatePts)
			}
		}
	}
	if f.Net != nil {
		for _, i := range f.Net.Ifaces {
			if len(i.RxPts) > 0 {
				trimRate(c.netRX, i.Name, i.RxPts)
			}
			if len(i.TxPts) > 0 {
				trimRate(c.netTX, i.Name, i.TxPts)
			}
		}
	}
	if f.GPU != nil {
		for k, h := range f.GPU.HistU {
			c.gpuU[k] = trim(c.gpuU[k], h)
		}
		for k, h := range f.GPU.HistM {
			c.gpuM[k] = trim(c.gpuM[k], h)
		}
		for k, h := range f.GPU.HistP {
			c.gpuP[k] = trim(c.gpuP[k], h)
		}
	}
}

func cloneGPUHist(m map[string][]float64) map[string][]float64 {
	out := make(map[string][]float64, len(m))
	for k, v := range m {
		out[k] = append([]float64(nil), v...)
	}
	return out
}
