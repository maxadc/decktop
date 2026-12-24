# decktop

终端驾驶舱：GPU / CPU / 内存 / 磁盘 IO / 网络流量监视 + 多命令 Tab 终端，Go 实现。一个二进制三种角色：本地 TUI / 被监控端 agent / 浏览器查看端。

> 兼容旧名 **gpumon**：安装后会保留 `/usr/local/bin/gpumon → decktop` 软链，旧命令名和 `~/.config/gpumon/config.yml` 配置路径仍可用。

```
┌─────────────────────────────── System ────────────────────────────────┐
│ CPU: ████░░░░░░ 42%  |  内存: ██████░░░░ 63% 58.0G/92.0G  |  磁盘: ██░░░░░░ 22%  |  ↓ 8.4MB/s ↑ 1.2MB/s │
│ GPU0: 50W/320W ████░░░░░░ 16%  |  显存: 31.5G/32.0G ██████████ 99% │
└────────────────────────────────────────────────────────────────┘
┌──────┬──────┬──────┬──────┬──────┬──────┐
│ gpu  │ cpu  │ mem  │ io   │ net  │ sh   │   ← 每条托管命令一个 Tab（可用鼠标点击）
└──────┴──────┴──────┴──────┴──────┴──────┘
╔══════════════════ GPU ══════════════════╗
║ GPU0 util 16%   GPU0 power 50W/320W   GPU0 VRAM 31.5G/32.0G ║
║ GPU0 temp 62.4°C   driver 620.70.10   CUDA 13.50    ║  ← kv 面板（与 cpu/mem 页同源, 无表头）
║ 100 ┼───────╮                             ║   ← 选中卡利用率曲线（0–100 固定刻度）
║  50 ┤       ╰───────────╮                ║   ← 功率曲线; 其下显存曲线（截断序 显存→功率）
║  ...                                          ║
║  PID   显存    进程                          ║   ← 计算进程表（显存降序）
║ 1234  31.2G     python                         ║
╚═════════════════════════════════════════════╝
╔════════════════ Disk I/O ════════════════╗
║ 100 ┤            ╭╮                      ║   ← 选中盘活动时间曲线（0–100）
║ ... ┤────────────╯╰────────────────      ║
║     nvme0n1 · /data  TW PRO 1TB  22%     ║
║ 磁盘        型号        活动 响应ms 读写   温度 ║
║ nvme0n1·/   TW PRO 1TB   22%  1.5  …     40°C ║   ← 一行一卡（↑↓/鼠标选盘）
╚═══════════════════════════════════════════╝
╔═════════════ Network Traffic ════════════╗
║ 1.4 ┤            ╭──╮                    ║   ← 选中网卡下行曲线（单位自适应）
║  ...│────────────╯  ╰─────────────       ║
║     下行 · eno1  8.4 MB/s                ║
║  ...（上行曲线同版式纵叠在下方）          ║
║            TCP 54 · UDP 22               ║
║ 网卡        IP            下行   上行    ║
║ eno1        192.0.2.154  8.4M  1.2M    ║   ← 一行一个网卡（↑↓/鼠标选卡）
║ wlp7s0·DOWN –                  –     –   ║
╚═══════════════════════════════════════════╝
╔═══════════════════ CPU ══════════════════╗
║ 处理器 AMD Ryzen 7 9700X    逻辑核 16    ║   ← 表格式信息面板（灰标签 白值）
║ 温度 62.4°C  频率 5.68/3.62GHz  powersave║
║ 负载 6.8 6.8 4.8 · 开机 1小时9分         ║
║ 100 ┤            ╭──────────╮            ║   ← 总使用率曲线（0–100）
║ ... ┤────────────╯          ╰────────    ║
║        使用率 13% · U 5% S 8% W 0%       ║   ← 用户/系统/iowait 细分
║ 每核%   0   1   2 …  14  15              ║   ← 每逻辑核 %（着色: 红≥75 黄≥25）
║           1   2  99 …   1   2            ║
║   PID   CPU%   内存    进程              ║   ← top CPU 进程（单核口径；
║125915  101.0%  2.2MB  yes               ║   ← 名字放末列，宽度变化不挤跳
╚═══════════════════════════════════════════╝
╔════════════════ Memory ══════════════════╗
║ 总量 92G  已用 89.6G 97.4%  可用 2.4G    ║   ← 已用 = Total − Available
║ 已提交 63.1G/46G 137%  Swap –(未启用)    ║   ← Committed / 提交上限
║ 内核栈 18M 页表 220M vmalloc 736M        ║   ← 内核内存明细
║ 100 ┤────────────────────────────╮       ║   ← 使用率曲线（0–100）
║ ... ┤                            ╰─────   ║
║        使用率 97.4% · Committed 137%     ║
║  PID     内存    CPU%   进程            ║   ← top RSS 进程（名字在末列防跳）
║ 3357    83.6GB   0.0%   vllm            ║
╚═══════════════════════════════════════════╝
```

