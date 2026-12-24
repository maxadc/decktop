package ui

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/rivo/tview"

	"decktop/internal/command"
	"decktop/internal/config"
	cpumon "decktop/internal/cpu"
	"decktop/internal/disk"
	"decktop/internal/gpu"
	"decktop/internal/i18n"
	memmon "decktop/internal/mem"
	gpunet "decktop/internal/net"
	"decktop/internal/remote"
)

// 页面名与内置 Tab 顺序。
const gpuPage = "gpu"
const ioPage = "io"
const netPage = "net"
const cpuPage = "cpu"
const memPage = "mem"

// 内置 Tab(0 基): gpu, cpu, mem, io, net, 之后依次是命令 Tab。
// v1.2 §3.5: hosts 页删除(主机管理为全屏弹层, 不占 Tab 位)。
const (
	gpuTab = 0
	cpuTab = 1
	memTab = 2
	ioTab  = 3
	netTab = 4
)

// lastBuiltin 是最后一个内置页号; 命令页从其后起。
const lastBuiltin = netTab

func panePage(i int) string  { return "pane-" + strconv.Itoa(i) }
func rpanePage(i int) string { return "rpane-" + strconv.Itoa(i) }

// App 把 tview 应用、Tab 路由、GPU 采样循环、命令页同步串在一起。
// 渲染/尺寸变化/鼠标分发由 tview/tcell 负责，界面层只描述"画什么"。
type App struct {
	tv     *tview.Application
	cfg    config.Config
	panes  []*command.Pane
	hasGPU bool // nvidia-smi 在 $PATH: 否则 gpu Tab 移到 net 后(仍可见)
	header *Header
	frame  *TabFrame
	gpu    *GpuPage
	io     *IOPage
	net    *NetPage
	cpu    *CPUPage
	mem    *MemPage
	pages  *tview.Pages
	pvs    []*PaneView // 与 panes 一一对应(逐格渲染命令网格)

	active int // 可见 Tab 位置: 0 = 第一个 Tab; ≥ nbuiltin() 时 = panes[i-nbuiltin()]
	leader bool
	paused bool // 空格暂停: 冻结监视页刷新(仅 UI 线程读写, 无锁)

	// 远程主机(remote-web PRD §3.5 v1.2 全局作用域): 主机管理为全屏弹层(mgmt),
	// 选定远程主机 = 切作用域(系统栏+全部页取自该机); 命令 Tab 跟随主机。
	hosts          []*remote.Client
	mgmt           *hostMgmt // 非 nil = 主机管理界面打开(全屏弹层)
	scope          *remoteScope
	scopeCmds      []remoteCmdInfo // 远程作用域的命令 Tab(来自 /api/v1/commands)
	scopeTerms     map[int]*RemoteTermView
	addModal       *hostAddModal
	ctx            context.Context
	lastHostClick  int // 最近一次管理界面鼠标点行(-1 无)
	lastHostClickT time.Time
	// saveHosts 持久化运行时添加/删除的主机(nil = 不落盘, 单测默认); main 注入 config.SaveHosts。
	saveHosts func([]config.Host) error
	// startupHostsPage: --connect 启动(PRD §3.11)时 Run() 直接切到主机总览页。
	startupHostsPage bool
	// startupScope: --connect 目标地址; Run() 内探测活络后切到该机作用域,
	// 连不上/鉴权失败 → 回退本机作用域 + 显式提示(§3.11 v1.2)。
	startupScope string
	notice       *tview.TextView // 全屏提示框(离线弹框/回退提示; Enter/Esc 关)
	// uiQueue 非 nil 时替代 tv.QueueUpdateDraw 直调 f(测试钩子: tview 未 Run 时
	// 队列不消费, 探针 goroutine 的 UI 动作永不执行)。
	uiQueue func(func())

	snap gpu.Snapshot
	// 本地最新快照(总览页本机行指标用; 与本地页面实例同源, 钻取不影响)。
	lCPU      cpumon.Snapshot
	lMem      memmon.Snapshot
	lIO       disk.Snapshot
	lNet      gpunet.Snapshot
	headerH   int    // 构建当前 root 时的头部内容行数
	baseTitle string // 最近一次框顶基名(钻取后缀刷新复用)
	lastW     int    // 最近一次绘制的屏幕尺寸
	lastH     int
}

// remoteScope 是一次远程作用域: 每主机独立页面实例 = 天然状态隔离(红线2)。
// remoteScope 是一个远程主机的作用域: 该主机专属页面实例 + 馈送循环(v1.2 §3.5)。
type remoteScope struct {
	c       *remote.Client
	gpu     *GpuPage
	io      *IOPage
	net     *NetPage
	cpu     *CPUPage
	mem     *MemPage
	stop    chan struct{}
	wg      sync.WaitGroup
	hostTag string // 标题后缀 " · name●/◌"

	// 切换前的本地页面实例(切回时换回)。
	prevGPU *GpuPage
	prevIO  *IOPage
	prevNet *NetPage
	prevCPU *CPUPage
	prevMem *MemPage
}

// NewApp 创建界面。panes 尚未启动（Run 里统一 Start）。
// 无 nvidia-smi 时 gpu Tab 不隐藏, 但移到 net 后面(末位), 让用户看到报错原因。
func NewApp(cfg config.Config, panes []*command.Pane) *App {
	return newAppFor(cfg, panes, gpu.Available())
}

// AppVersion 是软件版本号(main.go 启动时从 ldflags 注入的 appVersion 赋值),
// 作用域系统栏用: "decktop <版本> ● 本机/远程地址"。
var AppVersion = "dev"

// scopeTitle 拼作用域系统栏文本: decktop <版本> ● <本机|host:port>。
func scopeTitle(scope string) string {
	return "decktop " + AppVersion + " ● " + scope
}

