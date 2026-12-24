//  F2 · remote-web-prd §3.12 远程命令 Tab 终端(GWT-R16, 2026-12-24)。
// 约束对照: 与 SPA 同端口同 origin; 鉴权复用同一 token —— 经 Sec-WebSocket-Protocol 子协议携带
// (不进 URL/访问日志/错误消息; 无 token agent 免鉴权); 多查看端同连一个 Tab(per-Pane hub 广播,
// tmux attach 语义: 输入从各端写回 PTY); 渲染口径=Go 侧屏幕仿真(红线4, 与 TUI 同口径):
// 帧为 JSON {rev,exited,cursor,lines[[cell]]}, 浏览器只画 span, 无外网请求/无 xterm.js 依赖。
package agent

import (
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/gorilla/websocket"

	"decktop/internal/command"
)

// termPoll 是 hub 轮询 Pane.Revision 的间隔(变化才推帧; 50ms ≈ 20Hz 上限)。
const termPoll = 50 * time.Millisecond

// SetTerms 注入本 agent 托管的命令 Pane(命令行/配置 commands); 空=nil,
// /api/v1/term 返回 404, /api/v1/commands 返回空列表。
func (s *Server) SetTerms(panes []*command.Pane) {
	s.termsMu.Lock()
	s.terms = panes
	s.hubs = nil
	s.termsMu.Unlock()
}

// termPane 返回第 i 个托管 Pane(越界 nil)。
func (s *Server) termPane(i int) *command.Pane {
	s.termsMu.Lock()
	defer s.termsMu.Unlock()
	if i < 0 || i >= len(s.terms) {
		return nil
	}
	return s.terms[i]
}

// handleCommands 列出托管命令卡片墙数据(§3.12: 名称+进程状态); 同 /api 鉴权/no-store。
func (s *Server) handleCommands(w http.ResponseWriter, r *http.Request) {
	s.termsMu.Lock()
	n := len(s.terms)
	panes := append([]*command.Pane(nil), s.terms...)
	s.termsMu.Unlock()
	type cmdInfo struct {
		Name   string `json:"name"`
		Exited bool   `json:"exited"`
	}
	out := make([]cmdInfo, 0, n)
	for _, p := range panes {
		out = append(out, cmdInfo{Name: p.Name, Exited: p.Exited()})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"commands": out})
}