## 截图

Windows 11 · Windows Terminal 下的各页（网卡名/IP 已做遮挡）：

| CPU | 内存 |
|---|---|
| ![CPU](images/cpu.png) | ![内存](images/mem.png) |
| **磁盘 IO** | **网络** |
| ![磁盘 IO](images/io.png) | ![网络](images/net.png) |
| **GPU** | |
| ![GPU](images/gpu.png) | |

## 功能

- **gpu 页**：NVIDIA 走 `nvidia-smi`，AMD/Intel 走平台后端（Linux 读 DRM sysfs，
  Windows 走 PDH 计数器，无 nvidia-smi 时也能用）——顶部为与 cpu/mem 页同源的 kv 面板（无表头,
  灰标签+白值：每卡一组 pair util / 功率 / 显存 / 温度, driver/CUDA 收尾; 选中卡的值
  加亮、未选卡变暗），`↑↓`/鼠标选卡（点行 = 选该行首 pair 所属卡）；其下为选中卡
  利用率（0–100 固定刻度）/ 功率 / 显存三张历史曲线 + 计算进程表（PID / 显存 / 进程名）。
- **io 页**：读 `/proc/diskstats` 监视每块物理磁盘与 Linux 软件 RAID 阵列
  （`md*`，型号列显示 `软阵列 raid0` 级别、无温度源显示 `–`，与物理盘同表同选同曲线）
  ——上半部选中盘的活动时间曲线（0–100 固定刻度），下半部一行一盘的表格（活动时间 %、
  平均响应 ms、读/写速度、温度，挂载点与型号标注），口径等价 `iostat` 的 %util / await；
  温度经 hwmon 探测（nvme 系；SATA 无 sysfs 源显示 `–`）；
  表格列宽粘滞锁定，读数换档列不横移。
- **net 页**：读 procfs 监视每块网卡——选中网卡的下行/上行两张历史曲线 +
  全局 TCP/UDP 连接数 + 一行一网卡的表格（状态/IP/收发速率），
  网卡范围：物理网卡与 tun/tap/wg/bond 显示，lo/docker/网桥等隐藏。
- **cpu 页**：读 `/proc/stat` + sysfs——总使用率历史曲线（0–100）+ U/S/W 细分 +
  每逻辑核占用格子 + 顶部信息条（型号/核数/当前与最大频率/温度/调度器/loadavg/
  上下文切换与中断速率/开机时长）+ top CPU 进程表（单核口径，100% = 吃满一核；
  数值列在前且粘滞定宽零跳动，进程名在末列；同一粘滞机制也用于 io/net 设备表格）。
  温度经 hwmon 自动探测（k10temp/coretemp/cpu_thermal/zenpower），缺测显示 `–`。
- **mem 页**：读 `/proc/meminfo`——使用率历史曲线（Available 口径）+
  总计/已用/可用/缓存/共享明细 + Committed/提交上限 + Swap + 内核内存
  （内核栈/页表/vmalloc）+ top RSS 进程表。Swap 为 0、传感器缺失等一律 `–`。
- **顶部状态框（System）**：第 1 行恒为系统概览——CPU 占用 / 内存占用 / 磁盘
  活动（最热盘）/ 网络上下行，与 GPU 行同款版式（粗体标签 + 10 格方块进度条 +
  读数，≥70% 黄 / ≥90% 红）；网络无 0–100 量程只给速率文字。无 GPU 时状态框
  就这一行（高度稳定）。
- **命令 Tab 页**：允许传入多条外部命令，每条在独立 PTY 中运行；
  输出经**全屏终端仿真**（x/ansi 解析器 + 虚拟屏幕网格，tmux 同构架构）还原——
  iotop / htop / top 这类 curses 全屏程序的定向覆写与 **SGR 彩色**与直接启动
  所见一致；行式日志滚出屏幕底部自动进回滚缓冲（默认 500 行，PgUp/PgDn 回滚），
  按键实时写回该进程的 stdin（交互式 shell 可直接敲命令），
  子进程尺寸随窗口变化同步（winsize）。
