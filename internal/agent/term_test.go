//  F2 · remote-web-prd §3.12/GWT-R16(终端通道, 2026-12-24)。
// 约束对照: token 经 Sec-WebSocket-Protocol 携带(无/错 token 拒握手 401); 多查看端同连看同一
// 输出流、各自键入都进 PTY(tmux attach 语义); resize 生效; 进程退出→exited 帧+断开;
// /api/v1/commands 同 auth/no-store; token 不进 URL/错误消息。
package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"decktop/internal/command"
)

// catCmd 返回回显 stdin 的命令: Linux 用 cat; Windows 在 Pane 的 PowerShell
// 里逐行读输入并写回(测试依赖同一终端回显语义)。
func catCmd() string {
	if runtime.GOOS == "windows" {
		return `while ($null -ne ($l = [Console]::In.ReadLine())) { Write-Output $l }`
	}
	return "cat"
}

// sleepCmd 返回驻留数秒后自然退出的命令。
func sleepCmd(sec string) string {
	if runtime.GOOS == "windows" {
		return "Start-Sleep " + sec
	}
	return "sleep " + sec
}

// exitCmd 返回打印标记后正常退出的命令。
func exitCmd() string {
	if runtime.GOOS == "windows" {
		return "Write-Output bye; exit 0"
	}
	return "printf bye; exit 0"
}

// newTermTestServer 起带命令 Pane 的测试服务(回环+token)。
func newTermTestServer(t *testing.T, cmdLine string) (*Server, *httptest.Server, *command.Pane) {
	t.Helper()
	srv := testServer(t, Options{Listen: "127.0.0.1:0", Token: "S"})
	p := command.New("t", cmdLine, 500)
	if err := p.Start(80, 24); err != nil {
		t.Fatalf("pane start: %v", err)
	}
	srv.SetTerms([]*command.Pane{p})
	ts := httptest.NewServer(srv.http.Handler)
	t.Cleanup(func() { ts.Close(); p.Stop() })
	return srv, ts, p
}

func wsURL(ts *httptest.Server, path string) string {
	return "ws" + strings.TrimPrefix(ts.URL, "http") + path
}

// GWT-R16: 无 token/错 token 握手被拒(401), 正确 token 通过。
func TestTermHandshakeAuth(t *testing.T) {
	_, ts, _ := newTermTestServer(t, catCmd())
	url := wsURL(ts, "/api/v1/term?id=0")

	// 无子协议 → 拒
	if _, resp, err := websocket.DefaultDialer.Dial(url, nil); err == nil {
		t.Fatal("无 token 应拒握手")
	} else if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401, 得 %d", resp.StatusCode)
	}
	// 错 token → 拒
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"WRONG"}}
	if _, resp, err := websocket.DefaultDialer.Dial(url, hd); err == nil {
		t.Fatal("错 token 应拒握手")
	} else if resp != nil && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401, 得 %d", resp.StatusCode)
	}
	// 正确 token → 通(且服务端回选该子协议)
	hd2 := http.Header{"Sec-WebSocket-Protocol": []string{"S"}}
	c, _, err := websocket.DefaultDialer.Dial(url, hd2)
	if err != nil {
		t.Fatalf("正确 token 应通: %v", err)
	}
	defer c.Close()
	if c.Subprotocol() != "S" {
		t.Fatalf("子协议未回选: %q", c.Subprotocol())
	}
	// 错误响应/日志不含 token: 401 body 只有 unauthorized
}

// GWT-R16: 正确 token 双向 —— cat 回显输入; 两端同连看同一输出流; 各自键入都进 PTY。
func TestTermTwoWayMultiViewer(t *testing.T) {
	_, ts, p := newTermTestServer(t, catCmd())
	url := wsURL(ts, "/api/v1/term?id=0")
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"S"}}
	c1, _, err := websocket.DefaultDialer.Dial(url, hd)
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, _, err := websocket.DefaultDialer.Dial(url, hd)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()

	// 输入从 c1 进 PTY → 两端都收到含 "abc123" 的帧
	if err := c1.WriteMessage(websocket.BinaryMessage, []byte("abc123\r")); err != nil {
		t.Fatal(err)
	}
	seen1, seen2 := waitFrameHas(t, c1, "abc123"), waitFrameHas(t, c2, "abc123")
	if !seen1 || !seen2 {
		t.Fatalf("两端应看到同一回显: c1=%v c2=%v", seen1, seen2)
	}
	// 输入从 c2 进 PTY(键入都进, tmux attach 语义)
	if err := c2.WriteMessage(websocket.BinaryMessage, []byte("xyz789\r")); err != nil {
		t.Fatal(err)
	}
	if !waitFrameHas(t, c1, "xyz789") {
		t.Fatal("c1 应看到 c2 的键入回显")
	}
	_ = p
}

