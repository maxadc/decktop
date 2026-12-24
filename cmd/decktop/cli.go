// CLI 解析: 命令与 flag 任意顺序混排(命令自带参数时整体加引号); `--` 之后全部按命令处理。
// 注意: Go flag 遇到第一个位置参数即停止解析。
// 约束对照: 所有既有调用形式零回归(纯 flag 在前 / 命令在前 / `--` 转义); 未知 flag 明确报错。
package main

import (
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

type cliOpts struct {
	cfgPath  string
	interval time.Duration
	agent    bool
	listen   string
	token    string
	connect  string // 启动直连远程 agent(PRD §3.11): host / host:port / scheme://host:port
	version  bool   // -version: 打印版本号+构建信息后退出(v1.3)
	tui      bool   // -tui: --agent 时同进程并存 TUI(v1.3 默认 headless)
}

const usageText = `decktop — 终端驾驶舱: GPU / CPU / 内存 / 磁盘 / 网络监视 + 命令 Tab

用法: decktop [命令...] [flags]        (flag 可放在命令前后任意位置, 顺序无关)
      用 -- 转义: -- 之后的参数一律按命令处理

每条命令在独立 Tab 页中通过 PTY 托管, 输出去转义后滚动显示,
按键实时写回其 stdin。命令用 name=命令 起 Tab 名, 否则取命令第一个词。
例: decktop "logs=journalctl -f" htop "df -h"   # name=命令 起 Tab 名, 不写取命令第一个词
    命令自带 - 开头参数时用 -- 转义: decktop -- htop "-d"

角色示例(分家, 别混):
  客户端(本地终端, 连远程看):
      decktop --connect 192.0.2.12:7575 -token SECRET    # 可再加命令 Tab 参数
  被监控端(在要被看的那台机器上, 提供服务):
      decktop --agent [-listen 0.0.0.0:7575] [-token SECRET] [-tui]

按键: Tab/←→ 切页 · ^B n/p/0-9 切页 · PgUp/PgDn 回滚 ·
      ^B h 远程主机总览 / 添加远程主机 · 空格 暂停/恢复刷新(监视页) ·
      ^B c 发送Ctrl-C · ^B q 或首 Tab q 退出

远程监控:
  被监控端(在要被看的那台机器上):
      decktop --agent                                  # 默认只绑 127.0.0.1:7575(仅本机)
      decktop --agent --listen 0.0.0.0:7575 --token SECRET   # 开 LAN 必须显式 + token
      浏览器直接打开 http://<那台机器>:7575/ 即可看(卡片墙+详情, 读数与 TUI 同口径)。
      --agent 默认 headless(无 TUI); 要 TUI+服务同进程并存加 -tui(需 TTY, headless 下静默无效);
      退出时延迟 ≤0.5s(不依赖浏览器先断开)。
      命令 Tab 终端(浏览器): 命令行带命令参数时, 卡片墙出现终端卡 → 点开即该 PTY 的实时画面,
      键入写回远端进程(tmux attach 语义), resize 随窗口, 多查看端同连同一输出流。
      ⚠ 安全边界: token 经 WebSocket 子协议携带(不进 URL/日志); 绑 0.0.0.0+token = 把该机终端
      开放给持 token 者(键入等价于在该机 shell 输入), token 必须强随机; snapshot/stream 仍只读。
  TUI 连远程(本地终端):
      CLI 直连(不改配置, 启动即探测目标机活络后切到其完整视图; 连不上回退本机并提示):
          decktop --connect 192.0.2.12:7575 -token SECRET      # 可再加命令 Tab 参数(不需要 --agent)
      交互添加: 在任意内置监视页(gpu/cpu/mem/io/net)按 ^B h → 打开"添加远程主机"弹层:
      输入 host:port(省略端口默认 7575, 需要时填 token)回车 → 连上后自动出现"主机总览"页
      (本机 + 每台远程主机一行: 主机/系统/地址/状态/CPU/MEM/磁盘/网络/GPU)。
      主机总览页键位: ↑↓ 选行 · Enter/双击 钻取(复用 gpu/cpu/mem/io/net 全部页面) ·
      a 添加 · d 删除 · r 重试 · Esc 返回总览 · 鼠标单击选行。
      已有远程主机时 ^B h 随时切回主机总览(命令页 ^B h 仍照旧透传给子进程)。
      添加/删除会写回 config.yml 的 hosts 段, 重启后仍在。
  config.yml 示例:
      hosts:
        - name: dev-linux
          addr: "http://192.0.2.12:7575"    # 省略端口默认 7575
          token: "SECRET"                  # 该 agent 配了 token 时填
      agent:
        listen: "127.0.0.1:7575"           # 默认; 开 LAN 显式 0.0.0.0 并配 token
        token: ""
        cors_origins: []                   # Web 卡片墙跨源添加本机时按需 ["*"]

参数:
`

func newFlagSet(o *cliOpts, out io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("decktop", flag.ContinueOnError)
	fs.SetOutput(out)
	fs.StringVar(&o.cfgPath, "c", "", "配置文件路径 (默认查找 $XDG_CONFIG_HOME/decktop/config.yml、./config.yml)")
	fs.DurationVar(&o.interval, "i", 0, "采样间隔覆盖配置文件, 如 500ms / 2s")
	fs.BoolVar(&o.agent, "agent", false, "以被监控端运行: 只读快照流 + 内嵌 Web 页 (默认 headless; 要 TUI 同进程并存加 -tui)")
	fs.StringVar(&o.listen, "listen", "", "agent 监听地址 (默认 127.0.0.1:7575; 非回环必须配 token)")
	fs.StringVar(&o.token, "token", "", "agent API token (覆盖配置; 与 -connect 连用为远程主机 token)")
	fs.BoolVar(&o.version, "version", false, "打印版本号与构建信息(commit/date)后退出")
	fs.BoolVar(&o.tui, "tui", false, "--agent 时同进程并存 TUI(需 stdout 为 TTY; headless 下静默无效)")
	fs.StringVar(&o.connect, "connect", "", "启动直连远程 agent 并入 hosts: host / host:port / scheme://host:port (省略端口 7575, token 用 -token); 同址已存在则覆盖更新(给出 -token 才改 token); TUI 启动即探测活络后切到该机完整视图, 连不上回退本机并提示")
	fs.Usage = func() {
		fmt.Fprintf(out, "decktop %s\n\n", appVersion)
		fmt.Fprint(out, usageText)
		fs.PrintDefaults()
	}
	return fs
}

// parseCLI 解析 args(不含 argv[0]): 已知 flag 可在位置参数之前/之间/之后任意出现
// (GNU 风格置换), 位置参数保持原相对顺序; `--` 之后全部按位置参数处理。
// 未知 flag 或缺值 → 明确报错(避免把拼错的 flag 静默当命令启动)。
func parseCLI(args []string, out io.Writer) (cliOpts, []string, error) {
	var o cliOpts
	fs := newFlagSet(&o, out)
	var ordered, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" { // 转义: 其后全部是位置参数
			pos = append(pos, args[i+1:]...)
			break
		}
		if len(a) > 1 && a[0] == '-' && a != "-" {
			name := strings.TrimLeft(a, "-")
			if k := strings.IndexByte(name, '='); k >= 0 {
				name = name[:k]
			}
			f := fs.Lookup(name)
			if f == nil {
				if name == "h" || name == "help" { // -h/-help 交 flag 包打印用法(返回 flag.ErrHelp)
					ordered = append(ordered, a)
					continue
				}
				fs.Usage()
				return o, nil, fmt.Errorf("未知参数 %s (命令带自己的参数时请整体加引号, 如 decktop \"htop -d 1\")", a)
			}
			ordered = append(ordered, a)
			if strings.IndexByte(a, '=') < 0 && !isBoolFlag(f) {
				// 非 bool 且未写成 =value: 下一个参数就是它的值
				if i+1 >= len(args) {
					return o, nil, fmt.Errorf("参数 %s 缺少值", a)
				}
				i++
				ordered = append(ordered, args[i])
			}
			continue
		}
		pos = append(pos, a)
	}
	if err := fs.Parse(ordered); err != nil {
		return o, nil, err
	}
	return o, pos, nil
}

func isBoolFlag(f *flag.Flag) bool {
	bf, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && bf.IsBoolFlag()
}
