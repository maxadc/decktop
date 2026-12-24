//  定位实证(远程作用域头部四域串本地数据)派修回归测试。
// 约束对照: feedRemote 必须把远程帧喂给 header 四域(SetCPU/SetMEM/SetDisk/SetNET),
// 否则远程作用域下头部显本机值、页面显远程值(用户 Win 实测自相矛盾)。
package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"

	"decktop/internal/agent"
	"decktop/internal/config"
	"decktop/internal/remote"
)

// 远程作用域头部跟随远程帧: 四域数值全部取自 agent 帧(与本机默认值可区分)。
func TestRemoteScopeHeaderFollowsRemoteFrame(t *testing.T) {
	// 假 agent: 一帧全量, 四域值刻意区别于任何本机默认。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		f := agent.Frame{
			Proto: agent.Proto, Full: true, HistorySize: 120, IntervalMS: 1000, WindowSec: 120,
			Host: agent.HostInfo{Name: "rmt", OS: "linux", Arch: "amd64", UptimeS: 9},
			CPU:  &agent.CPUPart{Ready: true, Usage: 77.7, NCPU: 4},
			Mem:  &agent.MemPart{Ready: true, TotalKB: 64 * 1024 * 1024, AvailKB: 10 * 1024 * 1024, UsedPct: 84},
			Disk: &agent.DiskPart{Ready: true, Disks: []agent.DiskW{{Name: "RD", BusyPct: 33.3}}},
			Net: &agent.NetPart{Ready: true, Ifaces: []agent.IfaceW{{Name: "RMT", RBps: 5 * 1024 * 1024, TBps: 66 * 1024,
				RxPts: []agent.RatePtW{{At: now.UnixMilli(), R: 5 * 1024 * 1024}},
				TxPts: []agent.RatePtW{{At: now.UnixMilli(), R: 66 * 1024}}}}},
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		b, _ := json.Marshal(f)
		fmt.Fprintln(w, string(b))
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := remote.NewClient(remote.Host{Name: "t", Addr: srv.URL})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	a := newAppFor(config.Default(), nil, false)
	a.headerH = 2 // 远程帧到达后头部=系统行+作用域行(无 GPU 帧); 与真机首帧一致, 免走 rebuildRoot
	d := &remoteScope{
		c: c, stop: make(chan struct{}),
		gpu: NewGpuPage(config.Default()), io: NewIOPage(config.Default()),
		net: NewNetPage(config.Default()), cpu: NewCPUPage(), mem: NewMemPage(),
	}
	a.feedRemote(d)
	defer close(d.stop)

	// 轮询等远程帧到达并渲染(客户端连接+首帧异步)。
	sim := tcell.NewSimulationScreen("")
	if err := sim.Init(); err != nil {
		t.Fatalf("仿真屏初始化失败: %v", err)
	}
	sim.SetSize(120, 8)
	var dump string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		a.header.SetRect(0, 0, 120, 4)
		a.header.Draw(sim)
		sim.Show()
		dump = screenDump(sim)
		if strings.Contains(dump, "64.0GB") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, want := range []string{"77.7%", "54.0GB/64.0GB", "33.3%", "5.0 MB/s", "66.0 KB/s"} {
		if !strings.Contains(dump, want) {
			t.Errorf("远程作用域头部缺 %q(四域应取远程帧):\n%s", want, dump)
		}
	}
}
