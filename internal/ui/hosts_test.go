//  v1.2 · remote-web-prd §3.5 全局作用域模型(GWT-R5/R6, 2026-12-24)。
// 约束对照: 红线2(每主机独立页面实例), 红线1(离线置灰), 零迁移(无主机且作用域=本机与现状一致);
// hosts 页删除(主机管理=全屏弹层), 命令 Tab 跟随主机。
package ui

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/gorilla/websocket"
	"github.com/rivo/tview"

	"decktop/internal/command"
	"decktop/internal/config"
	"decktop/internal/gpu"
)

func hostsCfg(addrs ...string) config.Config {
	cfg := config.Default()
	for i, a := range addrs {
		cfg.Hosts = append(cfg.Hosts, config.Host{Name: fmt.Sprintf("h%d", i), Addr: a})
	}
	return cfg
}

// v1.2: hosts 不占 Tab 位 —— 有/无 hosts 配置, Tab 行都只有内置页(+本机命令 Tab)。
func TestHostsNotInTabRow(t *testing.T) {
	a := newAppFor(hostsCfg("http://x:7575"), []*command.Pane{command.New("a", "true", 10)}, true)
	if got := strings.Join(a.frame.Names(), ","); got != "gpu,cpu,mem,io,net,a" {
		t.Fatalf("有 hosts 配置 Tab 行应 内置+本机命令: %q", got)
	}
	a.SelectTab(5)
	if pi := a.activePane(); pi != 0 {
		t.Fatalf("位置 5 应是命令页 0, got %d", pi)
	}
	b := newAppFor(hostsCfg("http://x:7575"), nil, false)
	if got := strings.Join(b.frame.Names(), ","); got != "cpu,mem,io,net,gpu" {
		t.Fatalf("无 GPU Tab 序应 cpu,mem,io,net,gpu: %q", got)
	}
}

// 无 hosts 配置: 界面与现状一致(回归锁, GWT-R14/零迁移)。
func TestHostsAbsentWithoutConfig(t *testing.T) {
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)
	if strings.Contains(strings.Join(a.frame.Names(), ","), "hosts") {
		t.Fatal("无配置不应出现 hosts 页")
	}
	a.SelectTab(5) // 命令页
	if pi := a.activePane(); pi != 0 {
		t.Fatalf("位置 5 应是命令页, got %d", pi)
	}
}

// ^B h: 有远程主机 → 开主机管理界面; 命令页(无主机)透传照旧。
func TestLeaderH(t *testing.T) {
	a := newAppFor(hostsCfg("http://x:7575"), nil, true)
	a.tv = tview.NewApplication()
	a.SelectTab(cpuTab)
	a.leaderKey(tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	if a.mgmt == nil {
		t.Fatal("^B h 有远程主机应打开主机管理界面")
	}
	a.closeMgmt()
	if a.mgmt != nil {
		t.Fatal("Esc/关闭后 mgmt 应清空")
	}
	panes := []*command.Pane{command.New("a", "true", 10)}
	b := newAppFor(config.Default(), panes, true)
	b.SelectTab(5) // 命令页
	e := tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone)
	if got := b.leaderKey(e); got == nil && b.active == 5 && b.addModal == nil && b.mgmt == nil {
		// 命令页不拦截: 事件透传(转发进 PTY, 返回 nil), 页签不变。
	} else {
		t.Fatalf("无远程主机时命令页 ^B h 不应拦截, got=%v active=%d modal=%v", got, b.active, b.addModal != nil)
	}
}