- 无任何 GPU 采集后端（无 `nvidia-smi` 且无 AMD/Intel sysfs/PDH 计数器）时优雅降级：gpu Tab **不隐藏**；
  无 `nvidia-smi` 时自动移到 net 后面（首屏落在 cpu），页内显示报错便于确认原因；
  状态框照旧显示 CPU/内存/网络，命令 Tab 始终可用。

## 用法

```bash
decktop                               # 仅监视页（gpu/cpu/mem/io/net）
decktop htop "df -h" "logs=journalctl -f"   # 名字=命令 给 Tab 起名, 否则取命令首词
decktop -- htop "-d"                        # 命令自带 - 开头参数时用 -- 转义
decktop -c /path/config.yml           # 指定配置
decktop -i 2s                         # 覆盖采样间隔
decktop htop -i 2s                    # flag 可放命令前后任意位置(GNU 置换)
decktop -version                      # 版本号+构建信息(commit/date)
```

命令行传入的命令排在配置文件 `commands:` 之后。
flag 可出现在命令之前/之间/之后任意位置(与顺序无关); 命令自带参数时请整体加引号
(`decktop "htop -d 1"`); 用 `--` 转义后全部按命令处理; 未知 flag 会报错退出(不会被当作命令)。

## 按键

| 键 | 作用 |
|---|---|
| `Tab` / `←` / `→` | 切换 Tab（到头自动回绕） |
| `↑` / `↓`（gpu / io / net 页） | 上/下选择卡 / 磁盘 / 网卡（到头停住不回绕） |
| 鼠标点击表格行（gpu / io / net 页） | 选中该行（需终端支持 SGR 鼠标） |
| `^B n` / `^B p` | 下一个 / 上一个 Tab（`^B` = Ctrl-B 前缀键） |
| `^B 0..9` | 按可见位置跳 Tab（`^B 0` = 第一个 Tab） |
| 鼠标点击 Tab | 切换（需终端支持 SGR 鼠标） |
| `PgUp` / `PgDn` | 命令页上下回滚（到底部自动跟随） |
| `^B h` | 远程监控：有远程主机→切主机总览页；无远程主机→在内置页打开「添加远程主机」弹层（命令页仍透传） |
| `^B c` | 向当前命令发送 Ctrl-C |
| `^B ←↑→↓ PgUp PgDn Home End` | 把对应按键转发给命令 |
| `空格`（gpu/io/net/cpu/mem 页） | 暂停/恢复统计刷新（Tab 行右端显示 `⏸ 已暂停`；命令页空格照常送入 stdin） |
| `q`（第一个 Tab） / `^C` / `^B q` | 退出 |
| 其他所有按键 | 进入当前 Tab 对应命令的 stdin |

## 配置文件

查找顺序：`-c` → `$XDG_CONFIG_HOME/decktop/config.yml` →
`~/.config/decktop/config.yml` → `$XDG_CONFIG_HOME/gpumon/config.yml` →
`~/.config/gpumon/config.yml`（旧名兼容）→ `./config.yml`。

```yaml
interval: 1s          # 采样间隔
mode: line            # 图表风格: line(线段) | bar(柱状)
history_size: 120     # 每条曲线保留的采样点数
power_y_ticks: 10     # 功率图 Y 轴刻度数
mem_y_ticks: 10       # 显存图 Y 轴刻度数

commands:
  - name: example     # Tab 名, 缺省取命令第一个词
    cmd: journalctl -f
    max_lines: 500    # 滚动缓冲行数
```

## 构建

需要 Go 1.26+。

Linux / macOS / WSL：

```bash
./build.sh            # 一键构建 → bin/decktop（Linux）+ bin/decktop.exe（Windows 交叉）
./build.sh win        # 只构建 Windows 版
./build.sh test       # 单元测试
./build.sh smoke      # 真 PTY 集成冒烟
./build.sh install    # 构建并原子安装到 /usr/local/bin/decktop（运行中也可替换;
                      # 同时保留 /usr/local/bin/gpumon 软链兼容旧命令名）
```

Windows（cmd）：

```bat
build.cmd             :: 构建 → bin\decktop.exe（Windows）+ bin\decktop（Linux 交叉）
build.cmd win         :: 只构建 Windows 版
build.cmd test        :: 单元测试
build.cmd smoke       :: 集成冒烟
build.cmd vet         :: go vet
build.cmd clean       :: 清理 bin\
```

