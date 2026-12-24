// P1 remote-web-prd GWT-R5/R7(远程渲染/离线与恢复) + 红线1/红线4。
// 假 agent(httptest) 驱动: 全量/增量帧、EOF 离线、半开(停发不关)离线、重连 reset、
// 401 鉴权、协议不符、NormalizeAddr、帧→原生 Snapshot 转换(NaN 语义)。
package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"decktop/internal/agent"
	cpuSnapAlias "decktop/internal/cpu"
	diskSnapAlias "decktop/internal/disk"
)

type (
	cpuSnap  = cpuSnapAlias.Snapshot
	diskSnap = diskSnapAlias.Snapshot
)

func frameJSON(f agent.Frame) []byte {
	b, _ := json.Marshal(f)
	return append(b, '\n')
}

func testHost(srv *httptest.Server) Host {
	return Host{Name: "t", Addr: srv.URL, Token: ""}
}

func waitStatus(t *testing.T, c *Client, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, _, _, _ := c.Status()
		if st == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	st, _, _, _ := c.Status()
	t.Fatalf("等待状态 %s 超时, 当前 %s", want, st)
}

// 全量帧夹具: 1 盘 2 点历史, 1 网卡, cpu 基础值。
func fullFrame() agent.Frame {
	now := time.Now()
	return agent.Frame{
		Proto: agent.Proto, Full: true, HistorySize: 120, IntervalMS: 1000, WindowSec: 120,
		Host: agent.HostInfo{Name: "h", OS: "linux", Arch: "amd64", UptimeS: 9},
		CPU: &agent.CPUPart{Ready: true, Usage: 12.5, NCPU: 4, Per: []float64{1, 2, 3, 4},
			Hist: []float64{10, 20}, Temp: agent.F(math.NaN()),
			Procs: []agent.ProcW{{PID: 1, Name: "x", CPU: agent.F(math.NaN()), RSSKB: 100}}},
		Mem: &agent.MemPart{Ready: true, TotalKB: 1000, AvailKB: 400, UsedPct: 60, Hist: []float64{60}},
		Disk: &agent.DiskPart{Ready: true, Disks: []agent.DiskW{{
			Name: "sda", BusyPct: 5, RespMs: agent.F(math.NaN()), RBps: 0, WBps: 1024,
			BusyHist: []float64{5, 5},
			RatePts: []agent.RatePtW{{At: now.Add(-time.Second).UnixMilli(), R: 0, W: 512},
				{At: now.UnixMilli(), R: 0, W: 1024}},
			Deriv: agent.DiskWDeriv{R5: agent.F(math.NaN()), RPk: agent.F(math.NaN())},
		}}},
		Net: &agent.NetPart{Ready: true, TCP: 7, UDP: 2, Ifaces: []agent.IfaceW{{
			Name: "eth0", RBps: 10, TBps: 20,
			RxPts: []agent.RatePtW{{At: now.UnixMilli(), R: 10}},
			TxPts: []agent.RatePtW{{At: now.UnixMilli(), R: 20}},
		}}},
	}
}

func TestNormalizeAddr(t *testing.T) {
	cases := map[string]string{
		"host":              "http://host:7575",
		"1.2.3.4":           "http://1.2.3.4:7575",
		"host:8080":         "http://host:8080",
		"http://h:1/p":      "http://h:1",
		"[::1]:7575":        "http://[::1]:7575",
		"example.com:9000/": "http://example.com:9000",
	}
	for in, want := range cases {
		if got := NormalizeAddr(in); got != want {
			t.Errorf("NormalizeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// GWT-R7: EOF 离线 → 自动重连 → reset 事件; 增量帧追加序列环。
func TestClientReconnectAndReset(t *testing.T) {
	conns := make(chan chan struct{}, 4) // 每连接一个关闭信号
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		done := make(chan struct{})
		conns <- done
		w.Header().Set("Content-Type", "application/x-ndjson")
		flusher := w.(http.Flusher)
		fmt.Fprint(w, string(frameJSON(fullFrame())))
		flusher.Flush()
		<-done // 测试关闭 → handler 返回 → 服务端关连接 → 客户端 EOF
	}))
	defer srv.Close()

	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StLive, 2*time.Second)

	// 第一次连接: 关掉 → 应进 offline 并重连。
	d1 := <-conns
	close(d1)
	waitStatus(t, c, StOffline, 2*time.Second)

	select {
	case <-c.Resets():
	case <-time.After(3 * time.Second):
		t.Fatal("重连成功应发 reset 事件(粘滞轴清零)")
	}
	waitStatus(t, c, StLive, 3*time.Second)
	// 收掉第二条连接, 测试结束。
	d2 := <-conns
	close(d2)
}

// GWT-R7 半开连接: socket 不断但停发帧 → 帧龄 > 2×周期 判离线。
func TestClientHalfOpenOffline(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprint(w, string(frameJSON(fullFrame())))
		w.(http.Flusher).Flush()
		<-release // 保持连接但不再发帧(半开)
	}))
	defer srv.Close()
	defer close(release)

	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StLive, 2*time.Second)
	// 帧龄阈值 = 2×1s = 2s; 看门狗 250ms 一拍, 给 3.5s 余量。
	waitStatus(t, c, StOffline, 3500*time.Millisecond)
	st, offS, _, has := c.Status()
	if st != StOffline || !has || offS <= 0 {
		t.Fatalf("离线应保留数据并累计过期秒: st=%s offS=%v has=%v", st, offS, has)
	}
}

func TestClientAuthFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StAuth, 2*time.Second)
}

func TestClientProtoMismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := fullFrame()
		f.Proto = 99
		fmt.Fprint(w, string(frameJSON(f)))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StProto, 2*time.Second)
}

// GWT-R5: 帧→原生 Snapshot 转换; NaN 语义(–≠0)。
func TestSnapshotsConvert(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, string(frameJSON(fullFrame())))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StLive, 2*time.Second)
	deadline := time.Now().Add(time.Second)
	var cp cpuSnap
	var dd diskSnap
	for time.Now().Before(deadline) {
		var ok bool
		cp, _, dd, _, _, ok = c.Snapshots()
		if ok && len(dd.Disks) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(dd.Disks) == 0 {
		t.Fatal("盘列表为空")
	}
	d := dd.Disks[0]
	if !math.IsNaN(d.RespMs) {
		t.Errorf("RespMs null 应转 NaN(–), got %v", d.RespMs)
	}
	if len(dd.Rates["sda"]) != 2 || len(dd.Hist["sda"]) != 2 {
		t.Errorf("序列环长度错误: rates=%d hist=%d", len(dd.Rates["sda"]), len(dd.Hist["sda"]))
	}
	if len(cp.Procs) != 1 || !math.IsNaN(cp.Procs[0].CPUPct) {
		t.Errorf("进程 CPU NaN 语义错误: %+v", cp.Procs)
	}
	if cp.Usage != 12.5 || cp.UptimeS != 9 {
		t.Errorf("标量错误: %+v", cp)
	}
}

// Card 摘要: agent 随帧值直取(CPU/内存/最热盘/网络合计/GPU), 无数据时 Has=false。
func TestClientCard(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f := fullFrame()
		f.Disk.Disks[0].BusyPct = 42
		f.Net.Ifaces = append(f.Net.Ifaces, agent.IfaceW{Name: "lo", Down: true})
		fmt.Fprint(w, string(frameJSON(f)))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	c := NewClient(testHost(srv))
	if c.Card().Has {
		t.Fatal("未连接时 Card.Has 应 false")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StLive, 2*time.Second)
	deadline := time.Now().Add(time.Second)
	for {
		cd := c.Card()
		if cd.Has && cd.CPU > 0 {
			if cd.CPU != 12.5 || cd.Mem != 60 || cd.Disk != 42 {
				t.Fatalf("Card 标量不符: %+v", cd)
			}
			if !cd.HasNet || cd.NetD != 10 || cd.NetU != 20 {
				t.Fatalf("Card 网络合计不符(应只算 up 网卡): %+v", cd)
			}
			if cd.OS != "linux" || cd.WinSec != 120 {
				t.Fatalf("Card OS/WinSec 不符: %+v", cd)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等 Card 超时: %+v", cd)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// 口径根治验收(GWT 双端同口径): agent 终值字段经 convert 原样进原生快照,
// TUI/Web 纯渲染——断言 mem 终值与 io/net Deriv 透传不丢。
func TestClientTerminalFieldsPassthrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		flusher := w.(http.Flusher)
		f := fullFrame()
		f.Mem.UsedKB = 54 * 1024 * 1024
		f.Mem.CacheSumKB = 46 * 1024 * 1024
		f.Mem.SwapUsedKB = 8 * 1024 * 1024
		f.Mem.CommitPct = agent.F(84.2)
		f.Disk.Disks[0].Deriv = agent.DiskWDeriv{
			R: agent.F(0), R5: agent.F(512), RPk: agent.F(1024),
			W: agent.F(0), W5: agent.F(256), WPk: agent.F(512),
		}
		if len(f.Net.Ifaces) > 0 {
			f.Net.Ifaces[0].Deriv = agent.IfaceWDeriv{
				R: agent.F(0), R5: agent.F(64), RPk: agent.F(128),
				W: agent.F(0), W5: agent.F(32), WPk: agent.F(64),
			}
		}
		fmt.Fprint(w, string(frameJSON(f)))
		flusher.Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := NewClient(testHost(srv))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	waitStatus(t, c, StLive, 2*time.Second)

	cp, mm, dd, nn, _, ok := c.Snapshots()
	_ = cp
	if !ok {
		t.Fatal("无快照")
	}
	if mm.UsedKB != 54*1024*1024 || mm.CacheSumKB != 46*1024*1024 || mm.SwapUsedKB != 8*1024*1024 {
		t.Errorf("mem 终值透传丢: %+v", mm)
	}
	if len(dd.Disks) == 0 || dd.Disks[0].Avg5R != 512 || dd.Disks[0].PeakR != 1024 || dd.Disks[0].Avg5W != 256 {
		t.Errorf("io Deriv 透传丢: %+v", dd.Disks)
	}
	if len(nn.Ifaces) == 0 || nn.Ifaces[0].Avg5Down != 64 || nn.Ifaces[0].PeakDown != 128 {
		t.Errorf("net Deriv 透传丢: %+v", nn.Ifaces)
	}
}