// 无远程主机时, 任意内置页 ^B h → 打开「添加远程主机」弹层(零迁移)。
func TestLeaderHNoHostsBuiltinOpensAdd(t *testing.T) {
	a := newAppFor(config.Default(), nil, true)
	a.tv = tview.NewApplication()
	for _, tab := range []int{gpuTab, cpuTab, memTab, ioTab, netTab} {
		a.addModal = nil
		a.SelectTab(tab)
		a.leaderKey(tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
		if a.addModal == nil {
			t.Fatalf("内置页 %d 无远程主机时 ^B h 应打开添加弹层", tab)
		}
		if a.builtinOf(a.active) != a.builtinOf(tab) {
			t.Fatalf("内置页 %d: 弹层期间不应切页", tab)
		}
		a.closeAdd()
	}
	if len(a.hosts) != 0 {
		t.Fatal("未提交不应有主机")
	}
}

// 从内置页 ^B h 添加成功: 打开主机管理界面(本机+远程两行), 持久化钩子被调;
// 删除后持久化为空。
func TestAddFromBuiltinOpensMgmt(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"proto":1,"host":{"name":"remote-x"}}`)
	}))
	defer srv.Close()
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)
	a.tv = tview.NewApplication()
	a.ctx = context.Background()
	var saved []config.Host
	a.SetHostsSaver(func(hs []config.Host) error { saved = append([]config.Host(nil), hs...); return nil })
	a.SelectTab(cpuTab)
	a.leaderKey(tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	if a.addModal == nil {
		t.Fatal("^B h 应打开添加弹层")
	}
	a.addModal.af.SetText(srv.URL)
	a.submitAdd(a.addModal.af, a.addModal.tf, a.addModal.help)
	if a.addModal != nil {
		t.Fatalf("成功后应关弹层: %s", a.addModal.help.GetText(false))
	}
	if len(a.hosts) != 1 {
		t.Fatalf("应入列 1 台主机: hosts=%d (%s)", len(a.hosts), a.addModal.help.GetText(false))
	}
	if a.mgmt == nil {
		t.Fatal("添加成功应打开主机管理界面")
	}
	lines := a.hostRows(140)
	if len(lines) != 3 || !strings.Contains(lines[1].Text, "本机") || !strings.Contains(lines[2].Text, "127.0.0.1") {
		t.Fatalf("管理界面应 本机+远程 两行(+表头), got %d: %q | %q", len(lines), lines[0].Text, lines[len(lines)-1].Text)
	}
	if len(saved) != 1 || saved[0].Addr != srv.URL {
		t.Fatalf("应持久化 1 台主机: %+v", saved)
	}
	// Tab 行不含 hosts(v1.2)
	if strings.Contains(strings.Join(a.frame.Names(), ","), "hosts") {
		t.Fatalf("Tab 行不应有 hosts: %q", strings.Join(a.frame.Names(), ","))
	}
	// 删除 → 持久化为空
	a.mgmt.pg.SetLines(a.hostRows(140))
	a.mgmt.pg.Select(2)
	a.removeHostSel()
	if len(a.hosts) != 0 || len(saved) != 0 {
		t.Fatalf("删光后应无主机且持久化空: hosts=%d saved=%v", len(a.hosts), saved)
	}
	a.closeMgmt()
	for _, c := range a.hosts {
		c.Close()
	}
}

// 运行时添加: 假 agent 校验可连后入列; 同址去重。
func TestAddHostRuntime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"proto":1}`)
	}))
	defer srv.Close()
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)
	a.tv = tview.NewApplication()
	a.ctx = context.Background()
	a.openAdd()
	if a.addModal == nil {
		t.Fatal("弹层应打开")
	}
	a.addModal.af.SetText(srv.URL)
	a.submitAdd(a.addModal.af, a.addModal.tf, a.addModal.help)
	if len(a.hosts) != 1 {
		t.Fatalf("应添加 1 台主机, got %d (%s)", len(a.hosts), a.addModal.help.GetText(false))
	}
	// 同址去重(管理界面重开后再加)。
	a.closeMgmt()
	a.openAdd()
	a.addModal.af.SetText(srv.URL)
	a.submitAdd(a.addModal.af, a.addModal.tf, a.addModal.help)
	if len(a.hosts) != 1 {
		t.Fatalf("同址应去重, got %d", len(a.hosts))
	}
	a.closeMgmt()
	for _, c := range a.hosts {
		c.Close()
	}
}

// GWT-R5/R8(实例级): 切作用域换独立页面实例(系统栏来源随之), 切回恢复本地;
// 两主机实例互不共享。
func TestScopeSwapsPageInstances(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	a := newAppFor(hostsCfg(srv.URL, srv.URL), nil, true)
	a.tv = tview.NewApplication()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.ctx = ctx
	for _, c := range a.hosts {
		go c.Run(ctx)
	}
	localIO := a.io
	a.setScopeRemote(a.hosts[0])
	if a.scope == nil || a.io == localIO {
		t.Fatal("切作用域后 io 页应换成远程实例")
	}
	// 系统栏统一口径(2026-12-24): decktop <版本> ● 远程地址, 不重复主机名。
	if !strings.Contains(a.header.scopeTitle, "●") || !strings.Contains(a.header.scopeTitle, "127.0.0.1") || strings.Contains(a.header.scopeTitle, "h0") {
		t.Fatalf("系统栏应显 decktop 版本 ● 远程地址: %q", a.header.scopeTitle)
	}
	// 远程实例上选盘不影响本地实例(红线2)。
	a.io.Select(1)
	if localIO.Selected() != 0 {
		t.Fatal("本地实例选中状态被串了(红线2)")
	}
	// 切回本机作用域。
	a.setScopeLocal()
	if a.scope != nil || a.io != localIO {
		t.Fatal("切回应恢复本地实例")
	}
	if !strings.Contains(a.header.scopeTitle, "本机") {
		t.Fatalf("切回后系统栏应显 本机: %q", a.header.scopeTitle)
	}
	// 切第二台: 又是新实例(与第一台不共享)。
	first := a.io
	a.setScopeRemote(a.hosts[1])
	if a.io == first {
		t.Fatal("第二台主机应又是独立实例")
	}
	a.setScopeLocal()
}