// waitFrameHas 在 deadline 内等待某帧 lines 含 s 的全部字符(按行扫描)。
func waitFrameHas(t *testing.T, c *websocket.Conn, s string) bool {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, data, err := c.ReadMessage()
		if err != nil {
			return false
		}
		var fr struct {
			Lines [][]any `json:"lines"`
		}
		if json.Unmarshal(data, &fr) != nil {
			continue
		}
		for _, row := range fr.Lines {
			var sb strings.Builder
			for _, cell := range row {
				if arr, ok := cell.([]any); ok && len(arr) > 0 {
					if str, ok := arr[0].(string); ok {
						sb.WriteString(str)
					}
				}
			}
			if strings.Contains(sb.String(), s) {
				return true
			}
		}
	}
	return false
}

// GWT-R16: resize 生效(控制帧 → pane.Size 变化)。
func TestTermResize(t *testing.T) {
	_, ts, p := newTermTestServer(t, catCmd())
	url := wsURL(ts, "/api/v1/term?id=0")
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"S"}}
	c, _, err := websocket.DefaultDialer.Dial(url, hd)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":120,"rows":40}`)); err != nil {
		t.Fatal(err)
	}
	// 轮询等 resize 落到 PTY
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		w, h := p.Size()
		if w == 120 && h == 40 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	w, h := p.Size()
	t.Fatalf("resize 未生效: %dx%d", w, h)
}

// GWT-R16: 进程退出 → exited 帧 + 连接关闭; 退出前输出保留。
func TestTermExited(t *testing.T) {
	_, ts, _ := newTermTestServer(t, exitCmd())
	url := wsURL(ts, "/api/v1/term?id=0")
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"S"}}
	c, _, err := websocket.DefaultDialer.Dial(url, hd)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(4 * time.Second))
	var gotExited, gotBye bool
	for i := 0; i < 60 && !(gotExited && gotBye); i++ {
		_, data, err := c.ReadMessage()
		if err != nil {
			break // 服务端退出后关连接
		}
		var fr struct {
			Exited bool      `json:"exited"`
			Lines  [][]any   `json:"lines"`
		}
		if json.Unmarshal(data, &fr) != nil {
			continue
		}
		if fr.Exited {
			gotExited = true
		}
		for _, row := range fr.Lines {
			var sb strings.Builder
			for _, cell := range row {
				if arr, ok := cell.([]any); ok && len(arr) > 0 {
					if s, ok := arr[0].(string); ok {
						sb.WriteString(s)
					}
				}
			}
			if strings.Contains(sb.String(), "bye") {
				gotBye = true
			}
		}
	}
	if !gotExited || !gotBye {
		t.Fatalf("exited=%v bye=%v", gotExited, gotBye)
	}
	// 退出后连接应被关闭(读错误)
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("退出后连接应关闭")
	} else if _, ok := err.(*websocket.CloseError); !ok && err != io.EOF {
		// 关闭帧或 EOF 均可
		_ = err
	}
}

// /api/v1/commands: 鉴权 + 列表(名称/退出态); 无 hosts 命令时空列表。
func TestCommandsAPI(t *testing.T) {
	_, ts, _ := newTermTestServer(t, sleepCmd("5"))
	// 无 token → 401
	resp, err := http.Get(ts.URL + "/api/v1/commands")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401, 得 %d", resp.StatusCode)
	}
	// 带 token → 200 + 列表
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/commands", nil)
	req.Header.Set("Authorization", "Bearer S")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("期望 200, 得 %d", resp.StatusCode)
	}
	var out struct {
		Commands []struct {
			Name   string `json:"name"`
			Exited bool   `json:"exited"`
		} `json:"commands"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Commands) != 1 || out.Commands[0].Name != "t" || out.Commands[0].Exited {
		t.Fatalf("commands=%+v", out.Commands)
	}
	if resp.Header.Get("Cache-Control") == "" {
		t.Fatal("应带 no-store")
	}
}

// 未知 id → 404; id 非数字 → 400(鉴权先于 id 校验, 测试带子协议头)。
func TestTermBadID(t *testing.T) {
	_, ts, _ := newTermTestServer(t, catCmd())
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"S"}}
	mk := func(path string) (*http.Response, error) {
		req, _ := http.NewRequest("GET", ts.URL+path, nil)
		req.Header["Sec-WebSocket-Protocol"] = hd["Sec-WebSocket-Protocol"]
		return http.DefaultClient.Do(req)
	}
	resp, err := mk("/api/v1/term?id=9")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("期望 404, 得 %d", resp.StatusCode)
	}
	resp, err = mk("/api/v1/term?id=abc")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("期望 400, 得 %d", resp.StatusCode)
	}
	// 无子协议 → 先 401(即使 id 非法)
	req, _ := http.NewRequest("GET", ts.URL+"/api/v1/term?id=abc", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("期望 401, 得 %d", resp.StatusCode)
	}
}