// newAppFor 创建界面, hasGPU 显式控制 gpu Tab 位置（单测用）。
func newAppFor(cfg config.Config, panes []*command.Pane, hasGPU bool) *App {
	a := &App{cfg: cfg, panes: panes, hasGPU: hasGPU}
	a.header = NewHeader()
	// 作用域系统栏常驻(本机态默认行; 切远程作用域时覆盖)。
	a.header.SetScope(scopeTitle(i18n.T("sys.scope.local")), i18n.T("sys.scope.hint"))
	a.gpu = NewGpuPage(cfg)
	a.io = NewIOPage(cfg)
	a.net = NewNetPage(cfg)
	a.cpu = NewCPUPage()
	a.mem = NewMemPage()
	a.pages = tview.NewPages()

	names := []string{"gpu", "cpu", "mem", "io", "net"}
	if !hasGPU {
		names = []string{"cpu", "mem", "io", "net", "gpu"} // gpu 移到 net 后, 仍可见
	}
	a.pages.AddPage(gpuPage, a.gpu, true, false)
	a.pages.AddPage(ioPage, a.io, true, false)
	a.pages.AddPage(netPage, a.net, true, false)
	a.pages.AddPage(cpuPage, a.cpu, true, false)
	a.pages.AddPage(memPage, a.mem, true, false)
	// 远程主机: 配置了才建客户端(主机管理弹层用; v1.2 不占 Tab 位)。
	if len(cfg.Hosts) > 0 {
		a.hosts = make([]*remote.Client, 0, len(cfg.Hosts))
		for _, h := range cfg.Hosts {
			if strings.TrimSpace(h.Addr) == "" {
				continue
			}
			a.hosts = append(a.hosts, remote.NewClient(remote.Host{Name: h.Name, Addr: h.Addr, Token: h.Token}))
		}
	}
	for i, p := range panes {
		names = append(names, p.Name)
		// 页面自身不再画框: 边框与标题由 TabFrame 统一画, 保证 Tab 与框相连。
		pv := NewPaneView(p) // 逐格渲染虚拟屏幕(带颜色), 每帧现读
		a.pvs = append(a.pvs, pv)
		a.pages.AddPage(panePage(i), pv, true, false)
	}
	a.frame = NewTabFrame(names, a.pages, a.SelectTab)
	a.SelectTab(0) // 有 GPU 落在 gpu; 无 GPU 落在 cpu(gpu 在末位)
	return a
}

// ioTitle 是 io 页在框顶显示的标题。
const ioTitle = " Disk I/O "

// netTitle 是 net 页在框顶显示的标题。
const netTitle = " Network Traffic "

// cpuTitle / memTitle 是 cpu / mem 页在框顶显示的标题。
const cpuTitle = " CPU "
const memTitle = " Memory "

// gpuTitle 是 gpu 页在框顶显示的标题。
const gpuTitle = " GPU "

// Run 阻塞运行界面：启动全部命令页、采样循环，直到退出。
func (a *App) Run() error {
	a.tv = tview.NewApplication()

	for _, p := range a.panes {
		// 先按经典 80x24 启动, 首帧 beforeDraw 会同步为真实尺寸;
		// agent 托管模式(--agent 并存)已由 main 拉起, 不重复 Start(F2 §3.12)。
		if !p.Started() {
			if err := p.Start(80, 24); err != nil {
				p.StartFailed(err)
			}
		}
	}
	a.rebuildRoot()

	a.tv.
		SetInputCapture(a.onKey).
		SetMouseCapture(a.onMouse).
		SetBeforeDrawFunc(a.beforeDraw).
		EnableMouse(true).
		SetRoot(a.root(), true).
		SetFocus(a.frame)

	// --connect 启动: 直接落在主机总览页(本机+远程行), 连不上不阻塞启动。
	a.applyStartupHostsPage()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.ctx = ctx

	// 远程主机连接循环(仅配置/添加了 hosts 时)。
	for _, c := range a.hosts {
		go c.Run(ctx)
	}

	// 本地页面实例在启动时捕获: 钻取远程时 a.io/a.gpu… 会换成远程实例,
	// 本地采样必须继续喂"原本的"本地实例, 否则本地数据会覆盖远程页(GWT-R5)。
	localGPU, localIO, localNet, localCPU, localMem := a.gpu, a.io, a.net, a.cpu, a.mem

	// GPU 采样: 每来一份快照就刷新头部/图表(暂停中只丢应用, 采样不断档)
	snapCh := make(chan gpu.Snapshot, 1)
	mon := gpu.NewMonitor(a.cfg.HistorySize)
	go mon.Run(ctx, a.cfg.Interval.Duration, snapCh)
	go func() {
		for s := range snapCh {
			a.tv.QueueUpdateDraw(func() {
				if !a.paused {
					a.applySnapshotLocal(s, localGPU)
				}
			})
		}
	}()

	// 磁盘 IO 采样: 与 GPU 同节奏, 只喂 io 页
	dsnapCh := make(chan disk.Snapshot, 1)
	dmon := disk.NewMonitor(a.cfg.HistorySize)
	go dmon.Run(ctx, a.cfg.Interval.Duration, dsnapCh)
	go func() {
		for s := range dsnapCh {
			a.tv.QueueUpdateDraw(func() {
				if !a.paused {
					localIO.SetSnapshot(s)
					a.lIO = s
					if a.scope == nil { // 远程作用域头部由远程帧喂, 防双源交替跳动
						a.header.SetDisk(s)
					}
				}
			})
		}
	}()

	// 网络流量采样: 同节奏, 只喂 net 页
	nsnapCh := make(chan gpunet.Snapshot, 1)
	nmon := gpunet.NewMonitor(a.cfg.HistorySize)
	go nmon.Run(ctx, a.cfg.Interval.Duration, nsnapCh)
	go func() {
		for s := range nsnapCh {
			a.tv.QueueUpdateDraw(func() {
				if !a.paused {
					localNet.SetSnapshot(s)
					a.lNet = s
					if a.scope == nil {
						a.header.SetNET(s)
					}
				}
			})
		}
	}()

	// CPU 采样: 同节奏, 只喂 cpu 页
	csnapCh := make(chan cpumon.Snapshot, 1)
	cmon := cpumon.NewMonitor(a.cfg.HistorySize)
	go cmon.Run(ctx, a.cfg.Interval.Duration, csnapCh)
	go func() {
		for s := range csnapCh {
			a.tv.QueueUpdateDraw(func() {
				if !a.paused {
					localCPU.SetSnapshot(s)
					a.lCPU = s
					if a.scope == nil {
						a.header.SetCPU(s)
					}
				}
			})
		}
	}()

	// 内存采样: 同节奏, 只喂 mem 页
	msnapCh := make(chan memmon.Snapshot, 1)
	mmon := memmon.NewMonitor(a.cfg.HistorySize)
	go mmon.Run(ctx, a.cfg.Interval.Duration, msnapCh)
	go func() {
		for s := range msnapCh {
			a.tv.QueueUpdateDraw(func() {
				if !a.paused {
					localMem.SetSnapshot(s)
					a.lMem = s
					if a.scope == nil {
						a.header.SetMEM(s)
					}
				}
			})
		}
	}()

	// 定时重绘: 命令页网格、图表按节拍刷新(PaneView 每帧现读, 无需显式推送)
	go func() {
		t := time.NewTicker(150 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if a.scope != nil {
					a.refreshHostTag() // 标题帧龄/状态图标随刷新
				}
				a.tv.QueueUpdateDraw(func() {})
			}
		}
	}()

	return a.tv.Run()
}

// --- 布局 -------------------------------------------------------------

func (a *App) root() tview.Primitive {
	return tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(a.header, a.headerH+2, 0, false). // +2 是头部上下边框
		AddItem(a.frame, 0, 1, true)              // Tab 与页面框一体的容器
}