依赖按 Go 默认行为拉取；离线环境可设 `GOPROXY=off`（使用本地 module cache）。

依赖只有 `tview/tcell`（TUI 基座）、`asciigraph`（折线图）、
`charmbracelet/x/ansi`（终端转义序列状态机解析器，命令页仿真核心）、
`gorilla/websocket`（远程终端通道）、`yaml.v3`；渲染走 tview 的
cell 差分渲染，窗口缩放不留残影。

## 项目结构

```
cmd/decktop/       入口: flag 解析、命令拼装、--agent / --connect
internal/config/   YAML 配置加载/保存与平台配置路径
internal/gpu/      GPU 周期采集(NVIDIA smi / AMD·Intel sysfs·PDH) + 历史曲线
internal/disk/     procfs / Win32 磁盘 IO 差分采集（%util/await/速率）+ 历史曲线
internal/net/      procfs / GetIfTable2 网卡流量差分采集 + 状态/IP + 历史曲线
internal/cpu/      procfs / Win32 CPU 差分采集（总/每核/ctxt/intr）+ 频率/温度 + 进程表
internal/mem/      /proc/meminfo / GlobalMemoryStatusEx 内存仪表值 + 进程 RSS + 使用率历史
internal/proc/     进程扫描（Linux procfs / Windows Toolhelp32）
internal/pty/      Linux PTY / Windows ConPTY（纯 syscall, 无 cgo）
internal/command/  命令托管: x/ansi 解析 + 全屏虚拟屏幕网格(定向覆写/SGR 彩色/alt-screen) + 回滚缓冲, 按键回写
internal/agent/    被监控端 agent: 只读 HTTP API + NDJSON 流 + 内嵌 Web 仪表盘 + WebSocket 终端
internal/remote/   远程客户端: 连接远程 agent、解码协议帧并映射到本地视图
internal/ui/       tview 组件: Header / TabFrame / GpuPage / IOPage / NetPage / CPUPage / MemPage /
                   PaneView / 主机总览与主机管理 + 按键路由
scripts/           真 PTY 冒烟测试 (smoke_test.py)
images/            README 截图
```

## 远程监控（多主机 + Web 仪表盘）

一个二进制三种角色：TUI / 被监控端 agent / 浏览器查看端。协议只读（GET/HEAD，
无命令通道），默认端口 **7575**。

```bash
decktop --agent                          # 被监控端(默认 headless 无 TUI), 默认绑 127.0.0.1:7575
decktop --agent -tui                     # 要 TUI+服务同进程并存加 -tui(需 TTY; headless 下静默无效)
decktop --agent --listen 0.0.0.0:7575 --token SECRET   # 开 LAN 必须显式 + token(否则拒绝启动)
decktop -version                         # 版本号+构建信息(commit/date), exit 0
```

- 浏览器直开 `http://<那台机器>:7575/`：静态页公开、API 需 `Authorization: Bearer`；
  页面内补 token 存 localStorage。卡片墙 + 详情（io 三态/粘滞轴/双角标同 TUI 口径），
  读数直取 agent 随帧派生值（不在浏览器重算）。
- 命令 Tab 终端（浏览器看+交互）：`decktop --agent --listen 0.0.0.0:7575 --token SECRET <cmd>...`
  时卡片墙出现终端卡 → 点开即该 PTY 实时画面（Go 侧屏幕仿真，与 TUI 同口径）：键入写回远端
  进程（tmux attach 语义，多查看端各自键入都进）、resize 随窗口、进程退出显「已退出」保留输出、
  关闭回卡片墙。**安全边界**：token 经 WebSocket 子协议携带（不进 URL/访问日志）；
  绑 0.0.0.0 + token = 把该机终端开放给持 token 者（键入等价于在该机 shell 输入），
  token 必须强随机；snapshot/stream 只读红线不变。
- 本地 TUI 连远程：**CLI 直连（不必进弹层/改 config）**：
  `decktop --connect 192.0.2.12:7575 -token SECRET` → 并入 hosts 段（同址覆盖更新：给出
  `-token` 才改 token，未给保留原值），启动即探测目标机活络后切到其完整视图；连不上/
  鉴权失败不阻塞启动（回退本机作用域并显式提示）。可再加命令 Tab 参数（不需要 --agent）。
