// Package gpu 周期采集 GPU 状态并维护历史曲线。
// NVIDIA 走 nvidia-smi; 其他厂商(AMD/Intel)走平台后端:
// Linux 读 DRM sysfs(alt_linux.go), Windows 走 PDH 计数器(alt_windows.go)。
package gpu

import (
	"context"
	"encoding/csv"
	"math"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// State 是一块卡的当前状态。
type State struct {
	Index     int
	Name      string
	DriverVer string
	Util      float64 // GPU 利用率 %
	MemUsed   float64 // MiB
	MemTotal  float64 // MiB
	Power     float64 // W
	PowerLim  float64 // W
	Temp      float64 // °C; NaN = 缺测([N/A])
}

// Proc 是一个占用卡的计算进程(名字读 /proc/<pid>/comm)。
type Proc struct {
	PID    int
	Name   string
	MemMiB float64 // 区间占用显存 MiB
}

// MemUsedGiB / MemTotalGiB 换算为 GiB 显示。
func (s State) MemUsedGiB() float64  { return s.MemUsed / 1024 }
func (s State) MemTotalGiB() float64 { return s.MemTotal / 1024 }

// Snapshot 是一份不可变的渲染视图，附带历史曲线。
type Snapshot struct {
	At     time.Time
	Driver string
	Cuda   string
	States []State
	HistP  map[int][]float64 // 功率历史, W
	HistM  map[int][]float64 // 显存历史, GiB
	HistU  map[int][]float64 // 利用率历史, 0-100
	Procs  map[int][]Proc    // 每卡计算进程, 显存降序
	Err    string
	Ready  bool // 至少成功采样过一帧
}

// HasData 报告快照里是否有至少一块卡。
func (s Snapshot) HasData() bool { return len(s.States) > 0 }

// Available 报告有没有可用的 GPU 采集后端: $PATH 里有 nvidia-smi,
// 或平台 altSource 探测到非 NVIDIA 卡(Linux sysfs / Windows PDH 计数器)。
// UI 用它决定 gpu Tab 是否可见: 都没有时该页只剩一句报错, 不如隐藏,
// 让 cpu 成为第一个 Tab。
func Available() bool {
	if _, err := exec.LookPath("nvidia-smi"); err == nil {
		return true
	}
	return altAvailable()
}

// altSource 是非 NVIDIA 卡的后端注入点。sampleAlt 返回该后端看到的卡
// (Index 用后端自身编号, Monitor 合并时负责去碰撞)与每卡进程表
// (Name 留空, Monitor 统一补进程名)。无卡返回 nil 且 err==nil;
// 后端不可用/出错返回 err。生产实现见 alt_linux.go(sysfs)与
// alt_windows.go(PDH); 其他平台回落为 nil。
type altSource interface {
	sampleAlt() ([]State, map[int][]Proc, error)
}

var cudaRe = regexp.MustCompile(`CUDA (?:UMD )?Version:\s*([0-9.]+)`)

const queryFields = "index,name,driver_version,utilization.gpu,memory.used,memory.total,power.draw,power.limit,temperature.gpu,gpu_uuid"

const procFields = "pid,gpu_uuid,used_gpu_memory"

// Monitor 周期性采样并把新快照发进 channel。
type Monitor struct {
	historySize int
	states      map[int]*State
	histP       map[int][]float64
	histM       map[int][]float64
	histU       map[int][]float64
	procs       map[int][]Proc
	uuid2idx    map[string]int
	cuda        string
	lastErr     string
	ready       bool

	// smi 是 nvidia-smi 调用注入点(单测塞假命令, 不依赖真机)。
	smi func(args ...string) ([]byte, error)
	// procRoot 是 /proc 注入点(进程名读 <root>/<pid>/comm)。
	procRoot string
	// alt 是非 NVIDIA 卡后端(amd/intel), nil = 无此平台后端。
	alt altSource
}

// NewMonitor 创建采集器，historySize 为每条曲线保留的点数。
func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		states:      map[int]*State{},
		histP:       map[int][]float64{},
		histM:       map[int][]float64{},
		histU:       map[int][]float64{},
		procs:       map[int][]Proc{},
		uuid2idx:    map[string]int{},
		smi:         execSmi,
		procRoot:    "/proc",
		alt:         newAltSource(),
	}
}

func execSmi(args ...string) ([]byte, error) {
	return exec.Command("nvidia-smi", args...).CombinedOutput()
}