// rebuildRoot 在头部行数变化（如 GPU 数量变化）时重建布局。
func (a *App) rebuildRoot() {
	a.headerH = a.header.ContentHeight()
	a.tv.SetRoot(a.root(), true)
	a.tv.SetFocus(a.frame)
}

func (a *App) applySnapshotLocal(s gpu.Snapshot, p *GpuPage) {
	a.snap = s
	p.SetSnapshot(s)
	if a.scope == nil { // 仅本机作用域喂头部聚合; 远程作用域由远程帧喂(GWT 聚合失配修复)
		a.header.SetGPU(s)
	}
	if a.header.ContentHeight() != a.headerH {
		a.rebuildRoot()
	}
}

// 内容区高度: 屏幕 - 头部(h+2) - TabFrame 顶部 2 行(Tab 行+框顶边) - 底边 1 行
func (a *App) paneInnerH() int {
	h := a.lastH - (a.headerH + 2) - 2 - 1
	if h < 2 {
		return 2
	}
	return h
}

// 内容区宽度: 屏幕宽 - 页面框左右边框
func (a *App) paneInnerW() int {
	w := a.lastW - 2
	if w < 10 {
		return 10
	}
	return w
}

// beforeDraw 每帧同步所有子进程 PTY 尺寸。触发源不只是屏幕尺寸：头部行数
// 也会变(如首帧 GPU 快照到达后概览 1 行变 3 行: 概览+每卡+驱动)，rebuildRoot
// 压缩内容区后 PTY 必须跟着缩，否则虚拟屏幕比可见区高一行, 全屏子程序整体错位。
// Pane.Resize 内部自行判断是否真的变了, 尺寸未变时是 no-op, 每帧调用无副作用。
// 注意必须返回 false：返回 true 表示"已自行完成绘制，跳过正常渲染"。
func (a *App) beforeDraw(screen tcell.Screen) bool {
	a.lastW, a.lastH = screen.Size()
	for _, p := range a.panes {
		p.Resize(a.paneInnerW(), a.paneInnerH())
	}
	// 远程作用域: 活动远程命令 Tab 的 PTY 尺寸经终端通道 resize 通知远端(§3.12)。
	if a.scope != nil {
		if pi := a.activePane(); pi >= 0 {
			if remote, li := a.cmdGroup(pi); remote {
				if v := a.scopeTerms[li]; v != nil {
					v.Resize(a.paneInnerW(), a.paneInnerH())
				}
			}
		}
	}
	return false
}

// --- Tab 与内容同步 ---------------------------------------------------

// nbuiltin 当前内置 Tab 数(v1.2: hosts 不占位, 恒 lastBuiltin+1)。
func (a *App) nbuiltin() int { return lastBuiltin + 1 }

// paneSentinel 是 builtinOf 对"该位置是命令页"的哨兵返回值。
const paneSentinel = 100

// builtinOf 把可见 Tab 位置映射成内置页号。
// 有 GPU: gpu,cpu,mem,io,net (位置即页号); 无 GPU: cpu,mem,io,net,gpu(gpu 移末位)。
// 位置 ≥ nbuiltin() 为命令页 → 返回 paneSentinel。
func (a *App) builtinOf(pos int) int {
	if pos >= lastBuiltin+1 {
		return paneSentinel
	}
	if !a.hasGPU {
		ids := []int{cpuTab, memTab, ioTab, netTab, gpuTab}
		if pos >= 0 && pos < len(ids) {
			return ids[pos]
		}
	}
	return pos
}

// SelectTab 切到可见 Tab 位置 i (0 = 第一个 Tab, 命令页 = nbuiltin()+k)。
func (a *App) SelectTab(i int) {
	if i < 0 {
		i = 0
	}
	// 命令 Tab 数随作用域(远程=远程命令+本地并存)。
	if max := a.nbuiltin() - 1 + a.nCmdTabs(); i > max {
		i = max
	}
	old := a.active
	a.active = i
	a.frame.SetActive(i)
	switch b := a.builtinOf(i); b {
	case gpuTab:
		a.frame.SetTitle(a.titleFor(gpuTitle))
		a.pages.SwitchToPage(gpuPage)
	case ioTab:
		a.frame.SetTitle(a.titleFor(ioTitle))
		a.pages.SwitchToPage(ioPage)
	case netTab:
		a.frame.SetTitle(a.titleFor(netTitle))
		a.pages.SwitchToPage(netPage)
	case cpuTab:
		a.frame.SetTitle(a.titleFor(cpuTitle))
		a.pages.SwitchToPage(cpuPage)
	case memTab:
		a.frame.SetTitle(a.titleFor(memTitle))
		a.pages.SwitchToPage(memPage)
	default:
		pi := i - a.nbuiltin()
		remote, li := a.cmdGroup(pi)
		if remote {
			// 远程命令 Tab: 终端视图经 §3.12 通道呈现(语义同 Web)。
			nm := a.scopeCmdName(li)
			if v := a.ensureScopeTerm(li); v != nil {
				a.pages.AddPage(rpanePage(li), v, true, false)
			}
			a.frame.SetTitle(" " + nm + " ")
			a.pages.SwitchToPage(rpanePage(li))
			break
		}
		// 本地 pane Tab(本机作用域, 或远程作用域的本地组)。
		if li >= 0 && li < len(a.panes) {
			a.frame.SetTitle(" " + a.panes[li].Name + " ")
			a.pages.SwitchToPage(panePage(li))
		}
	}
	// 跨页到达 io 页: 粘滞轴整体清零从初始值重算(PRD io-curve-mode §3.3; U10),
	// 曲线模式保持记忆不回默认(§3.5; U9)。点当前 Tab 原地刷新(old==i)不算切页。
	if a.builtinOf(i) == ioTab && old != i {
		a.io.PageEnter()
	}
	// 不需要手动 Draw: tview 在输入捕获/鼠标捕获返回后会自动重绘。
	// (Application.Draw() 内部是 QueueUpdate, 在事件循环上调用会自我死锁)
}

// activePane 返回当前命令页序号; 不在命令页返回 -1。
func (a *App) activePane() int {
	if a.active >= a.nbuiltin() {
		return a.active - a.nbuiltin()
	}
	return -1
}

// nCmdTabs 当前作用域的命令 Tab 数: 本机=本地 pane 数;
// 远程作用域=远程命令 Tab + 本地 pane Tab 并存(本地 Tab 远程时仍可达)。
func (a *App) nCmdTabs() int {
	if a.scope != nil {
		return len(a.scopeCmds) + len(a.panes)
	}
	return len(a.panes)
}

// cmdGroup 把命令 Tab 位置 pi 映射成 (是否远程, 组内下标):
// 远程作用域前 len(scopeCmds) 个是远程命令 Tab, 其后是本地 pane Tab。
func (a *App) cmdGroup(pi int) (bool, int) {
	if a.scope != nil {
		if pi < len(a.scopeCmds) {
			return true, pi
		}
		return false, pi - len(a.scopeCmds)
	}
	return false, pi
}

