package ui

import (
	"strings"
	"testing"

	"github.com/gdamore/tcell/v2"

	"decktop/internal/command"
	"decktop/internal/config"
)

func TestTabOrder(t *testing.T) {
	// 有 GPU: gpu, cpu, mem, io, net(资源页相邻)。
	a := newAppFor(config.Default(), nil, true)
	if got := strings.Join(a.frame.names, ","); got != "gpu,cpu,mem,io,net" {
		t.Fatalf("有 GPU Tab 顺序应 gpu,cpu,mem,io,net, got %q", got)
	}
	if a.active != gpuTab || a.frame.Title() != gpuTitle {
		t.Errorf("初始应停在 gpu 页, active=%d title=%q", a.active, a.frame.Title())
	}
}

func TestNoGPUMovesTabToEnd(t *testing.T) {
	// 无 nvidia-smi: gpu Tab 不隐藏, 移到 net 后面; 首屏落在 cpu。
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, false)
	if got := strings.Join(a.frame.names, ","); got != "cpu,mem,io,net,gpu,a" {
		t.Fatalf("无 GPU Tab 顺序应 cpu,mem,io,net,gpu,a, got %q", got)
	}
	if a.active != 0 || a.frame.Title() != cpuTitle {
		t.Fatalf("无 GPU 应首停 cpu 页, active=%d title=%q", a.active, a.frame.Title())
	}
	// gpu 在末位(内置第 5 个, 位置 4)
	a.SelectTab(4)
	if a.frame.Title() != gpuTitle {
		t.Errorf("末位应是 gpu 页, got %q", a.frame.Title())
	}
	a.SelectTab(5) // 命令页
	if pi := a.activePane(); pi != 0 {
		t.Errorf("命令页位置映射应 0, got %d", pi)
	}
}

func TestCycleWrapAround(t *testing.T) {
	panes := []*command.Pane{
		command.New("a", "true", 10),
		command.New("b", "true", 10),
	} // Tab 总数 = gpu + cpu + mem + io + net + 2 panes = 7
	a := newAppFor(config.Default(), panes, true)

	if got := a.active; got != 0 {
		t.Fatalf("初始应停在第一个 Tab, got %d", got)
	}
	a.cycle(1)
	a.cycle(1)
	if a.active != memTab {
		t.Fatalf("两次 +1 应到 mem(Tab 2), got %d", a.active)
	}
	a.cycle(1)
	a.cycle(1) // 到 io(3) 再 net(4)? 否: 四次累计到 Tab 4
	if a.active != netTab {
		t.Fatalf("四次 +1 应到 net(Tab 4), got %d", a.active)
	}
	a.cycle(1)
	a.cycle(1) // 经两个命令页到末尾(Tab 6)
	if a.active != lastBuiltin+2 {
		t.Fatalf("应到末页 Tab 6, got %d", a.active)
	}
	a.cycle(1) // 末尾右移 → 回绕
	if a.active != 0 {
		t.Fatalf("末尾右移应回绕到 0, got %d", a.active)
	}
	a.cycle(-1) // 第一个左移 → 回绕到最后一个
	if a.active != lastBuiltin+2 {
		t.Fatalf("首位左移应回绕到 6, got %d", a.active)
	}
}

func TestUpDownNoopOnCPUMemPages(t *testing.T) {
	// PRD: cpu/mem 页无选中对象, ↑↓ 既不选行也不转发命令
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)
	for _, tab := range []int{cpuTab, memTab} {
		a.SelectTab(tab)
		if got := a.onKey(tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone)); got != nil {
			t.Errorf("tab %d: ↑ 应被吞掉, got 事件外泄", tab)
		}
		a.onKey(tcell.NewEventKey(tcell.KeyDown, 0, tcell.ModNone))
		if a.active != tab {
			t.Errorf("tab %d: ↑↓ 后页签不应变, got %d", tab, a.active)
		}
	}
	// 命令页上 ↑↓ 仍应转发(回归): 事件也被吞(写进 PTY), 但页不变
	a.SelectTab(lastBuiltin + 1)
	if got := a.onKey(tcell.NewEventKey(tcell.KeyUp, 0, tcell.ModNone)); got != nil {
		t.Errorf("命令页 ↑ 应被转发吞掉, got 事件外泄")
	}
}

func TestSelectBuiltinTitles(t *testing.T) {
	a := newAppFor(config.Default(), nil, true) // gpu + cpu + mem + io + net 五内置页
	if got := a.frame.Title(); got != gpuTitle {
		t.Fatalf("初始标题应 %q, got %q", gpuTitle, got)
	}
	a.SelectTab(ioTab)
	if a.frame.Title() != ioTitle {
		t.Errorf("io 位置标题应 %q, got %q", ioTitle, a.frame.Title())
	}
	a.SelectTab(netTab)
	if a.frame.Title() != netTitle {
		t.Errorf("net 位置标题应 %q, got %q", netTitle, a.frame.Title())
	}
	a.SelectTab(9) // 无命令页时钳制到最后一个内置页
	if a.active != netTab {
		t.Errorf("越界应钳制到 net, got %d", a.active)
	}
}