// Run 阻塞循环采样，每次向 out 发送一份新快照，ctx 取消时退出。
func (m *Monitor) Run(ctx context.Context, interval time.Duration, out chan<- Snapshot) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		m.sample()
		out <- m.snapshot()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Monitor) sample() {
	var errs []string
	nvMax := -1
	out, err := m.smi("--query-gpu="+queryFields, "--format=csv,noheader,nounits")
	switch {
	case err != nil:
		msg := strings.TrimSpace(string(out)) // 报错文字多在 stderr
		if msg == "" {
			msg = err.Error()
		}
		errs = append(errs, msg)
	default:
		rows, cerr := csv.NewReader(strings.NewReader(string(out))).ReadAll()
		if cerr != nil {
			errs = append(errs, cerr.Error())
		} else {
			m.ready = true
			if m.cuda == "" {
				m.cuda = m.queryCuda()
			}
			seen := map[int]bool{}
			for _, r := range rows {
				if len(r) < 10 {
					continue
				}
				idx, _ := strconv.Atoi(strings.TrimSpace(r[0]))
				uuid := strings.TrimSpace(r[9])
				if uuid != "" {
					m.uuid2idx[uuid] = idx
				}
				st := &State{
					Index:     idx,
					Name:      strings.TrimSpace(r[1]),
					DriverVer: strings.TrimSpace(r[2]),
					Util:      parseF(r[3]),
					MemUsed:   parseF(r[4]),
					MemTotal:  parseF(r[5]),
					Power:     parseF(r[6]),
					PowerLim:  parseF(r[7]),
					Temp:      parseTemp(r[8]),
				}
				m.states[idx] = st
				m.histP[idx] = trimOldest(append(m.histP[idx], st.Power), m.historySize)
				m.histM[idx] = trimOldest(append(m.histM[idx], st.MemUsedGiB()), m.historySize)
				m.histU[idx] = trimOldest(append(m.histU[idx], st.Util), m.historySize)
				seen[idx] = true
				if idx > nvMax {
					nvMax = idx
				}
			}
			for idx := range m.states {
				if !seen[idx] {
					delete(m.states, idx)
					delete(m.histP, idx)
					delete(m.histM, idx)
					delete(m.histU, idx)
					delete(m.procs, idx)
				}
			}
			m.sampleProcs()
		}
	}
	// 非 NVIDIA 后端(amdgpu/i915 sysfs 或 Windows PDH)。
	// 与 nvidia 卡并存时索引偏移 nvMax+1 防碰撞; smi 失败不影响此路径。
	if m.alt != nil {
		ast, aprocs, aerr := m.alt.sampleAlt()
		if aerr != nil {
			errs = append(errs, aerr.Error())
		} else {
			for i := range ast {
				st := ast[i]
				origIdx := st.Index
				idx := origIdx
				if nvMax >= 0 {
					idx += nvMax + 1
				}
				st.Index = idx
				m.states[idx] = &st
				m.histP[idx] = trimOldest(append(m.histP[idx], st.Power), m.historySize)
				m.histM[idx] = trimOldest(append(m.histM[idx], st.MemUsedGiB()), m.historySize)
				m.histU[idx] = trimOldest(append(m.histU[idx], st.Util), m.historySize)
				if ps := aprocs[origIdx]; len(ps) > 0 {
					m.procs[idx] = m.resolveProcNames(ps)
				}
				m.ready = true
			}
		}
	}
	m.lastErr = strings.Join(errs, "; ")
}

// resolveProcNames 给进程表补名字(读 /proc 或映像名)并按显存降序。
func (m *Monitor) resolveProcNames(ps []Proc) []Proc {
	for i := range ps {
		if ps[i].Name == "" {
			ps[i].Name = m.procName(ps[i].PID)
		}
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].MemMiB > ps[j].MemMiB })
	return ps
}

// sampleProcs 查计算进程并挂到对应卡; 失败静默(进程表是增补节, 不拖垮整页)。
func (m *Monitor) sampleProcs() {
	out, err := m.smi("--query-compute-apps="+procFields, "--format=csv,noheader,nounits")
	if err != nil {
		m.procs = map[int][]Proc{}
		return
	}
	rows, err := csv.NewReader(strings.NewReader(string(out))).ReadAll()
	if err != nil {
		m.procs = map[int][]Proc{}
		return
	}
	procs := map[int][]Proc{}
	for _, r := range rows {
		if len(r) < 3 {
			continue
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(r[0]))
		idx, ok := m.uuid2idx[strings.TrimSpace(r[1])]
		if !ok {
			continue
		}
		procs[idx] = append(procs[idx], Proc{
			PID:    pid,
			Name:   m.procName(pid),
			MemMiB: parseF(r[2]),
		})
	}
	for idx, ps := range procs {
		sort.SliceStable(ps, func(i, j int) bool { return ps[i].MemMiB > ps[j].MemMiB })
		procs[idx] = ps
	}
	m.procs = procs
}

// procName 的平台实现在 gpu_linux.go(/proc/<pid>/comm)与
// gpu_windows.go(QueryFullProcessImageName), 签名一致: procName(pid int) string。

func (m *Monitor) snapshot() Snapshot {
	snap := Snapshot{At: time.Now(), Cuda: m.cuda, Err: m.lastErr, Ready: m.ready,
		HistP: map[int][]float64{}, HistM: map[int][]float64{},
		HistU: map[int][]float64{}, Procs: map[int][]Proc{}}
	idxs := make([]int, 0, len(m.states))
	for k := range m.states {
		idxs = append(idxs, k)
	}
	sort.Ints(idxs)
	for _, i := range idxs {
		st := *m.states[i]
		snap.States = append(snap.States, st)
		if snap.Driver == "" {
			snap.Driver = st.DriverVer
		}
		snap.HistP[i] = append([]float64(nil), m.histP[i]...)
		snap.HistM[i] = append([]float64(nil), m.histM[i]...)
		snap.HistU[i] = append([]float64(nil), m.histU[i]...)
		snap.Procs[i] = append([]Proc(nil), m.procs[i]...)
	}
	return snap
}

func (m *Monitor) queryCuda() string {
	out, err := m.smi()
	if err != nil {
		return ""
	}
	if mm := cudaRe.FindStringSubmatch(string(out)); mm != nil {
		return mm[1]
	}
	return ""
}

func parseF(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil { // "[N/A]" / "Not Supported" 等
		return 0
	}
	return v
}

// parseTemp 温度专用: 不可解析([N/A])返回 NaN, 渲染 `–` 而非 0。
func parseTemp(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return math.NaN()
	}
	return v
}

// trimOldest 丢弃最旧元素，只保留最近 size 个。
func trimOldest(v []float64, size int) []float64 {
	if n := len(v); n > size {
		return v[n-size:]
	}
	return v
}