// togglePause 空格切换监视数据刷新的暂停/恢复。采样循环保留运行(差分不断档),
// 只是暂停期间不向 UI 应用快照, 恢复后曲线立刻续上最新历史。
// Tab 行右端显示状态提示。命令页不受影响(空格已转发给子进程)。
func (a *App) togglePause() {
	a.paused = !a.paused
	if a.paused {
		a.frame.SetStatus(i18n.T("common.paused"))
	} else {
		a.frame.SetStatus("")
	}
}

// cycle 切换 Tab, 到头/到尾自动回绕。
func (a *App) cycle(d int) {
	n := a.nbuiltin() + a.nCmdTabs()
	if n < 2 {
		return
	}
	a.SelectTab(((a.active+d)%n + n) % n)
}

// --- 输入路由 ---------------------------------------------------------

// onKey 全局按键路由（tview 输入捕获）。
func (a *App) onKey(e *tcell.EventKey) *tcell.EventKey {
	if e == nil {
		return nil
	}
	// 添加主机弹层打开时: Esc 关闭, 其余键交焦到 InputField。
	if a.addModal != nil {
		if e.Key() == tcell.KeyEscape {
			a.closeAdd()
			return nil
		}
		return e
	}
	if a.leader {
		a.leader = false
		return a.leaderKey(e)
	}
	// 主机管理界面(全屏弹层): 按键由 mgmtKey 处理。
	if a.mgmt != nil {
		a.mgmtKey(e)
		return nil
	}
	// 提示框(离线弹框/回退提示): Enter/Esc 关闭。
	if a.notice != nil {
		if e.Key() == tcell.KeyEscape || e.Key() == tcell.KeyEnter {
			a.closeNotice()
		}
		return nil
	}
	switch e.Key() {
	case tcell.KeyCtrlC:
		a.tv.Stop()
	case tcell.KeyCtrlB:
		a.leader = true
	case tcell.KeyTab, tcell.KeyRight:
		a.cycle(1)
	case tcell.KeyBacktab, tcell.KeyLeft:
		a.cycle(-1)
	case tcell.KeyPgUp:
		a.scrollPane(-a.paneInnerH() / 2)
	case tcell.KeyPgDn:
		a.scrollPane(a.paneInnerH() / 2)
	case tcell.KeyUp:
		switch {
		case a.builtinOf(a.active) == gpuTab:
			a.gpu.MoveSel(-1)
		case a.builtinOf(a.active) == ioTab:
			a.io.MoveSel(-1)
		case a.builtinOf(a.active) == netTab:
			a.net.MoveSel(-1)
		case a.activePane() >= 0:
			a.forward(e)
		}
	case tcell.KeyDown:
		switch {
		case a.builtinOf(a.active) == gpuTab:
			a.gpu.MoveSel(1)
		case a.builtinOf(a.active) == ioTab:
			a.io.MoveSel(1)
		case a.builtinOf(a.active) == netTab:
			a.net.MoveSel(1)
		case a.activePane() >= 0:
			a.forward(e)
		}
	case tcell.KeyHome:
		if a.activePane() >= 0 {
			a.scrollPane(-(1 << 20))
		}
	case tcell.KeyEnd:
		if a.activePane() >= 0 {
			a.scrollPane(0)
		}
	case tcell.KeyRune:
		r := e.Rune()
		if a.active < a.nbuiltin() { // 内置监视页
			switch {
			case r == ' ':
				a.togglePause()
			case r == 'v' && a.builtinOf(a.active) == ioTab:
				a.io.CycleCurve() // io 页曲线三态轮换(PRD io-curve-mode §3.1; U7)
			case a.active == 0 && (r == 'q' || r == 'Q'):
				a.tv.Stop()
			}
		} else { // 命令页: 空格等普通字符照常送子进程
			a.forward(e)
		}
	default: // 其余特殊键（F1 等）透传给子进程
		if a.activePane() >= 0 {
			a.forward(e)
		}
	}
	return nil
}

// leaderKey 处理 ^B 前缀之后的按键。
func (a *App) leaderKey(e *tcell.EventKey) *tcell.EventKey {
	if e.Key() == tcell.KeyRune {
		switch e.Rune() {
		case 'n':
			a.cycle(1)
			return nil
		case 'p':
			a.cycle(-1)
			return nil
		case 'q', 'Q':
			a.tv.Stop()
			return nil
		case 'c', 'C':
			a.sendPane([]byte{3}) // 向子进程发 Ctrl-C
			return nil
		case 'h', 'H':
			// ^B h 主机管理入口(PRD §3.5 v1.2):
			//   有远程主机 → 打开主机管理界面(全屏弹层);
			//   无远程主机 + 内置页 → 打开i18n.T("host.add.title")弹层(从零可用);
			//   无远程主机 + 命令页 → 不拦截, 落下去照旧透传 PTY。
			if len(a.hosts) > 0 {
				a.openMgmt()
				return nil
			}
			if a.active < a.nbuiltin() {
				a.openAdd()
				return nil
			}
		case '0':
			a.SelectTab(0)
			return nil
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			a.SelectTab(int(e.Rune() - '1' + 1))
			return nil
		}
	}
	if a.activePane() >= 0 { // ^B + 方向键/回车/Tab… → 转发
		a.forward(e)
	}
	return nil
}

func (a *App) forward(e *tcell.EventKey) {
	if b := KeyBytes(e); len(b) > 0 {
		a.sendPane(b)
	}
}

func (a *App) sendPane(b []byte) {
	if pi := a.activePane(); pi >= 0 {
		remote, li := a.cmdGroup(pi)
		if remote {
			if v := a.scopeTerms[li]; v != nil {
				v.SendInput(b)
			}
			return
		}
		if li >= 0 && li < len(a.panes) {
			a.panes[li].SendInput(b)
		}
	}
}

func (a *App) scrollPane(delta int) {
	if pi := a.activePane(); pi >= 0 {
		remote, li := a.cmdGroup(pi)
		if remote {
			if v := a.scopeTerms[li]; v != nil {
				v.ScrollBy(delta, a.paneInnerH())
			}
			return
		}
		if li >= 0 && li < len(a.panes) {
			a.panes[li].ScrollBy(delta, a.paneInnerH())
		}
	}
}

// scopeCmdName 远程作用域第 pi 个命令 Tab 名(退出加后缀, GWT-R6 状态同显)。
func (a *App) scopeCmdName(pi int) string {
	if pi >= 0 && pi < len(a.scopeCmds) {
		if a.scopeCmds[pi].Exited {
			return a.scopeCmds[pi].Name + i18n.T("term.tab.exited")
		}
		return a.scopeCmds[pi].Name
	}
	return "cmd"
}

// --- 鼠标 -------------------------------------------------------------