// GWT-R5: 选中离线远程主机 → 不切换 + 弹框「主机离线」, 停留原作用域。
func TestMgmtEnterOfflineDialog(t *testing.T) {
	a := newAppFor(hostsCfg("http://127.0.0.1:1"), nil, true) // 连不上 → offline
	a.tv = tview.NewApplication()
	a.openMgmt()
	if a.mgmt == nil {
		t.Fatal("mgmt 应打开")
	}
	a.mgmt.pg.SetLines(a.hostRows(140))
	a.mgmt.pg.Select(2) // 远程行
	a.mgmtEnter(2)
	if a.scope != nil {
		t.Fatal("离线主机不应切作用域")
	}
	if a.notice == nil || !strings.Contains(a.notice.GetText(false), "主机离线") {
		t.Fatalf("应弹框「主机离线」: notice=%v", a.notice)
	}
	a.closeNotice()
	if a.notice != nil {
		t.Fatal("notice 应关闭")
	}
}

// 主机行渲染: 离线行置灰 + 过期文案(红线1)。
func TestHostRowsOffline(t *testing.T) {
	a := newAppFor(hostsCfg("http://127.0.0.1:1"), nil, true)
	lines := a.hostRows(140)
	if len(lines) != 3 {
		t.Fatalf("应表头+本机+远程三行, got %d", len(lines))
	}
	for _, col := range []string{"主机", "系统", "地址", "状态", "CPU", "MEM", "磁盘", "网络", "GPU"} {
		if !strings.Contains(lines[0].Text, col) {
			t.Fatalf("表头缺列 %q: %q", col, lines[0].Text)
		}
	}
	if !strings.Contains(lines[1].Text, "本机") {
		t.Fatalf("第二行应为本机: %q", lines[1].Text)
	}
	st := lines[2].Text
	if !strings.Contains(st, "h0") || !strings.ContainsAny(st, "●◌…⚠?") {
		t.Fatalf("远程行应含名称与状态图标: %q", st)
	}
	_ = time.Now()
}

// 总览行列完整度(B5): 本机行带指标(非空), 窄宽度降级不超宽。
func TestHostRowsColumns(t *testing.T) {
	a := newAppFor(hostsCfg("http://x:7575"), nil, true)
	lines := a.hostRows(140)
	if len(lines) != 3 {
		t.Fatalf("应表头+本机+远程, got %d", len(lines))
	}
	if !strings.Contains(lines[1].Text, "本机") || !strings.Contains(lines[1].Text, "在线") {
		t.Fatalf("本机行缺地址占位/状态: %q", lines[1].Text)
	}
	fullW := len([]rune(lines[0].Text))
	midW := len([]rune(a.hostRows(100)[0].Text))
	narW := len([]rune(a.hostRows(60)[0].Text))
	if !(fullW > midW && midW > narW) {
		t.Fatalf("列降级未生效: full=%d mid=%d narrow=%d", fullW, midW, narW)
	}
	for _, w := range []int{140, 100, 60} {
		if !strings.Contains(a.hostRows(w)[0].Text, "主机") {
			t.Fatalf("w=%d 表头应含主机列", w)
		}
	}
}