- 本地 TUI 连远程（交互添加）：**在任意内置监视页按 `^B h` → 弹层输入 `host:port`（省略端口默认
  7575，可选 token）回车** → 打开主机管理界面（本机 + 各远程主机一行：主机/系统/地址/状态/
  CPU/MEM/磁盘/网络/GPU；hosts 不占 Tab 位）；也可在 `config.yml` 预先写 `hosts:`。
  管理界面键位：↑↓ 选行、Enter/双击选定切作用域（系统栏+全部页取自该机；离线主机不切换
  弹框提示）、`a` 添加 / `d` 删除 / `r` 重试 / `Esc` 取消；**添加/删除会写回 config.yml 的
  hosts 段（重启仍在，其它字段/注释保留）**。
- 离线判定按帧龄（>2×采样周期，含半开连接）：置灰 + 「◌ 离线 · 过期 N」，
  自动重连回补历史；状态按主机隔离。
- 跨源添加别的 agent 需目标配 `agent.cors_origins`（SPA 的 CSP 为 `default-src 'self'; connect-src 'self' http: https:`——默认 'self' 会拦跨源 fetch；页面仍禁内联脚本/样式）；
- 带 token 的 agent：首次无 token 打开页面时浏览器控制台会记一条 `Failed to load resource: 401`（浏览器对 401 挑战的固有日志，不是脚本错误）；鉴权失败后页面停止自动重试，补 token 即恢复；token 明文存 config.yml（文件权限自负）；
  不内置 TLS，公网走 SSH 隧道或反代。Windows 首绑 0.0.0.0 会弹防火墙允许框。

```yaml
agent:
  listen: "127.0.0.1:7575"   # 默认; LAN 需显式 0.0.0.0 并配 token
  token: ""
  cors_origins: []           # 例如 ["*"]
hosts:
  - name: dev-linux
    addr: "http://192.0.2.12:7575"   # 省略端口默认 7575
    token: ""
```

## Windows

数据面同仓同码按平台切分（`*_linux.go` / `*_windows.go`，UI/口径/版式全复用）。
Windows 可直接用 `build.cmd win` 构建，或：

```powershell
$env:GOOS="windows"; go build -o decktop.exe ./cmd/decktop   # 无 cgo
```

- 建议宿主 **Windows Terminal**；命令页走 ConPTY（Win10 1809+ API），默认 shell
  `pwsh` 优先、`powershell.exe` 兜底。
- Windows 差异口径：温度/loadavg/softirq 无源显 `–`（不用 0 冒充）；磁盘"挂载点"列
  为卷/盘符列表（如 `C: D:`）；活动% = 100 − 空闲占比；进程名为映像名（chrome.exe）；
  无 nvidia-smi 时 gpu 页照旧移末尾+报错（例外：有 PDH GPU 计数器的 AMD/Intel 卡走 PDH 正常显示）。
- 配置查找：`-c` > `%AppData%\decktop\config.yml` > `./config.yml`（不查 gpumon 旧名）。
- 远程 agent 与 Linux 同协议同 Web 页；首绑 `0.0.0.0` 会弹 Windows 防火墙允许框。
- 已在 Windows 11 上实际运行验证（采集、ConPTY 命令页、远程 agent/Web 页面、`go test ./...`）。

## 测试

```bash
./build.sh test                 # 单元: 配置解析 / 输出仿真 / 图表几何
./build.sh smoke                # 集成: 真 PTY 下缩放窗口 / 输入回显 / 鼠标切页 / 退出
```

Windows 下用 `build.cmd test` / `build.cmd smoke`（或 `go test ./...`）。

## 实现备注

- `internal/pty`：不用 creack/pty（其 v1.1.7 的 `Start` 在 Go ≥1.21 上会报
  `Setctty set but Ctty not valid in child`），自实现 Linux PTY，
  纯 syscall 无 cgo；TIOCGPTN 在新旧内核编号不同（0x80045430 / 0x8004540F），两个都试。
- 渲染全部交给 tview/tcell 的 cell 缓冲差分重绘，窗口缩放不留残影。
- 列宽计算走 tcell/uniseg 的 Unicode 宽度表，不受 zh_CN locale 干扰。
- `tview.Application` 的两个坑：`SetBeforeDrawFunc` 回调返回 `true` 会跳过整个
  正常绘制流程；在按键/鼠标回调（事件循环线程）里调 `Application.Draw()` 会
  自我死锁（它内部是 `QueueUpdate`），要重绘用 `ForceDraw()` 或让 tview 自动重绘。
- `nvidia-smi` 的 CUDA 版本字段在 620 驱动上叫 `CUDA UMD Version`，解析两者兼容。

## 许可证

[MIT](LICENSE)