// onMouse 处理 Tab 点击、io/net 页选行与命令页鼠标分发。
// 命令页: 托管子程序自己请求了鼠标上报(?1000/?1002/?1003, 由仿真层记录)时,
// 把事件按 xterm 编码透传给它(vim/htop/tview 类程序自己处理滚轮与点击);
// 未请求鼠标的(纯日志程序)滚轮仍由 decktop 本地回滚——即 tmux 的分流语义。
func (a *App) onMouse(e *tcell.EventMouse, action tview.MouseAction) (*tcell.EventMouse, tview.MouseAction) {
	if e == nil {
		return nil, action
	}
	if pi := a.activePane(); pi >= 0 {
		if remote, li := a.cmdGroup(pi); !remote && li >= 0 && li < len(a.panes) {
			level, sgr := a.panes[li].Mouse()
			bx, by, bw, bh := a.frame.BodyRect()
			if b := mouseBytes(e, action, bx, by, bw, bh, level, sgr); len(b) > 0 {
				a.panes[li].SendInput(b)
				return nil, tview.MouseConsumed
			}
		}
	}
	// 添加主机弹层打开时吃掉鼠标(避免误点 Tab)。
	if a.addModal != nil {
		return nil, tview.MouseConsumed
	}
	switch action {
	case tview.MouseLeftClick:
		// 主机管理界面(全屏弹层): 单击选行, 400ms 内双击选定(tcell 无原生双击, 自行判)。
		if a.mgmt != nil {
			if i := a.mgmt.pg.HitRow(e.Position()); i >= 0 {
				now := time.Now()
				if a.lastHostClick == i && now.Sub(a.lastHostClickT) < 400*time.Millisecond {
					a.lastHostClick = -1
					a.mgmtEnter(i)
				} else {
					a.mgmt.pg.Select(i)
					a.lastHostClick, a.lastHostClickT = i, now
				}
			}
			return nil, tview.MouseConsumed
		}
		if a.addModal != nil {
			return nil, tview.MouseConsumed
		}
		if i := a.frame.Hit(e.Position()); i >= 0 {
			a.SelectTab(i)
			return nil, tview.MouseConsumed
		}
		if a.builtinOf(a.active) == gpuTab {
			if i := a.gpu.HitRow(e.Position()); i >= 0 {
				a.gpu.Select(i)
				return nil, tview.MouseConsumed
			}
		}
		if a.builtinOf(a.active) == ioTab {
			if i := a.io.HitRow(e.Position()); i >= 0 {
				a.io.Select(i)
				return nil, tview.MouseConsumed
			}
		}
		if a.builtinOf(a.active) == netTab {
			if i := a.net.HitRow(e.Position()); i >= 0 {
				a.net.Select(i)
				return nil, tview.MouseConsumed
			}
		}
	case tview.MouseScrollUp:
		if a.activePane() >= 0 {
			a.scrollPane(-3)
			return nil, tview.MouseConsumed
		}
	case tview.MouseScrollDown:
		if a.activePane() >= 0 {
			a.scrollPane(3)
			return nil, tview.MouseConsumed
		}
	}
	return e, action
}

// --- 远程主机: 主机管理/作用域/添加/删除(remote-web PRD §3.5 v1.2) ---------

// titleFor 远程作用域时给页标题挂主机后缀(· name ●/◌)。baseTitle 记住基名供刷新复用。
func (a *App) titleFor(base string) string {
	a.baseTitle = base
	if a.scope != nil {
		return strings.TrimRight(base, " ") + a.scope.hostTag
	}
	return base
}

// refreshHostTag 每 150ms 刷新作用域标题的状态图标与离线秒数。
func (a *App) refreshHostTag() {
	d := a.scope
	if d == nil {
		return
	}
	st, offS, _, _ := d.c.Status()
	icon := "●"
	switch st {
	case remote.StOffline:
		icon = fmt.Sprintf(i18n.T("host.status.expired"), offS)
	case remote.StConnecting:
		icon = "…"
	case remote.StAuth:
		icon = i18n.T("host.status.authfail")
	case remote.StProto:
		icon = i18n.T("host.status.proto")
	}
	tag := " · " + d.c.Host.Name + " " + icon
	if tag != d.hostTag {
		d.hostTag = tag
		a.frame.SetTitle(a.titleFor(a.baseTitle))
	}
}

// 总览页行位: 0=表头, 1=本机, ≥2=远程主机(a.hosts[row-2])。
const (
	hostsHeaderRow   = 0
	hostsLocalRow    = 1
	hostsFirstRemote = 2
)

