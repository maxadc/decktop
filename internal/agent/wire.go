// P1 remote-web-prd §3.2 只读协议(红线3 只读 / 红线4 口径归 Go / U4 –≠0 / U17 端口)。
// 约束对照: U4(缺测=null→渲染 –), U13(跨平台), U17(默认 7575); GWT-R2/R3/R4。
// 本文件定义 agent ⇄ 客户端的线协议 JSON 形状:
//   - NaN ⇄ null: 所有可能缺测的浮点用 *float64, nil 即渲染 `–`(不在客户端造 0)。
//   - 派生读数(当前/5s均/<W>峰)由 Go(agent 侧)算好随帧下发, 客户端不重算(红线4)。
//   - 窗口标签换算靠 interval_ms/window_sec 动态值, 不写死 2min。
package agent

import (
	"math"
	"time"
)

// Proto 是协议版本号; 客户端比较, 不匹配→proto-mismatch(§3.3)。
const Proto = 1

// HostInfo 是被监控主机信息(§3.2 必含)。
type HostInfo struct {
	Name    string  `json:"name"` // 主机名
	OS      string  `json:"os"`   // runtime.GOOS
	Arch    string  `json:"arch"`
	UptimeS float64 `json:"uptime_s"`
}

// RatePtW 是一个带采样时刻的速率点(磁盘/网络历史点); At=unix 毫秒。
type RatePtW struct {
	At int64   `json:"at"`
	R  float64 `json:"r"` // 读/下行 Bps
	W  float64 `json:"w"` // 写/上行 Bps
}

// ProcW 是进程表一行(不含命令行, 红线3/§3.2)。
type ProcW struct {
	PID   int      `json:"pid"`
	Name  string   `json:"name"`
	CPU   *float64 `json:"cpu"` // 单核口径 %; null=新进程首 tick
	RSSKB uint64   `json:"rss_kb"`
}

// CPUPart 是 CPU 段; 历史/每核为原始序列(红线3 不平滑), 派生读数在 Go 侧。
type CPUPart struct {
	Ready bool   `json:"ready"`
	Err   string `json:"err,omitempty"`
	At    int64  `json:"at"` // unix 毫秒

	Model string    `json:"model,omitempty"`
	NCPU  int       `json:"n_cpu"`
	Usage float64   `json:"usage"` // 总使用率 %
	UserP float64   `json:"user_p"`
	SysP  float64   `json:"sys_p"`
	IOWP  float64   `json:"iowp"`
	Per   []float64 `json:"per,omitempty"` // 每核使用率 %

	Temp     *float64    `json:"temp"` // °C; null=缺测
	CurGHz   *float64    `json:"cur_ghz"`
	MaxGHz   *float64    `json:"max_ghz"`
	Governor string      `json:"governor,omitempty"`
	Load     [3]*float64 `json:"load"` // 无源(Win)→[null,null,null]
	Run      int         `json:"run"`
	Tot      int         `json:"tot"`
	RunKnown bool        `json:"run_known"` // Run 是否可信(Win 只有总线程数)
	Handles  int         `json:"handles"`   // 句柄数; 0=无源
	NProcs   int         `json:"n_procs"`   // 进程总数; 0=无源
	CtxtPS   *float64    `json:"ctxt_ps"`   // 每秒速率; null=未就绪
	IntrPS   *float64    `json:"intr_ps"`
	SirqPS   *float64    `json:"sirq_ps"` // Win 恒 null(U4, DPC 不得冒充)

	Hist  []float64 `json:"hist,omitempty"` // 总使用率历史(原始)
	Procs []ProcW   `json:"procs,omitempty"`
}

// MemPart 是内存段。
type MemPart struct {
	Ready bool   `json:"ready"`
	Err   string `json:"err,omitempty"`
	At    int64  `json:"at"`

	TotalKB    uint64 `json:"total_kb"`
	AvailKB    uint64 `json:"avail_kb"`
	CachedKB   uint64 `json:"cached_kb"`
	SReclaimKB uint64 `json:"sreclaim_kb"` // Linux SReclaimable; Win 无源=0(显 – 口径见 UI)
	// Linux 特有字段如实透传(远程作用域显真值); Win 无源=0(UI 显 –)。
	ShmemKB       uint64  `json:"shmem_kb"`
	KernelStackKB uint64  `json:"kernel_stack_kb"`
	PageTablesKB  uint64  `json:"page_tables_kb"`
	VmallocKB     uint64  `json:"vmalloc_kb"`
	CommittedKB   uint64  `json:"committed_kb"`
	CommitLimitKB uint64  `json:"commit_limit_kb"`
	SwapTotalKB   uint64  `json:"swap_total_kb"`
	SwapFreeKB    uint64  `json:"swap_free_kb"`
	UsedPct       float64 `json:"used_pct"` // (Total−Available)/Total
	// 终值字段(口径根治: 后端算好, UI/Web 纯渲染):
	UsedKB     uint64   `json:"used_kb"`
	CacheSumKB uint64   `json:"cache_sum_kb"`
	SwapUsedKB uint64   `json:"swap_used_kb"`
	CommitPct  *float64 `json:"commit_pct"` // NaN→null=无上限源

	Hist  []float64 `json:"hist,omitempty"` // 使用率历史(原始)
	Procs []ProcW   `json:"procs,omitempty"`
}

