//go:build linux

// P1 windows-platform-prd(GWT-W1/W3/W10): Linux 采集原样保留, 只加 build tag;
// 与 disk_windows.go 导出 API(NewMonitor/Run)一一对应, UI 调用点不改。
package disk

import (
	"context"
	"decktop/internal/i18n"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Monitor 周期性读 procfs/sysfs 做差分采样, 同 gpu.Monitor 的模式。
type Monitor struct {
	historySize int
	procRoot    string // 便于单测注入
	sysRoot     string

	models    map[string]string   // 型号只读一次
	prev      map[string]counters // 上一帧累计计数
	prevTime  time.Time
	lastDisks []Disk // 最近一次成功的指标(读取失败时沿用)
	hist      map[string][]float64
	rates     map[string][]RatePoint
	temps     map[string]float64 // hwmon 盘温度(块名→°C)
	lastErr   string
}

// NewMonitor 创建采集器, historySize 为每盘曲线保留点数。
func NewMonitor(historySize int) *Monitor {
	return &Monitor{
		historySize: historySize,
		procRoot:    "/proc",
		sysRoot:     "/sys",
		models:      map[string]string{},
		prev:        map[string]counters{},
		hist:        map[string][]float64{},
		rates:       map[string][]RatePoint{},
	}
}

// Run 阻塞循环采样, ctx 取消时退出。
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
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "diskstats"))
	if err != nil {
		m.lastErr = "读取 diskstats 失败: " + err.Error()
		return
	}
	mounts := m.mounts()
	m.temps = probeDiskTemps(m.sysRoot)
	cur := parseDiskstats(string(raw))

	now := time.Now()
	dt := now.Sub(m.prevTime).Seconds()

	var disks []Disk
	for name, c := range cur {
		if !isPhysical(name) && !isMD(name) {
			continue // 物理盘 + Linux 软件 RAID 阵列(md*)
		}
		d := Disk{Name: name, Model: m.model(name), Mount: pickMount(mounts, name), RespMs: nan, Temp: nan}
		if p, ok := m.prev[name]; ok && dt > 0 {
			mt := diff(p, c, dt)
			d.BusyPct, d.RespMs, d.RBps, d.WBps = mt.BusyPct, mt.RespMs, mt.RBps, mt.WBps
			m.hist[name] = trimOldest(append(m.hist[name], mt.BusyPct), m.historySize)
			// 读/写速率历史与活动%同池留存, 点带采样时刻供"5s均"墙上时间窗
			m.rates[name] = trimOldest(append(m.rates[name],
				RatePoint{At: now, RBps: mt.RBps, WBps: mt.WBps}), m.historySize)
		}
		if t, ok := m.temps[name]; ok {
			d.Temp = t
		}
		disks = append(disks, d)
	}
	if len(disks) == 0 {
		m.lastErr = ""
		m.prev, m.prevTime = cur, now
		return
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })

	m.lastDisks, m.prev, m.prevTime, m.lastErr = disks, cur, now, ""
}

func (m *Monitor) mounts() []mountEntry {
	raw, err := os.ReadFile(filepath.Join(m.procRoot, "mounts"))
	if err != nil {
		return nil
	}
	return parseMounts(string(raw))
}

// model 读 /sys/block/<dev>/device/model, 失败缓存空串(显示 –)。
// 软件 RAID 阵列无 device/model, 改标"软阵列 <level>"(level 取 sysfs md/level)。
func (m *Monitor) model(name string) string {
	if s, ok := m.models[name]; ok {
		return s
	}
	s := ""
	if isMD(name) {
		s = i18n.T("io.raid")
		if raw, err := os.ReadFile(filepath.Join(m.sysRoot, "block", name, "md", "level")); err == nil {
			if lv := strings.TrimSpace(string(raw)); lv != "" {
				s += " " + lv
			}
		}
	} else if raw, err := os.ReadFile(filepath.Join(m.sysRoot, "block", name, "device", "model")); err == nil {
		s = strings.TrimSpace(string(raw))
	}
	m.models[name] = s
	return s
}

// probeDiskTemps 经 hwmon 探测盘温度: name 以 nvme 开头的 hwmon 项对应其控制器的
// 命名空间(块名 <ctrl>n<k>); SATA 无 sysfs 温度源 → 缺测 NaN(渲染 –)。
func probeDiskTemps(sysRoot string) map[string]float64 {
	out := map[string]float64{}
	hwmons, err := os.ReadDir(filepath.Join(sysRoot, "class", "hwmon"))
	if err != nil {
		return out
	}
	blocks, err := os.ReadDir(filepath.Join(sysRoot, "block"))
	if err != nil {
		return out
	}
	for _, d := range hwmons {
		raw, err := os.ReadFile(filepath.Join(sysRoot, "class/hwmon", d.Name(), "name"))
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(raw)), "nvme") {
			continue
		}
		v, err := os.ReadFile(filepath.Join(sysRoot, "class/hwmon", d.Name(), "temp1_input"))
		if err != nil {
			continue
		}
		milli, err := strconv.ParseFloat(strings.TrimSpace(string(v)), 64)
		if err != nil || milli <= 0 {
			continue
		}
		ctrl := strings.TrimSpace(string(raw))
		if link, err := os.Readlink(filepath.Join(sysRoot, "class/hwmon", d.Name(), "device")); err == nil {
			if b := filepath.Base(link); b != "" && b != "." && b != "/" {
				ctrl = b
			}
		}
		for _, b := range blocks {
			if strings.HasPrefix(b.Name(), ctrl+"n") {
				out[b.Name()] = milli / 1000
			}
		}
	}
	return out
}

func (m *Monitor) snapshot() Snapshot {
	s := Snapshot{
		At:    time.Now(),
		Disks: m.lastDisks,
		Hist:  map[string][]float64{},
		Rates: map[string][]RatePoint{},
		Err:   m.lastErr,
	}
	for k, v := range m.hist {
		s.Hist[k] = append([]float64(nil), v...)
	}
	for k, v := range m.rates {
		s.Rates[k] = append([]RatePoint(nil), v...)
	}
	s.Ready = len(m.lastDisks) > 0 && len(m.hist[m.lastDisks[0].Name]) > 0
	finalizeDiskDeriv(s.Disks, s.Rates)
	return s
}