// hostRows 总览页行内容(每帧现编; PRD §3.5 + 已批 demo 表列):
// 表头 + 本机行 + 每远程主机一行(主机/系统/地址/状态/CPU/MEM/磁盘/网络↓↑/GPU)。
// 列随可见宽度降级(>=110 全列; >=78 去地址/系统/磁盘/GPU; 更窄只留主机/状态/CPU/MEM)。
// 无数据/离线/鉴权失败 → 指标 – 且离线行置灰(红线1)。
func (a *App) hostRows(w int) []HostLine {
	type hrow struct {
		icon, name, sys, addr, status string
		cpu, mem, disk, net, gpu      string
		dim                           bool
	}
	hn, _ := os.Hostname()
	lr := hrow{icon: "●", name: hn, sys: runtime.GOOS, addr: i18n.T("sys.scope.local"), status: i18n.T("host.status.online"),
		cpu: "–", mem: "–", disk: "–", net: "–", gpu: "–"}
	if a.lCPU.Ready {
		lr.cpu = fmt.Sprintf("%.0f%%", a.lCPU.Usage)
	}
	if a.lMem.Ready {
		lr.mem = fmt.Sprintf("%.0f%%", a.lMem.UsedPct)
	}
	if a.lIO.HasData() {
		best := 0.0
		for _, d := range a.lIO.Disks {
			if d.BusyPct > best {
				best = d.BusyPct
			}
		}
		lr.disk = fmt.Sprintf("%.0f%%", best)
	}
	if a.lNet.HasData() {
		var rd, tu float64
		up := false
		for _, i := range a.lNet.Ifaces {
			if i.Down {
				continue
			}
			up = true
			rd += i.RBps
			tu += i.TBps
		}
		if up {
			lr.net = compactRate(rd) + "/" + compactRate(tu)
		}
	}
	if a.snap.HasData() {
		st := a.snap.States[0]
		lr.gpu = fmt.Sprintf("%.0f%%", st.Util)
		if !mathNaN(st.Power) {
			lr.gpu += fmt.Sprintf(" %.0fW", st.Power)
		}
	}
	rows := []hrow{lr}
	for _, c := range a.hosts {
		st, offS, _, _ := c.Status()
		cd := c.Card()
		r := hrow{icon: "●", name: c.Host.Name, addr: c.Host.Addr, dim: st == remote.StOffline,
			cpu: "–", mem: "–", disk: "–", net: "–", gpu: "–"}
		switch st {
		case remote.StLive:
			r.status = i18n.T("host.status.online")
			if cd.Has {
				r.sys = cd.OS
				r.cpu = fmt.Sprintf("%.0f%%", cd.CPU)
				r.mem = fmt.Sprintf("%.0f%%", cd.Mem)
				if cd.HasDisk {
					r.disk = fmt.Sprintf("%.0f%%", cd.Disk)
				}
				if cd.HasNet {
					r.net = compactRate(cd.NetD) + "/" + compactRate(cd.NetU)
				}
				if cd.HasGPU {
					r.gpu = fmt.Sprintf("%.0f%%", cd.GPU)
					if !mathNaN(cd.GPUPow) {
						r.gpu += fmt.Sprintf(" %.0fW", cd.GPUPow)
					}
				}
			}
		case remote.StOffline:
			if cd.Has {
				r.sys = cd.OS
			}
			if cd.WinSec > 0 && offS > cd.WinSec {
				r.status = i18n.T("host.status.snapstale")
			} else if offS >= 120 {
				r.status = fmt.Sprintf(i18n.T("host.status.offline.m"), offS/60)
			} else {
				r.status = fmt.Sprintf(i18n.T("host.status.offline.s"), offS)
			}
		case remote.StConnecting:
			r.status = i18n.T("host.status.connecting")
		case remote.StAuth:
			r.status = i18n.T("host.status.authfail")
		case remote.StProto:
			r.status = i18n.T("host.status.proto")
		default:
			r.status = "?"
		}
		if cd.Has && r.sys == "" {
			r.sys = cd.OS
		}
		rows = append(rows, r)
	}
	// 列宽(全列版)
	const cIcon, cName, cSys, cAddr, cSt, cNum, cNet = 1, 14, 7, 24, 13, 5, 13
	lines := make([]HostLine, 0, len(rows)+1)
	full := func(r hrow, hdr bool) string {
		if hdr {
			return padRight(" ", cIcon) + " " + padRight(i18n.T("host.table.host"), cName) + " " + padRight(i18n.T("host.table.sys"), cSys) + " " +
				padRight(i18n.T("host.table.addr"), cAddr) + " " + padRight(i18n.T("host.table.status"), cSt) + " " +
				padLeft("CPU", cNum) + " " + padLeft("MEM", cNum) + " " + padLeft(i18n.T("host.table.disk"), cNum) + " " +
				padRight(i18n.T("host.table.net"), cNet) + " " + "GPU"
		}
		return padRight(r.icon, cIcon) + " " + padRight(r.name, cName) + " " + padRight(r.sys, cSys) + " " +
			padRight(r.addr, cAddr) + " " + padRight(r.status, cSt) + " " +
			padLeft(r.cpu, cNum) + " " + padLeft(r.mem, cNum) + " " + padLeft(r.disk, cNum) + " " +
			padRight(r.net, cNet) + " " + r.gpu
	}
	mid := func(r hrow, hdr bool) string {
		if hdr {
			return padRight(" ", cIcon) + " " + padRight(i18n.T("host.table.host"), cName) + " " + padRight(i18n.T("host.table.status"), cSt) + " " +
				padLeft("CPU", cNum) + " " + padLeft("MEM", cNum) + " " + padLeft(i18n.T("host.table.disk"), cNum) + " " + i18n.T("host.table.net")
		}
		return padRight(r.icon, cIcon) + " " + padRight(r.name, cName) + " " + padRight(r.status, cSt) + " " +
			padLeft(r.cpu, cNum) + " " + padLeft(r.mem, cNum) + " " + padLeft(r.disk, cNum) + " " + r.net
	}
	narrow := func(r hrow, hdr bool) string {
		if hdr {
			return padRight(" ", cIcon) + " " + padRight(i18n.T("host.table.host"), cName) + " " + padRight(i18n.T("host.table.status"), cSt) + " " +
				padLeft("CPU", cNum) + " " + padLeft("MEM", cNum)
		}
		return padRight(r.icon, cIcon) + " " + padRight(r.name, cName) + " " + padRight(r.status, cSt) + " " +
			padLeft(r.cpu, cNum) + " " + padLeft(r.mem, cNum)
	}
	fmtRow := func(r hrow, hdr bool) string {
		switch {
		case w >= 112:
			return full(r, hdr)
		case w >= 78:
			return mid(r, hdr)
		default:
			return narrow(r, hdr)
		}
	}
	lines = append(lines, HostLine{Text: fmtRow(hrow{}, true), Dim: true})
	for _, r := range rows {
		lines = append(lines, HostLine{Text: fmtRow(r, false), Dim: r.dim})
	}
	return lines
}

// compactRate 把 B/s 压成表内短格式(K/M/B)。
func compactRate(bps float64) string {
	switch {
	case bps >= 1024*1024:
		return fmt.Sprintf("%.1fM", bps/1048576)
	case bps >= 1024:
		return fmt.Sprintf("%.0fK", bps/1024)
	}
	return fmt.Sprintf("%.0fB", bps)
}

// mathNaN 判 NaN(不引 math 包名冲突, 仅供本文件)。
func mathNaN(v float64) bool { return v != v }

// setScopeRemote 切到远程主机作用域(v1.2 §3.5): 页面实例换成该主机的,
// 系统栏+全部页取自该机; 命令 Tab 组随之替换为该机命令 Tab。
func (a *App) setScopeRemote(c *remote.Client) {
	if c == nil {
		return
	}
	if a.scope != nil {
		a.closeScope()
	}
	d := &remoteScope{
		c: c, stop: make(chan struct{}),
		gpu: NewGpuPage(a.cfg), io: NewIOPage(a.cfg), net: NewNetPage(a.cfg),
		cpu: NewCPUPage(), mem: NewMemPage(),
		prevGPU: a.gpu, prevIO: a.io, prevNet: a.net, prevCPU: a.cpu, prevMem: a.mem,
		hostTag: " · " + c.Host.Name + " …",
	}
	a.gpu, a.io, a.net, a.cpu, a.mem = d.gpu, d.io, d.net, d.cpu, d.mem
	a.pages.AddPage(gpuPage, d.gpu, true, false)
	a.pages.AddPage(ioPage, d.io, true, false)
	a.pages.AddPage(netPage, d.net, true, false)
	a.pages.AddPage(cpuPage, d.cpu, true, false)
	a.pages.AddPage(memPage, d.mem, true, false)
	a.scope = d
	a.feedRemote(d)
	// 系统栏: 居中 decktop 版本 ● 远程地址 + 右侧 ^B h 提示(不再重复主机名)。
	a.header.SetScope(scopeTitle(hostAddrLabel(c.Host.Addr)), i18n.T("sys.scope.hint"))
	a.loadScopeCmds(c) // 远程命令 Tab(经 /api/v1/commands, 异步)
	a.rebuildTabs()
	a.SelectTab(a.active) // 留在原内置页位置
}