// 回归锁( 2026-12-23): 增删主机后 root Flex 里挂的 TabFrame 对象不变(原地更新)。
func TestRebuildTabsUpdatesVisibleTabRow(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"proto":1,"host":{"name":"rx"}}`)
	}))
	defer srv.Close()
	a := newAppFor(config.Default(), nil, true)
	a.tv = tview.NewApplication()
	a.ctx = context.Background()
	a.headerH = a.header.ContentHeight()
	root := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.header, a.headerH+2, 0, false).
		AddItem(a.frame, 0, 1, true)
	a.tv.SetRoot(root, true)
	frameBefore := a.frame
	if got := strings.Join(frameBefore.Names(), ","); got != "gpu,cpu,mem,io,net" {
		t.Fatalf("初始 Tab: %q", got)
	}
	a.SelectTab(cpuTab)
	a.leaderKey(tcell.NewEventKey(tcell.KeyRune, 'h', tcell.ModNone))
	a.addModal.af.SetText(srv.URL)
	a.submitAdd(a.addModal.af, a.addModal.tf, a.addModal.help)
	if a.frame != frameBefore {
		t.Fatal("rebuildTabs 不应替换 TabFrame 对象(root 会持旧指针)")
	}
	if got := root.GetItem(1); got != tview.Primitive(a.frame) {
		t.Fatal("root Flex 第 2 项应仍是当前 a.frame")
	}
	// v1.2: 添加主机不改 Tab 行(无 hosts 位); 管理界面已开。
	if got := strings.Join(a.frame.Names(), ","); got != "gpu,cpu,mem,io,net" {
		t.Fatalf("添加主机后 Tab 行仍应只有内置页: %q", got)
	}
	if a.mgmt == nil {
		t.Fatal("添加成功应打开管理界面")
	}
	a.mgmt.pg.SetLines(a.hostRows(140))
	a.mgmt.pg.Select(2)
	a.removeHostSel()
	if got := strings.Join(a.frame.Names(), ","); got != "gpu,cpu,mem,io,net" {
		t.Fatalf("删除后 Tab 行应仍为内置页: %q", got)
	}
	a.closeMgmt()
	for _, c := range a.hosts {
		c.Close()
	}
}

// F1 §3.11: --connect 启动 → 目标活络后落到其完整视图(作用域切换)。
func TestStartupScopeLandsOnRemote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 先发一帧合法帧(客户端转 live), 再挂住连接(否则 EOF 又回 offline)。
		fmt.Fprintln(w, `{"proto":1,"host":{"name":"rx"}}`)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer srv.Close()
	cfg := config.Default()
	// 地址取 httptest 端口(非 7575), --connect 原样传入。
	cfg.Hosts = []config.Host{{Name: "r", Addr: srv.URL}}
	a := newAppFor(cfg, nil, true)
	a.tv = tview.NewApplication()
	a.ctx = context.Background()
	a.uiQueue = func(f func()) { f() } // 测试钩子: 探针 goroutine 的 UI 动作直调
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, c := range a.hosts {
		go c.Run(ctx) // 客户端需运行才会转 live
	}
	a.SetStartupHostsPage()
	a.SetStartupScope(strings.TrimPrefix(srv.URL, "http://"))
	a.applyStartupHostsPage() // 内部起探测 goroutine
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if a.scope != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if a.scope == nil {
		t.Fatal("--connect 目标活络应切到其作用域")
	}
	if !strings.Contains(a.header.scopeTitle, "127.0.0.1") {
		t.Fatalf("系统栏应显远程 IP: %q", a.header.scopeTitle)
	}
	a.setScopeLocal()
	for _, c := range a.hosts {
		c.Close()
	}
}

// F1 §3.11: --connect 目标不可达 → 回退本机作用域 + 显式提示(不阻塞)。
func TestStartupScopeFallbackNotice(t *testing.T) {
	cfg := config.Default()
	cfg.Hosts = []config.Host{{Name: "r", Addr: "http://127.0.0.1:1"}} // 不可达
	a := newAppFor(cfg, nil, true)
	a.tv = tview.NewApplication()
	a.ctx = context.Background()
	a.uiQueue = func(f func()) { f() }
	a.SetStartupHostsPage()
	a.SetStartupScope("127.0.0.1:1")
	a.applyStartupHostsPage()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if a.notice != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if a.notice == nil {
		t.Fatal("不可达应显式提示回退")
	}
	if !strings.Contains(a.notice.GetText(false), "本机作用域") {
		t.Fatalf("提示文案应含回退本机: %q", a.notice.GetText(false))
	}
	if a.scope != nil {
		t.Fatal("回退后作用域应为本机")
	}
	a.closeNotice()
	for _, c := range a.hosts {
		c.Close()
	}
}

// GWT-R6: 远程命令 Tab 键入写回 —— RemoteTermView.SendInput 经 WS 二进制帧到对端。
func TestRemoteTermInput(t *testing.T) {
	up := websocket.Upgrader{Subprotocols: []string{"T"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		// 服务端: 收一条二进制 → 回一帧 → 关闭
		mt, data, err := conn.ReadMessage()
		if err != nil || mt != websocket.BinaryMessage || string(data) != "hi" {
			conn.Close()
			return
		}
		conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"frame","rev":1,"exited":false,"cursor":{"x":0,"y":0,"vis":false},"lines":[[["x",1,null,null,0]]]}`))
		<-r.Context().Done()
	}))
	defer srv.Close()
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/term?id=0"
	hd := http.Header{"Sec-WebSocket-Protocol": []string{"T"}}
	conn, _, err := websocket.DefaultDialer.Dial(url, hd)
	if err != nil {
		t.Fatal(err)
	}
	v := NewRemoteTermView(conn, "t")
	v.SendInput([]byte("hi"))
	// 等回帧渲染(读循环解析)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		v.mu.Lock()
		n := len(v.rows)
		v.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	v.mu.Lock()
	ok := len(v.rows) > 0
	v.mu.Unlock()
	if !ok {
		t.Fatal("键入写回后应收到对端帧")
	}
	v.Close()
}

