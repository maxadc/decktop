// decktop — 终端驾驶舱: GPU / CPU / 内存 / 磁盘 / 网络监视 + 多命令 Tab 终端。
//
// decktop [flags] [命令...]
//
// 命令以 Tab 页形式托管在 PTY 中：输出实时滚动显示，按键写回其 stdin。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"decktop/internal/agent"
	agentweb "decktop/internal/agent/web"
	"decktop/internal/command"
	"decktop/internal/config"
	"decktop/internal/i18n"
	"decktop/internal/remote"
	"decktop/internal/ui"
)

// appVersion 由 build.sh 经 ldflags 注入(version.yml: vM.m.p); 裸 go build 时为 dev。
var appVersion = "dev"

// buildCommit/buildDate 由 build.sh 经 ldflags 注入; 无注入时 dev(-version 可见)。
var (
	buildCommit = "dev"
	buildDate   = "dev"
)

// printVersion 打印版本号+构建信息(v1.3 -version); main 调用后 exit 0。
func printVersion(out io.Writer) {
	fmt.Fprintf(out, "decktop %s commit %s date %s\n", appVersion, buildCommit, buildDate)
}

func main() {
	// flag 可在命令前后任意位置(parseCLI GNU 风格置换); `--` 之后全是命令。
	opts, args, err := parseCLI(os.Args[1:], os.Stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) { // -h/-help: usage 已打印
			return
		}
		fmt.Fprintf(os.Stderr, "decktop: %v\n", err)
		os.Exit(2)
	}
	if opts.version { // v1.3: 版本号+构建信息, exit 0(不读配置不起服务)
		printVersion(os.Stdout)
		return
	}

	i18n.SetLang(opts.lang) // UI 语言(zh/en; 启动定死, 不热切)
	cfgPath := config.ResolvePath(opts.cfgPath)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, i18n.T("main.cfgfail"), err)
		os.Exit(1)
	}
	if opts.interval > 0 {
		cfg.Interval.Duration = opts.interval
	}

	// --connect(PRD §3.11): 启动直连远程主机并入 hosts 段(同址幂等去重, 不覆盖已有 token),
	// TUI 直接切到主机总览页; 可与命令 Tab、--agent 组合。
	autoHosts := false
	if opts.connect != "" {
		changed, err := mergeConnectHost(&cfg, opts.connect, opts.token)
		if err != nil {
			fmt.Fprintf(os.Stderr, "decktop: %v\n", err)
			os.Exit(2)
		}
		autoHosts = true
		if changed {
			if err := config.SaveHosts(cfgPath, cfg.Hosts); err != nil {
				// 落盘失败只警告: 本次会话仍并入, TUI 照常可用。
				fmt.Fprintf(os.Stderr, i18n.T("main.warn.writeback"), cfgPath, err)
			}
		}
	}

	cmds := append([]config.Command{}, cfg.Commands...)
	for _, arg := range args {
		if name, cmd, ok := splitName(arg); ok {
			cmds = append(cmds, config.Command{Name: name, Cmd: cmd, MaxLines: 500})
		}
	}

	if opts.agent {
		cfg.Commands = cmds // --agent 且 TUI 并存时, 命令行给的控制台命令照常进 Tab
		runAgent(cfg, opts.listen, opts.token, cfgPath, opts.connect, opts.tui, autoHosts)
		return
	}

	panes := make([]*command.Pane, 0, len(cmds))
	for _, c := range cmds {
		panes = append(panes, command.New(c.Name, c.Cmd, c.MaxLines))
	}

	ui.AppVersion = appVersion // 作用域系统栏 "decktop <版本> ● 本机/远程地址" 用; 须在 NewApp 前(构造时读)
	app := ui.NewApp(cfg, panes)
	app.SetHostsSaver(func(hs []config.Host) error { return config.SaveHosts(cfgPath, hs) })
	if autoHosts {
		app.SetStartupHostsPage()
		app.SetStartupScope(opts.connect)
	}
	defer func() {
		for _, p := range panes {
			p.Stop()
		}
	}()
	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "decktop: %v\n", err)
		os.Exit(1)
	}
}

// hostPort 取地址的 host:port 部分(去 scheme), 供 --connect 同址比较(写法/scheme 差异不算异址)。
func hostPort(addr string) string {
	a := remote.NormalizeAddr(addr)
	if i := strings.Index(a, "://"); i >= 0 {
		a = a[i+3:]
	}
	return a
}

// mergeConnectHost 把 --connect 地址幂等并入 cfg.Hosts(PRD §3.11 v1.2):
// 同址(host:port 相同)已存在 → 以命令行输入为准更新该条目: addr 取规范化新值,
// -token 给出则更新 token, 未给保留原值; 不存在才新增(name 取地址主机部分)。
// 返回配置是否有变更(调用方决定是否落盘)。
func mergeConnectHost(cfg *config.Config, connect, token string) (bool, error) {
	addr := remote.NormalizeAddr(connect)
	if addr == "" {
		return false, fmt.Errorf(i18n.T("main.badaddr"), connect)
	}
	for i := range cfg.Hosts {
		if hostPort(cfg.Hosts[i].Addr) == hostPort(addr) {
			changed := false
			if cfg.Hosts[i].Addr != addr {
				cfg.Hosts[i].Addr = addr
				changed = true
			}
			if token != "" && cfg.Hosts[i].Token != token {
				cfg.Hosts[i].Token = token
				changed = true
			}
			return changed, nil
		}
	}
	name := addr[strings.Index(addr, "://")+3:]
	if i := strings.IndexAny(name, "/:"); i >= 0 {
		name = name[:i]
	}
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: name, Addr: addr, Token: token})
	return true, nil
}