// handleTerm 是终端 WS 入口: token 经子协议校验(先于 id 校验, 防探测)后按 ?id=N 选 Pane 升级。
func (s *Server) handleTerm(w http.ResponseWriter, r *http.Request) {
	// 鉴权: token 只允许经 Sec-WebSocket-Protocol 携带(浏览器 WS 设不了 header,
	// 子协议不进 URL/访问日志; 错误响应不回显 token)。无 token 配置 → 免鉴权。
	if s.opt.Token != "" {
		ok := false
		for _, p := range r.Header.Values("Sec-WebSocket-Protocol") {
			if subtle.ConstantTimeCompare([]byte(p), []byte(s.opt.Token)) == 1 {
				ok = true
				break
			}
		}
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	id, err := strconv.Atoi(r.URL.Query().Get("id"))
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	pane := s.termPane(id)
	if pane == nil {
		http.Error(w, "unknown command id", http.StatusNotFound)
		return
	}
	subs := []string(nil)
	if s.opt.Token != "" {
		subs = []string{s.opt.Token}
	}
	up := websocket.Upgrader{Subprotocols: subs}
	conn, err := up.Upgrade(w, r, nil)
	if err != nil {
		return // gorilla 已写错误响应
	}
	s.attachTerm(id, conn)
}

// attachTerm 把一个已升级连接挂到第 id 个 Pane 的 hub(首连启动广播循环)。
func (s *Server) attachTerm(id int, conn *websocket.Conn) {
	s.termsMu.Lock()
	if id < 0 || id >= len(s.terms) {
		s.termsMu.Unlock()
		conn.Close()
		return
	}
	hub := s.hubs[id]
	if hub == nil {
		hub = newTermHub(s, id, s.terms[id])
		if s.hubs == nil {
			s.hubs = map[int]*termHub{}
		}
		s.hubs[id] = hub
	}
	s.termsMu.Unlock()
	hub.add(conn)
}

// closeTerms 收尾: 关闭全部终端连接(Shutdown 调用, 退出时延 ≤0.5s 不依赖客户端)。
func (s *Server) closeTerms() {
	s.termsMu.Lock()
	hubs := s.hubs
	s.termsMu.Unlock()
	for _, h := range hubs {
		h.shutdown()
	}
}

// ---------- hub: 每 Pane 一个, 广播帧 + 扇入输入 ----------

type termHub struct {
	s    *Server
	id   int
	pane *command.Pane

	mu      sync.Mutex
	conns   map[*websocket.Conn]struct{}
	lastRev int
	done    chan struct{}
	once    sync.Once
}

func newTermHub(s *Server, id int, p *command.Pane) *termHub {
	return &termHub{s: s, id: id, pane: p, conns: map[*websocket.Conn]struct{}{}, done: make(chan struct{})}
}

// add 注册连接: 首个连接启动广播循环; 每连接一个读泵(输入/控制帧)。
func (h *termHub) add(conn *websocket.Conn) {
	h.mu.Lock()
	first := len(h.conns) == 0
	h.conns[conn] = struct{}{}
	h.mu.Unlock()
	if first {
		go h.broadcast()
	}
	// 首帧: 无输出变化也推一次当前画面(TUI 每帧现画, WS 只推变化 → 不推首帧会白屏)。
	if err := conn.WriteMessage(websocket.TextMessage, h.buildFrame(h.pane.Revision(), h.pane.Exited())); err != nil {
		h.remove(conn)
		return
	}
	go h.readPump(conn)
}

func (h *termHub) remove(conn *websocket.Conn) {
	h.mu.Lock()
	delete(h.conns, conn)
	h.mu.Unlock()
	conn.Close()
}

// broadcast 轮询 Revision, 变化即向全部连接推帧; Pane 退出后推一帧 exited 并断开。
func (h *termHub) broadcast() {
	tick := time.NewTicker(termPoll)
	defer tick.Stop()
	for {
		select {
		case <-h.done:
			return
		case <-h.s.closing:
			h.shutdown()
			return
		case <-tick.C:
			rev := h.pane.Revision()
			exited := h.pane.Exited()
			h.mu.Lock()
			changed := rev != h.lastRev || exited
			h.lastRev = rev
			conns := make([]*websocket.Conn, 0, len(h.conns))
			for c := range h.conns {
				conns = append(conns, c)
			}
			h.mu.Unlock()
			if !changed || len(conns) == 0 {
				if exited {
					h.shutdown() // 进程已退出: 断全部连接, 客户端显示"已退出"
					return
				}
				continue
			}
			frame := h.buildFrame(rev, exited)
			for _, c := range conns {
				if err := c.WriteMessage(websocket.TextMessage, frame); err != nil {
					h.remove(c)
				}
			}
			if exited {
				// 退出帧已推: 给客户端一点时间收完再断
				go func() { time.Sleep(300 * time.Millisecond); h.shutdown() }()
				return
			}
		}
	}
}

// readPump 读一个连接的输入(二进制=写回 PTY)与控制帧(JSON resize/scroll)。
func (h *termHub) readPump(conn *websocket.Conn) {
	conn.SetReadLimit(1 << 16)
	for {
		mt, data, err := conn.ReadMessage()
		if err != nil {
			h.remove(conn)
			return
		}
		switch mt {
		case websocket.BinaryMessage:
			if len(data) > 0 {
				h.pane.SendInput(data)
			}
		case websocket.TextMessage:
			var ctl struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
				Dy   int    `json:"dy"`
			}
			if json.Unmarshal(data, &ctl) == nil {
				switch ctl.Type {
				case "resize":
					if ctl.Cols > 0 && ctl.Rows > 0 {
						h.pane.Resize(ctl.Cols, ctl.Rows)
					}
				case "scroll":
					_, ph := h.pane.Size()
					h.pane.ScrollBy(ctl.Dy, ph)
				}
			}
		}
	}
}

// buildFrame 序列化当前可见网格为 JSON 帧(Go 侧仿真口径, 与 TUI 同源)。
func (h *termHub) buildFrame(rev int, exited bool) []byte {
	w, ht := h.pane.Size()
	rows := h.pane.ScreenRows(ht) // 满高网格(不裁空行): WS 帧要稳定版式/光标行位
	cx, cy, cvis := h.pane.Cursor()
	lines := make([][]any, 0, len(rows))
	for _, row := range rows {
		lr := make([]any, 0, len(row))
		for _, c := range row {
			r := c.R
			if r == 0 {
				r = ' '
			}
			lr = append(lr, []any{string(r), c.W, serColor(c.Fg), serColor(c.Bg), c.Attr})
		}
		lines = append(lines, lr)
	}
	frame := map[string]any{
		"type": "frame", "rev": rev, "exited": exited,
		"cols": w, "rows": len(lines), "scrolled": h.pane.Scrolled(),
		"cursor": map[string]any{"x": cx, "y": cy, "vis": cvis},
		"lines":  lines,
	}
	b, _ := json.Marshal(frame)
	return b
}

// serColor 把 x/ansi 颜色模型序列化为 ["b"|"i"|"r", 值]; nil=默认色。
func serColor(c ansi.Color) any {
	switch v := c.(type) {
	case ansi.BasicColor:
		return []any{"b", int(v)}
	case ansi.IndexedColor:
		return []any{"i", int(v)}
	case ansi.TrueColor:
		return []any{"r", fmt.Sprintf("#%06x", uint32(v))}
	default:
		return nil
	}
}

func (h *termHub) shutdown() {
	h.once.Do(func() {
		close(h.done)
		h.mu.Lock()
		conns := make([]*websocket.Conn, 0, len(h.conns))
		for c := range h.conns {
			conns = append(conns, c)
		}
		h.conns = map[*websocket.Conn]struct{}{}
		h.mu.Unlock()
		for _, c := range conns {
			c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(200*time.Millisecond))
			c.Close()
		}
	})
}