// hostAddrLabel 取地址的 host:port 部分(去 scheme)作作用域栏标签。
func hostAddrLabel(addr string) string {
	if i := strings.Index(addr, "://"); i >= 0 {
		return addr[i+3:]
	}
	return addr
}

// closeScope 停当前作用域馈送(不还原页面实例; setScopeLocal/setScopeRemote 内部用)。
func (a *App) closeScope() {
	d := a.scope
	if d == nil {
		return
	}
	close(d.stop)
	d.wg.Wait()
	a.scope = nil
}

// setScopeLocal 切回本机作用域: 换回本地页面实例, 命令 Tab 组=本机 PTY。
func (a *App) setScopeLocal() {
	d := a.scope
	if d == nil {
		return
	}
	a.closeScope()
	a.gpu, a.io, a.net, a.cpu, a.mem = d.prevGPU, d.prevIO, d.prevNet, d.prevCPU, d.prevMem
	a.pages.AddPage(gpuPage, d.prevGPU, true, false)
	a.pages.AddPage(ioPage, d.prevIO, true, false)
	a.pages.AddPage(netPage, d.prevNet, true, false)
	a.pages.AddPage(cpuPage, d.prevCPU, true, false)
	a.pages.AddPage(memPage, d.prevMem, true, false)
	// 命令页也换回本机 PaneView(远程作用域期间 pane-N 页被 RemoteTermView 占用)。
	for i := range a.panes {
		if i < len(a.pvs) {
			a.pages.AddPage(panePage(i), a.pvs[i], true, false)
		}
	}
	for i := range a.scopeTerms {
		a.scopeTerms[i].Close()
	}
	a.scopeTerms = nil
	a.scopeCmds = nil
	a.header.SetScope(scopeTitle(i18n.T("sys.scope.local")), i18n.T("sys.scope.hint"))
	a.rebuildTabs()
	a.SelectTab(a.active)
}

// feedRemote 订阅该主机帧流喂给其专属页面实例; 重连事件→io 粘滞轴清零(§3.4)。
func (a *App) feedRemote(d *remoteScope) {
	ch, unsub := d.c.Subscribe()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer unsub()
		for {
			select {
			case <-d.stop:
				return
			case <-d.c.Resets():
				a.uiDraw(func() {
					if !a.paused {
						d.io.PageEnter() // 重连=新上下文, 粘滞轴清零
					}
				})
			case f, ok := <-ch:
				if !ok {
					return
				}
				_ = f // 帧内容经 Snapshots() 现取(与广播同一序列环)
				cp, mm, dd, nn, gg, okk := d.c.Snapshots()
				if !okk {
					continue
				}
				a.uiDraw(func() {
					if a.paused {
						return
					}
					d.gpu.SetSnapshot(gg)
					// 头部聚合同步远程帧(与本机作用域对称): 聚合值=远程卡表推导值。
					a.header.SetGPU(gg)
					// 系统行(CPU/MEM/DISK/NET)也喂远程帧: 本机采样循环常驻,
					// 不喂则远程作用域头部显本机值、页面显远程值 → 自相矛盾(用户实测)。
					a.header.SetCPU(cp)
					a.header.SetMEM(mm)
					a.header.SetDisk(dd)
					a.header.SetNET(nn)
					if a.header.ContentHeight() != a.headerH {
						a.rebuildRoot()
					}
					d.io.SetSnapshot(dd)
					d.net.SetSnapshot(nn)
					d.cpu.SetSnapshot(cp)
					d.mem.SetSnapshot(mm)
				})
			}
		}
	}()
}

// hostAddModal 是添加主机弹层(地址+token 两输入框+提示行)。
type hostAddModal struct {
	box  *tview.Flex
	help *tview.TextView
	af   *tview.InputField
	tf   *tview.InputField
}

// openAdd 打开弹层并聚焦地址框; 弹层期间按键交焦到 InputField。
func (a *App) openAdd() {
	af := tview.NewInputField().SetLabel(i18n.T("host.add.addr")).SetFieldWidth(30)
	tf := tview.NewInputField().SetLabel(i18n.T("host.add.token")).SetFieldWidth(30).SetMaskCharacter(0x2A)
	help := tview.NewTextView().
		SetText(i18n.T("host.add.hint")).
		SetDynamicColors(true)
	// Enter 提交; Tab/Backtab 在两输入框间切换(Esc 由 onKey 拦)。
	af.SetDoneFunc(func(k tcell.Key) {
		switch k {
		case tcell.KeyTab, tcell.KeyBacktab:
			a.tv.SetFocus(tf)
		case tcell.KeyEnter:
			a.submitAdd(af, tf, help)
		}
	})
	tf.SetDoneFunc(func(k tcell.Key) {
		switch k {
		case tcell.KeyTab, tcell.KeyBacktab:
			a.tv.SetFocus(af)
		case tcell.KeyEnter:
			a.submitAdd(af, tf, help)
		}
	})
	box := tview.NewFlex().SetDirection(tview.FlexRow).
		AddItem(help, 1, 0, false).
		AddItem(af, 1, 0, true).
		AddItem(tf, 1, 0, false)
	a.addModal = &hostAddModal{box: box, help: help, af: af, tf: tf}
	// 全屏弹层: 直接把 root 换成表单。tview 的按键沿焦点链派发(root→…→InputField),
	// 往 pages 里叠页时焦点链进不去(InputField 收不到键), SetRoot 才能让输入框可用。
	a.tv.SetRoot(box, true)
}

// closeAdd 关闭弹层并还原焦点。
func (a *App) closeAdd() {
	if a.addModal == nil {
		return
	}
	a.addModal = nil
	a.tv.SetRoot(a.root(), true)
	a.tv.SetFocus(a.frame)
}

