//  v1.2 · remote-web-prd §3.5/§3.12(GWT-R6, 2026-12-24)。
// 约束对照: 远程作用域的命令 Tab 跟随主机 —— 经 agent /api/v1/commands 列表 +
// §3.12 终端通道(WS, token 子协议携带)在 TUI 内呈现: 输出实时(Go 侧网格帧, 红线4 同口径)、
// 键入写回、resize 随窗口、运行中/已退出同显; 语义同 Web 终端。
package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gorilla/websocket"
	"github.com/rivo/tview"
	"github.com/rivo/uniseg"

	"decktop/internal/i18n"
	"decktop/internal/remote"
)

// remoteCmdInfo 是远程主机托管的一个命令 Tab(/api/v1/commands 条目)。
type remoteCmdInfo struct {
	Name   string
	Exited bool
}

// loadScopeCmds 异步拉取远程主机的命令 Tab 列表; 成功→rebuildTabs(命令组替换),
// 失败/无命令 → 仅内置页(静默, 帮助行无感)。
func (a *App) loadScopeCmds(c *remote.Client) {
	go func() {
		url := strings.TrimRight(c.Host.Addr, "/") + "/api/v1/commands"
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return
		}
		if c.Host.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Host.Token)
		}
		hc := &http.Client{Timeout: 2 * time.Second}
		resp, err := hc.Do(req)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return
		}
		var out struct {
			Commands []struct {
				Name   string `json:"name"`
				Exited bool   `json:"exited"`
			} `json:"commands"`
		}
		if json.NewDecoder(resp.Body).Decode(&out) != nil {
			return
		}
		list := make([]remoteCmdInfo, 0, len(out.Commands))
		for _, c := range out.Commands {
			list = append(list, remoteCmdInfo{Name: c.Name, Exited: c.Exited})
		}
		a.uiDraw(func() {
			a.scopeCmds = list
			a.rebuildTabs()
		})
	}()
}

// ensureScopeTerm 返回(必要时创建)第 pi 个远程命令 Tab 的终端视图。
func (a *App) ensureScopeTerm(pi int) *RemoteTermView {
	if a.scope == nil || pi >= len(a.scopeCmds) {
		return nil
	}
	if a.scopeTerms == nil {
		a.scopeTerms = map[int]*RemoteTermView{}
	}
	if v, ok := a.scopeTerms[pi]; ok {
		return v
	}
	c := a.scope.c
	// token 经 Sec-WebSocket-Protocol 携带(同 agent 侧鉴权; 不进 URL/日志)。
	hd := http.Header{}
	if c.Host.Token != "" {
		hd["Sec-WebSocket-Protocol"] = []string{c.Host.Token}
	}
	// http→ws / https→wss; 去路径后拼 /api/v1/term?id=N。
	base := strings.TrimRight(c.Host.Addr, "/")
	if i := strings.Index(base, "://"); i >= 0 {
		base = base[i+3:]
	}
	if j := strings.Index(base, "/"); j >= 0 {
		base = base[:j]
	}
	scheme := "ws"
	if strings.HasPrefix(c.Host.Addr, "https") {
		scheme = "wss"
	}
	wsURL := scheme + "://" + base + "/api/v1/term?id=" + strconv.Itoa(pi)
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hd)
	if err != nil {
		return nil // 连不上: Tab 保留, 视图内显错误
	}
	v := NewRemoteTermView(conn, fmt.Sprintf("⌨ %s", c.Host.Name))
	v.OnExited = func() {
		if pi < len(a.scopeCmds) && !a.scopeCmds[pi].Exited {
			a.scopeCmds[pi].Exited = true
			a.rebuildTabs()
		}
	}
	a.scopeTerms[pi] = v
	return v
}

// RemoteTermView 渲染远程命令 Tab 的终端帧(Go 侧网格 → tcell 逐格, 同 PaneView 口径)。
type RemoteTermView struct {
	*tview.Box
	conn       *websocket.Conn
	mu         sync.Mutex
	rows       [][]termCell // 最新帧网格
	curX, curY int
	curVis     bool
	exited     bool
	closed     bool
	Err        string // 连接失败原因(渲染用)
	// OnExited 进程退出回调(App 用来刷 Tab 名后缀)。
	OnExited           func()
	lastCols, lastRows int
}

type termCell struct {
	ch     rune
	w      int
	fg, bg *tcell.Color
	attr   tcell.Style
}

// NewRemoteTermView 创建视图并启动读循环。
func NewRemoteTermView(conn *websocket.Conn, name string) *RemoteTermView {
	v := &RemoteTermView{Box: tview.NewBox(), conn: conn}
	v.Box.SetBorder(false)
	_ = name
	go v.readLoop()
	return v
}

