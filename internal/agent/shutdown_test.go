// P1 remote-web-prd §3.9 退出时延: 有活跃 SSE 流时 Shutdown ≤0.5s(不等客户端断开)。
// 约束对照: GWT "Ctrl+C/SIGINT/SIGTERM ≤0.5s 退完, 即使仍有活跃流/浏览器连接"。
package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestShutdownFastWithActiveStream(t *testing.T) {
	fe := &fakeFeed{
		full: Frame{Proto: Proto, Full: true, Seq: 1, HistorySize: 5, IntervalMS: 1000, WindowSec: 5,
			Host: HostInfo{Name: "h", OS: "linux"}},
		ch: make(chan Frame, 4),
	}
	srv, err := New(Options{Listen: "127.0.0.1:0"}, fe, testStatic())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	lis, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(lis) }()

	// 建一条真 SSE/NDJSON 长连接并读到首帧(确认 handler 已进入订阅循环)。
	addr := lis.Addr().String()
	req, _ := http.NewRequest("GET", "http://"+addr+"/api/v1/stream", nil)
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		t.Fatalf("stream dial: %v", err)
	}
	defer resp.Body.Close()
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.Contains(line, `"full":true`) {
		t.Fatalf("首帧读取失败: %q err=%v", line, err)
	}
	var f Frame
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &f); err != nil || !f.Full {
		t.Fatalf("首帧非全量: %v %+v", err, f)
	}

	// 有活跃流时 Shutdown: 必须快速返回(≤500ms), 不依赖客户端断开。
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	el := time.Since(start)
	if el > 500*time.Millisecond {
		t.Fatalf("有活跃 SSE 流时 Shutdown 耗时 %v 超 500ms", el)
	}
	t.Logf("Shutdown with active stream: %v", el)

	// 新连接应被拒(lis 已关)。
	if c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("Shutdown 后仍可建连")
	}
}