// v1.3 使用反馈修复: 远程作用域下本地命令 Tab 与远程命令 Tab 并存可达
// (Tab 行 = 内置 + 远程命令 + 本地 pane; 输入按组路由)。
func TestRemoteScopeLocalCmdTabsCoexist(t *testing.T) {
	panes := []*command.Pane{command.New("rsh", "bash", 10)}
	a := newAppFor(hostsCfg("http://x:7575"), panes, true)
	a.tv = tview.NewApplication()
	a.setScopeRemote(a.hosts[0]) // 建作用域(生产由管理界面 Enter 触发)
	// 模拟 loadScopeCmds 结果(生产为异步拉取)。
	a.scopeCmds = []remoteCmdInfo{{Name: "top"}, {Name: "rshell"}}
	a.rebuildTabs()
	if got := strings.Join(a.frame.Names(), ","); got != "gpu,cpu,mem,io,net,top,rshell,rsh" {
		t.Fatalf("远程作用域 Tab 行应 远程命令+本地 pane 并存: %q", got)
	}
	// 远程组 Tab 选中(标题=远程命令名)。
	a.SelectTab(5)
	if !strings.Contains(a.frame.Title(), "top") {
		t.Fatalf("位置 5 应为远程 top Tab: %q", a.frame.Title())
	}
	// 本地组 Tab 选中(标题=本地 pane 名)。
	a.SelectTab(7)
	if !strings.Contains(a.frame.Title(), "rsh") {
		t.Fatalf("位置 7 应为本地 rsh Tab: %q", a.frame.Title())
	}
	// 输入路由不 panic: 远程组无 term 视图=静默; 本地组→panes[0].SendInput。
	a.active = 5
	a.sendPane([]byte("x"))
	a.active = 7
	a.sendPane([]byte("x"))
	// cmdGroup 分组映射: pi 0=top(远程), 2=rsh(本地组下标 0)。
	if rem, _ := a.cmdGroup(0); !rem {
		t.Fatal("pi=0 应为远程组")
	}
	if _, li := a.cmdGroup(2); li != 0 {
		t.Fatal("cmdGroup 本地组下标应 0")
	}
	a.setScopeLocal()
	for _, c := range a.hosts {
		c.Close()
	}
}

// 头部聚合只吃当前作用域快照: 本机作用域喂本地帧; 远程作用域下本地帧不串
// (Win 截图 image5 bug: 远程作用域头部显本地聚合值)。
func TestHeaderAggFollowsScope(t *testing.T) {
	a := newAppFor(hostsCfg("http://127.0.0.1:1", "http://127.0.0.1:2"), nil, true)
	a.tv = tview.NewApplication()
	s := gpu.Snapshot{Ready: true, States: []gpu.State{
		{Index: 0, Power: 100, PowerLim: 300, Util: 50, MemUsed: 1024, MemTotal: 2048},
	}}
	// 本机作用域: 本地帧喂头部
	a.applySnapshotLocal(s, a.gpu)
	if len(a.header.gpu.States) == 0 {
		t.Fatal("本机作用域应喂头部聚合")
	}
	// 远程作用域: 本地帧不再串头部(清空后喂, 头部保持空)
	a.header.gpu = gpu.Snapshot{}
	a.scope = &remoteScope{} // 仅置作用域标记(不建连接)
	a.applySnapshotLocal(s, a.gpu)
	a.scope = nil
	if len(a.header.gpu.States) != 0 {
		t.Errorf("远程作用域下本地帧不应串头部聚合")
	}
}