// submitAdd 校验可连(2s GET snapshot)+同址去重后入列并起连接循环。
func (a *App) submitAdd(af, tf *tview.InputField, help *tview.TextView) {
	addr := remote.NormalizeAddr(af.GetText())
	if addr == "" {
		help.SetText(i18n.T("host.err.empty"))
		return
	}
	tok := strings.TrimSpace(tf.GetText())
	hc := &http.Client{Timeout: 2 * time.Second}
	req, err := http.NewRequest("GET", addr+"/api/v1/snapshot", nil)
	if err != nil {
		help.SetText(i18n.T("host.err.invalid") + err.Error())
		return
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	resp, err := hc.Do(req)
	if err != nil {
		help.SetText(i18n.T("host.err.connect") + err.Error())
		return
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		help.SetText(i18n.T("host.err.auth"))
		return
	case 200:
	default:
		help.SetText(fmt.Sprintf(i18n.T("host.err.agent"), resp.StatusCode))
		return
	}
	for _, c := range a.hosts {
		if c.Host.Addr == addr {
			help.SetText(i18n.T("host.warn.exists"))
			a.closeAdd()
			return
		}
	}
	name := addr[strings.Index(addr, "://")+3:]
	if i := strings.IndexAny(name, "/:"); i >= 0 {
		name = name[:i]
	}
	c := remote.NewClient(remote.Host{Name: name, Addr: addr, Token: tok})
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go c.Run(ctx)
	a.hosts = append(a.hosts, c)
	a.closeAdd()
	a.rebuildTabs()
	a.persistHosts()
	// 添加成功 → 打开主机管理界面, 看到 本机+远程 两行, Enter 选定切作用域(§3.5 v1.2)。
	a.openMgmt()
}

// mgmtPage 返回主机管理界面的行页(弹层未开时返回 nil)。
func (a *App) mgmtPage() *HostsPage {
	if a.mgmt != nil {
		return a.mgmt.pg
	}
	return nil
}

// removeHostSel 删除管理界面选中远程主机(本机行无操作)。
func (a *App) removeHostSel() {
	pg := a.mgmtPage()
	if pg == nil {
		return
	}
	if len(pg.rows) == 0 {
		pg.SetLines(a.hostRows(a.paneInnerW())) // 未经 Draw 时先现编行(测试/首帧前)
	}
	row := pg.Selected()
	if row < hostsFirstRemote || row-hostsFirstRemote >= len(a.hosts) {
		return
	}
	c := a.hosts[row-hostsFirstRemote]
	if a.scope != nil && a.scope.c == c {
		a.setScopeLocal() // 删的是当前作用域主机 → 回本机
	}
	c.Close()
	idx := row - hostsFirstRemote
	a.hosts = append(a.hosts[:idx], a.hosts[idx+1:]...)
	a.rebuildTabs()
	a.persistHosts()
}

// retryHostSel 手动重试选中远程主机(r 键)。
func (a *App) retryHostSel() {
	pg := a.mgmtPage()
	if pg == nil {
		return
	}
	if len(pg.rows) == 0 {
		pg.SetLines(a.hostRows(a.paneInnerW()))
	}
	row := pg.Selected()
	if row >= hostsFirstRemote && row-hostsFirstRemote < len(a.hosts) {
		a.hosts[row-hostsFirstRemote].Retry()
	}
}

// SetHostsSaver 注入宿主机主机列表持久化钩子(main 传 config.SaveHosts; 单测可不设)。
func (a *App) SetHostsSaver(fn func([]config.Host) error) { a.saveHosts = fn }

// SetStartupHostsPage 让 Run() 启动后直接进主机作用域(--connect, PRD §3.11)。
func (a *App) SetStartupHostsPage() { a.startupHostsPage = true }

// SetStartupScope --connect 目标地址(host:port): Run() 探测该主机活络后切到其完整视图;
// 连不上/鉴权失败不阻塞启动, 回退本机作用域并显式提示(§3.11 v1.2)。
func (a *App) SetStartupScope(addr string) { a.startupScope = addr }

// applyStartupHostsPage 在 Run() 建好 root 后执行启动动作(无作用域需求时静默跳过)。
func (a *App) applyStartupHostsPage() {
	if !a.startupHostsPage {
		return
	}
	if a.startupScope == "" {
		if len(a.hosts) > 0 {
			a.openMgmt() // 旧行为兜底: 直接开主机管理
		}
		return
	}
	// 探测目标机: ≤2.5s 内活络 → 切作用域; 否则回退本机 + 显式提示。
	go a.probeStartupScope()
}

// probeStartupScope 轮询 --connect 目标客户端状态; 活络切作用域, 超时显式提示回退。
func (a *App) probeStartupScope() {
	target := hostPortOf(a.startupScope)
	var c *remote.Client
	for _, h := range a.hosts {
		if hostPortOf(h.Host.Addr) == target {
			c = h
			break
		}
	}
	if c == nil {
		return
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		st, _, _, _ := c.Status()
		if st == remote.StLive {
			a.uiDraw(func() { a.setScopeRemote(c) })
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	// 连不上/鉴权失败: 回退本机作用域(本就是本机), 显式提示。
	a.uiDraw(func() {
		a.showNotice(fmt.Sprintf(i18n.T("host.connect.failed"), a.startupScope))
	})
}

// uiDraw 把 UI 动作排队到主循环; 测试钩子 uiQueue 非 nil 时直调。
func (a *App) uiDraw(f func()) {
	if a.uiQueue != nil {
		a.uiQueue(f)
		return
	}
	if a.tv != nil {
		a.tv.QueueUpdateDraw(f)
		return
	}
	f()
}

// hostPortOf 取地址 host:port 部分(去 scheme), 供 --connect 同址比较。
func hostPortOf(addr string) string {
	if i := strings.Index(addr, "://"); i >= 0 {
		return addr[i+3:]
	}
	return addr
}

// persistHosts 把当前远程主机列表写回磁盘(添加/删除后调); 失败只提示不打断。
// token 只进配置文件(0600), 不上屏/不进日志。
func (a *App) persistHosts() {
	if a.saveHosts == nil {
		return
	}
	hs := make([]config.Host, 0, len(a.hosts))
	for _, c := range a.hosts {
		hs = append(hs, config.Host{Name: c.Host.Name, Addr: c.Host.Addr, Token: c.Host.Token})
	}
	if err := a.saveHosts(hs); err != nil {
		if pg := a.mgmtPage(); pg != nil {
			pg.HelpCustom = i18n.T("host.save.failed") + err.Error()
		}
		return
	}
	if pg := a.mgmtPage(); pg != nil {
		pg.HelpCustom = ""
	}
}

// rebuildTabs 重建 TabFrame 命令 Tab 组(v1.2: 内置页 + 当前作用域主机的命令 Tab;
// 本机作用域=本机 PTY Tab, 远程作用域=该机命令 Tab, 无 hosts Tab)。
func (a *App) rebuildTabs() {
	var names []string
	if a.hasGPU {
		names = []string{"gpu", "cpu", "mem", "io", "net"}
	} else {
		names = []string{"cpu", "mem", "io", "net", "gpu"}
	}
	if a.scope != nil {
		for _, c := range a.scopeCmds {
			names = append(names, c.Name)
		}
		// 本地命令 Tab 并存于远程命令之后(远程时仍可切回本地命令)。
		for _, p := range a.panes {
			names = append(names, p.Name)
		}
	} else {
		for _, p := range a.panes {
			names = append(names, p.Name)
		}
	}
	// 原地更新 Tab 列表(不换 TabFrame 对象): root Flex 挂的是同一个 a.frame,
	// 换新对象会让 Tab 行/鼠标命中仍指向旧 frame。
	a.frame.SetNames(names)
	if a.active >= len(names) {
		a.active = len(names) - 1
	}
	a.SelectTab(a.active)
}