// DiskWDeriv 是一块盘的派生读数(Go 算好, 红线4); null → `–`。
type DiskWDeriv struct {
	R   *float64 `json:"r"`    // 当前读 Bps(=点列末值, 也随帧直给)
	R5  *float64 `json:"r5"`   // 5s 均; null=历史不足
	RPk *float64 `json:"r_pk"` // <W>峰; null=窗口内从未有 IO
	W   *float64 `json:"w"`
	W5  *float64 `json:"w5"`
	WPk *float64 `json:"w_pk"`
}

// DiskW 是一块物理盘。BusyHist 为原始活动%序列; RatePts 为读/写速率点。
type DiskW struct {
	Name     string     `json:"name"`
	Model    string     `json:"model,omitempty"`
	Mount    string     `json:"mount,omitempty"` // Windows 为卷/盘符列表(见 windows PRD)
	BusyPct  float64    `json:"busy_pct"`
	RespMs   *float64   `json:"resp_ms"` // null=区间无 IO
	RBps     float64    `json:"r_bps"`
	WBps     float64    `json:"w_bps"`
	Temp     *float64   `json:"temp"`
	BusyHist []float64  `json:"busy_hist,omitempty"`
	RatePts  []RatePtW  `json:"rate_pts,omitempty"`
	Deriv    DiskWDeriv `json:"deriv"`
}

// DiskPart 是磁盘段; Ready=false 表示至少一轮差分未完成。
type DiskPart struct {
	Ready bool    `json:"ready"`
	Err   string  `json:"err,omitempty"`
	At    int64   `json:"at"`
	Disks []DiskW `json:"disks"`
}

// IfaceWDeriv 是一块网卡派生读数(红线4)。
type IfaceWDeriv struct {
	R   *float64 `json:"r"` // 当前下行 Bps
	R5  *float64 `json:"r5"`
	RPk *float64 `json:"r_pk"`
	W   *float64 `json:"w"` // 当前上行
	W5  *float64 `json:"w5"`
	WPk *float64 `json:"w_pk"`
}

// IfaceW 是一块网卡。
type IfaceW struct {
	Name  string      `json:"name"`
	Down  bool        `json:"down"`
	IP    string      `json:"ip,omitempty"`
	RBps  float64     `json:"r_bps"`
	TBps  float64     `json:"t_bps"`
	RxPts []RatePtW   `json:"rx_pts,omitempty"`
	TxPts []RatePtW   `json:"tx_pts,omitempty"`
	Deriv IfaceWDeriv `json:"deriv"`
}

// NetPart 是网络段。
type NetPart struct {
	Ready  bool     `json:"ready"`
	Err    string   `json:"err,omitempty"`
	At     int64    `json:"at"`
	TCP    int      `json:"tcp"`
	UDP    int      `json:"udp"`
	Ifaces []IfaceW `json:"ifaces"`
}

// GPUStateW 是一块卡的区间状态。
type GPUStateW struct {
	Index     int      `json:"index"`
	Name      string   `json:"name"`
	DriverVer string   `json:"driver_ver,omitempty"`
	Util      float64  `json:"util"`
	MemUsed   float64  `json:"mem_used_mib"`
	MemTotal  float64  `json:"mem_total_mib"`
	Power     *float64 `json:"power"` // W; null=缺测
	PowerLim  *float64 `json:"power_lim"`
	Temp      *float64 `json:"temp"` // null=缺测
}

// GPUProcW 是一个占用卡的计算进程。
type GPUProcW struct {
	PID    int     `json:"pid"`
	Name   string  `json:"name"`
	MemMiB float64 `json:"mem_mib"`
}

// GPUPart 是 GPU 段(无卡时整个 gpu 段可缺省; 有卡无 smi 走 Err)。
type GPUPart struct {
	Ready  bool                  `json:"ready"`
	Err    string                `json:"err,omitempty"`
	Driver string                `json:"driver,omitempty"`
	Cuda   string                `json:"cuda,omitempty"`
	States []GPUStateW           `json:"states"`
	HistU  map[string][]float64  `json:"hist_u,omitempty"` // 键=卡序号(字符串)
	HistM  map[string][]float64  `json:"hist_m,omitempty"`
	HistP  map[string][]float64  `json:"hist_p,omitempty"`
	Procs  map[string][]GPUProcW `json:"procs,omitempty"`
}

// Frame 是一份协议帧。full=true 为全量帧(含 history_size 点历史);
// full=false 为增量帧(历史数组字段只带自上一帧以来的新点, 客户端追加)。
type Frame struct {
	Proto       int       `json:"proto"`
	Full        bool      `json:"full"`
	Seq         int64     `json:"seq"` // 帧序号: agent 启动以来单调递增(全量帧也计数); 客户端仅作观测, 重连/回补以 full=true 为准, 不依赖 seq 连续性
	IntervalMS  int64     `json:"interval_ms"`
	WindowSec   float64   `json:"window_sec"` // =history_size×interval, 标签动态换算
	HistorySize int       `json:"history_size"`
	Host        HostInfo  `json:"host"`
	CPU         *CPUPart  `json:"cpu,omitempty"`
	Mem         *MemPart  `json:"mem,omitempty"`
	Disk        *DiskPart `json:"disk,omitempty"`
	Net         *NetPart  `json:"net,omitempty"`
	GPU         *GPUPart  `json:"gpu,omitempty"`
}

// --- NaN ⇄ null 助手 -----------------------------------------------------

// F 把 NaN 转 null, 其余原样(用于 *float64 字段编码)。
func F(v float64) *float64 {
	if math.IsNaN(v) {
		return nil
	}
	return &v
}

// Fv 解回 float64; nil → NaN(渲染 –)。
func Fv(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

func milli(t time.Time) int64 { return t.UnixNano() / int64(time.Millisecond) }