func TestCycleNoPanesStillHasIO(t *testing.T) {
	a := newAppFor(config.Default(), nil, true) // 仍五个内置 Tab
	a.cycle(1)
	if a.active != cpuTab {
		t.Fatalf("无命令 Tab 时 +1 应到 cpu, got %d", a.active)
	}
	a.cycle(1)
	if a.active != memTab {
		t.Fatalf("再 +1 应到 mem, got %d", a.active)
	}
	a.cycle(1)
	if a.active != ioTab {
		t.Fatalf("再 +1 应到 io, got %d", a.active)
	}
	a.cycle(4) // 此刻在 io(3): (3+4)%5=2 → 回到 mem
	if a.active != memTab {
		t.Fatalf("5 页回绕 (3+4)%%5 应回 mem, got %d", a.active)
	}
}

// beforeDraw 必须每帧把 PTY 尺寸对齐到内容区：头部行数变化(GPU 快照到达,
// 概览行 1 行 → +每卡行)会压缩内容区, 但屏幕尺寸不变——旧实现
// 只在屏幕尺寸变化时 Resize, 命令页会永远比可见区高一行(错位+可回滚一行)。
func TestBeforeDrawSyncsPaneOnHeaderResize(t *testing.T) {
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)

	sim := tcell.NewSimulationScreen("")
	if err := sim.Init(); err != nil {
		t.Fatalf("仿真屏初始化失败: %v", err)
	}
	sim.SetSize(100, 40)

	a.headerH = 1 // 首帧: 头部 1 行(概览)
	a.beforeDraw(sim)
	if _, h := panes[0].Size(); h != a.paneInnerH() {
		t.Fatalf("首帧 PTY 高应 %d, got %d", a.paneInnerH(), h)
	}

	a.headerH = 3 // GPU 快照到达: 头部变 3 行(概览+2 卡), 屏幕尺寸不变
	a.beforeDraw(sim)
	want := 40 - (3 + 2) - 2 - 1
	if _, h := panes[0].Size(); h != want {
		t.Fatalf("头部变高后 PTY 高应 %d, got %d (多一行即用户可见的错位)", want, h)
	}
}

func TestSpaceTogglesPause(t *testing.T) {
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)

	// cpu 页: 空格暂停, Tab 行右端出状态, 事件被吞
	a.SelectTab(cpuTab)
	if got := a.onKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); got != nil {
		t.Errorf("cpu 页空格应被吞(暂停), got 事件外泄")
	}
	if !a.paused {
		t.Errorf("空格后应进入暂停")
	}
	a.onKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone))
	if a.paused {
		t.Errorf("再按空格应恢复刷新")
	}
	// 第一个 Tab(gpu 页)空格同样可暂停(恢复)
	a.paused = true
	a.SelectTab(gpuTab)
	a.onKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone))
	if a.paused {
		t.Errorf("gpu 页空格也应能恢复")
	}
	// 命令页: 空格转发给子进程, 不进暂停
	a.SelectTab(lastBuiltin + 1)
	if got := a.onKey(tcell.NewEventKey(tcell.KeyRune, ' ', tcell.ModNone)); got != nil {
		t.Errorf("命令页空格应被转发吞掉")
	}
	if a.paused {
		t.Errorf("命令页空格不应触发暂停")
	}
}

func TestVCurveRouting(t *testing.T) {
	// GWT-11(U7): v 只在 io 页拦截轮换; 其余内置页忽略、命令页透传 PTY。
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true) // 有 GPU: 0gpu,1cpu,2mem,3io,4net,5=命令页
	a.SelectTab(ioTab)
	a.onKey(tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if a.io.CurveMode() != 1 {
		t.Fatalf("io 页按 v 应轮换到读模式, got %d", a.io.CurveMode())
	}
	a.SelectTab(cpuTab)
	a.onKey(tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if a.io.CurveMode() != 1 {
		t.Errorf("cpu 页按 v 应无效, got %d", a.io.CurveMode())
	}
	a.SelectTab(a.nbuiltin()) // 命令页
	a.onKey(tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone))
	if a.io.CurveMode() != 1 {
		t.Errorf("命令页按 v 应透传子进程不改模式, got %d", a.io.CurveMode())
	}
}

func TestIOPageReentryResetsAxisKeepsMode(t *testing.T) {
	// GWT-6(跨页部分; U9+U10): 离开再回 io 页=模式记忆、粘滞轴清零;
	// 原地重点当前 Tab 不算切页(不重置)。
	panes := []*command.Pane{command.New("a", "true", 10)}
	a := newAppFor(config.Default(), panes, true)
	a.SelectTab(ioTab)
	a.onKey(tcell.NewEventKey(tcell.KeyRune, 'v', tcell.ModNone)) // → 读
	a.io.axisTop[1] = 999
	a.SelectTab(cpuTab)
	if a.io.axisTop[1] != 999 {
		t.Errorf("离开 io 页不当场重置(到达时重算), got %v", a.io.axisTop[1])
	}
	a.SelectTab(ioTab)
	if a.io.CurveMode() != 1 {
		t.Errorf("回到 io 页模式应保持读, got %d", a.io.CurveMode())
	}
	if a.io.axisTop[1] != 0 {
		t.Errorf("重新进页粘滞轴应清零重算(U10), got %v", a.io.axisTop[1])
	}
	a.io.axisTop[1] = 999
	a.SelectTab(ioTab) // 原地重点: 不算切页
	if a.io.axisTop[1] != 999 {
		t.Errorf("原地重选不应重置粘滞轴, got %v", a.io.axisTop[1])
	}
}