// readLoop 读帧 → 更新网格; 连接断开标记退出态。
func (v *RemoteTermView) readLoop() {
	for {
		mt, data, err := v.conn.ReadMessage()
		if err != nil {
			v.mu.Lock()
			v.exited = true
			v.closed = true
			cb := v.OnExited
			v.mu.Unlock()
			if cb != nil {
				cb()
			}
			return
		}
		if mt != websocket.TextMessage {
			continue
		}
		var fr struct {
			Exited bool `json:"exited"`
			Cursor struct {
				X   int  `json:"x"`
				Y   int  `json:"y"`
				Vis bool `json:"vis"`
			} `json:"cursor"`
			Lines [][]any `json:"lines"`
		}
		if json.Unmarshal(data, &fr) != nil {
			continue
		}
		rows := make([][]termCell, 0, len(fr.Lines))
		for _, row := range fr.Lines {
			tr := make([]termCell, 0, len(row))
			for _, cell := range row {
				arr, ok := cell.([]any)
				if !ok || len(arr) < 5 {
					continue
				}
				ch, _ := arr[0].(string)
				wf, _ := arr[1].(float64)
				tr = append(tr, termCell{
					ch: firstRune(ch), w: int(wf),
					fg: colorToTcell(arr[2]), bg: colorToTcell(arr[3]),
					attr: attrToStyle(arr[4]),
				})
			}
			rows = append(rows, tr)
		}
		v.mu.Lock()
		v.rows = rows
		v.curX, v.curY, v.curVis = fr.Cursor.X, fr.Cursor.Y, fr.Cursor.Vis
		wasExited := v.exited
		v.exited = fr.Exited
		v.mu.Unlock()
		if fr.Exited && !wasExited {
			if cb := v.OnExited; cb != nil {
				cb()
			}
		}
	}
}

func firstRune(s string) rune {
	for _, r := range s {
		return r
	}
	return ' '
}

func colorToTcell(c any) *tcell.Color {
	arr, ok := c.([]any)
	if !ok || len(arr) < 2 {
		return nil // null = 默认色
	}
	switch arr[0] {
	case "b":
		n, _ := arr[1].(float64)
		col := tcell.Color(int(n))
		return &col
	case "i":
		n, _ := arr[1].(float64)
		col := tcell.PaletteColor(int(n))
		return &col
	case "r":
		hex, _ := arr[1].(string)
		if len(hex) == 7 && hex[0] == '#' {
			v, err := strconv.ParseInt(hex[1:], 16, 32)
			if err == nil {
				col := tcell.NewRGBColor(int32(v>>16&0xff), int32(v>>8&0xff), int32(v&0xff))
				return &col
			}
		}
	}
	return nil
}

func attrToStyle(a any) tcell.Style {
	f, _ := a.(float64)
	st := tcell.StyleDefault
	if int(f)&1 != 0 {
		st = st.Bold(true)
	}
	if int(f)&2 != 0 {
		st = st.Dim(true)
	}
	if int(f)&8 != 0 {
		st = st.Underline(true)
	}
	if int(f)&32 != 0 {
		st = st.Reverse(true)
	}
	return st
}

// Draw 实现 tview.Widget: 逐格画帧网格(颜色/光标反色)。
func (v *RemoteTermView) Draw(screen tcell.Screen) {
	v.Box.Draw(screen)
	x, y, w, h := v.GetInnerRect()
	v.mu.Lock()
	rows := v.rows
	cx, cy, cv := v.curX, v.curY, v.curVis
	exited := v.exited
	v.mu.Unlock()
	if len(rows) == 0 {
		if exited {
			drawRunes(screen, i18n.T("term.exited"), x, y, w, tcell.StyleDefault.Dim(true))
		} else {
			drawRunes(screen, i18n.T("term.connecting"), x, y, w, tcell.StyleDefault.Dim(true))
		}
		return
	}
	for ry := 0; ry < h && ry < len(rows); ry++ {
		row := rows[ry]
		col := x
		for rx := 0; rx < len(row) && col < x+w; rx++ {
			cell := row[rx]
			if cell.w == 0 {
				continue // 宽字符续格
			}
			st := cell.attr
			if cell.fg != nil {
				st = st.Foreground(*cell.fg)
			}
			if cell.bg != nil {
				st = st.Background(*cell.bg)
			}
			if cv && cx == rx && cy == ry {
				st = st.Reverse(true) // 光标反色
			}
			r := cell.ch
			if r == 0 {
				r = ' '
			}
			rw := max(uniseg.StringWidth(string(r)), 1)
			for i := 0; i < rw && col+i < x+w; i++ {
				ch := rune(' ')
				if i == 0 {
					ch = r
				}
				screen.SetContent(col+i, y+ry, ch, nil, st)
			}
			col += rw
		}
		for ; col < x+w; col++ {
			screen.SetContent(col, y+ry, ' ', nil, tcell.StyleDefault)
		}
	}
}

// SendInput 键入写回远端 PTY(二进制帧)。
func (v *RemoteTermView) SendInput(b []byte) {
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return
	}
	_ = v.conn.WriteMessage(websocket.BinaryMessage, b)
}

// Resize 内容区尺寸变化 → 控制帧通知远端 PTY(变化才发)。
func (v *RemoteTermView) Resize(w, h int) {
	v.mu.Lock()
	closed := v.closed
	same := w == v.lastCols && h == v.lastRows
	v.lastCols, v.lastRows = w, h
	v.mu.Unlock()
	if closed || same || w <= 0 || h <= 0 {
		return
	}
	_ = v.conn.WriteMessage(websocket.TextMessage,
		[]byte(fmt.Sprintf(`{"type":"resize","cols":%d,"rows":%d}`, w, h)))
}

// ScrollBy 回滚: 控制帧通知远端(与本地 Pane 滚轮同语义)。
func (v *RemoteTermView) ScrollBy(delta, height int) {
	v.mu.Lock()
	closed := v.closed
	v.mu.Unlock()
	if closed {
		return
	}
	_ = v.conn.WriteMessage(websocket.TextMessage,
		[]byte(fmt.Sprintf(`{"type":"scroll","dy":%d}`, delta)))
}

// Close 关闭连接(切回本机作用域时)。
func (v *RemoteTermView) Close() {
	v.mu.Lock()
	v.closed = true
	v.mu.Unlock()
	_ = v.conn.Close()
}