// runAgent 启动被监控端服务(remote-web PRD §3.1/§3.9):
// 无 TTY → headless 阻塞; 有 TTY → 同进程并存跑 TUI(GWT-R1)。
// 监听失败(端口被占/非回环无 token)明确报错并非零退出, 不静默换端口。
func runAgent(cfg config.Config, listen, token, cfgPath, connect string, tui, autoHosts bool) {
	if listen == "" {
		listen = cfg.Agent.Listen
	}
	if token == "" {
		token = cfg.Agent.Token
	}
	src := agent.NewLocalSource(cfg.Interval.Duration, cfg.HistorySize)
	srv, err := agent.New(agent.Options{
		Listen:      listen,
		Token:       token,
		CORSOrigins: cfg.Agent.CORSOrigins,
	}, src, agentweb.FS())
	if err != nil {
		fmt.Fprintf(os.Stderr, "decktop: %v\n", err)
		os.Exit(1)
	}
	// 同步建立监听: 端口被占/非回环等错误立即明确报错并非零退出(GWT-R1)。
	lis, err := srv.Listen()
	if err != nil {
		fmt.Fprintf(os.Stderr, i18n.T("main.listenfail"), listen, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, i18n.T("main.listening"), appVersion, listen)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	go src.Run(ctx) // 驱动五个 Monitor 采集+广播

	go func() {
		if err := srv.Serve(lis); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(os.Stderr, i18n.T("main.agentexit"), err)
		}
	}()

	// 命令 Tab(F2 §3.12): agent 托管 PTY(浏览器 WS 可看/可交互); TUI 并存时共用同一批。
	panes := startPanes(cfg.Commands)
	srv.SetTerms(panes)

	// v1.3: --agent 默认 headless; 仅显式 -tui 且 stdout 是 TTY 才同进程并存 TUI
	// (headless 下 -tui 静默无效, 不报错)。
	if tui && isTTY(os.Stdout) {
		// 同进程并存: TUI 退出后收尾 agent。
		runTUI(cfg, cfgPath, autoHosts, connect, panes)
		shutdownAgent(srv)
		for _, p := range panes {
			p.Stop()
		}
		return
	}
	// headless: 阻塞到信号。
	<-ctx.Done()
	shutdownAgent(srv)
	for _, p := range panes {
		p.Stop()
	}
}

// startPanes 拉起命令 PTY(经典 80x24, 首帧/WS resize 再同步真实尺寸);
// 失败不致命: StartFailed 让页面显错误, 其余 Tab/服务照常。
func startPanes(cmds []config.Command) []*command.Pane {
	panes := make([]*command.Pane, 0, len(cmds))
	for _, c := range cmds {
		p := command.New(c.Name, c.Cmd, c.MaxLines)
		if err := p.Start(80, 24); err != nil {
			fmt.Fprintf(os.Stderr, i18n.T("main.cmdfail"), c.Name, err)
			p.StartFailed(err)
		}
		panes = append(panes, p)
	}
	return panes
}

// shutdownAgent 收尾 agent, 有界时延: 关流信号 + 300ms grace + 兜底 Close;
// 总耗时 ≤ ~350ms(PRD §3.9 退出时延: Ctrl+C/SIGINT/SIGTERM ≤0.5s, 含活跃 SSE 流)。
func shutdownAgent(srv *agent.Server) {
	c, cancel := context.WithTimeout(context.Background(), 450*time.Millisecond)
	defer cancel()
	_ = srv.Shutdown(c)
}

// runTUI 跑 TUI; panes 由调用方提供(纯 TUI 模式自建 / --agent 并存模式与 agent 共用)。
func runTUI(cfg config.Config, cfgPath string, autoHosts bool, connect string, panes []*command.Pane) {
	ui.AppVersion = appVersion // 作用域系统栏 "decktop <版本> ● 本机/远程地址" 用; 须在 NewApp 前(构造时读)
	app := ui.NewApp(cfg, panes)
	app.SetHostsSaver(func(hs []config.Host) error { return config.SaveHosts(cfgPath, hs) })
	if autoHosts {
		app.SetStartupHostsPage()
		app.SetStartupScope(connect)
	}
	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "decktop: %v\n", err)
		os.Exit(1)
	}
}

// isTTY 报告 f 是否字符终端(决定 --agent 是否同进程带 TUI)。
func isTTY(f *os.File) bool {
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0
}

// splitName 解析 "name=命令" / 裸命令。
var nameRe = regexp.MustCompile(`^([A-Za-z0-9_.-]+)=(.+)$`)

func splitName(arg string) (name, cmd string, ok bool) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return "", "", false
	}
	if mm := nameRe.FindStringSubmatch(fields[0]); mm != nil {
		return mm[1], strings.TrimSpace(arg[len(mm[1])+1:]), true
	}
	return config.CommandName(arg), arg, true
}
