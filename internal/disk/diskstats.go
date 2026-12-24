package disk

import (
	"regexp"
	"strconv"
	"strings"
)

// counters 是 /proc/diskstats 单行里做增量计算所需的累计字段。
type counters struct {
	rOps, rSect, rMs uint64
	wOps, wSect, wMs uint64
	busyMs           uint64 // io_ticks(ms): 磁盘繁忙累计时长
}

// Metrics 是两次采样做差得到的一次区间指标(口径等价 iostat %util/await)。
type Metrics struct {
	BusyPct float64 // 区间内繁忙时间占比 0-100
	RespMs  float64 // 平均单 IO 完成耗时(ms); 区间内无 IO 时为 NaN
	RBps    float64 // 读取字节/秒
	WBps    float64 // 写入字节/秒
}

// physicalRe 匹配整块物理盘: sd*/vd*/xvd*(排除 sr0 光驱)、nvmeNnN、mmcblkN。
// 分区(sda1/nvme0n1p1/mmcblk0p1)靠"数字尾巴"排除。
var physicalRe = regexp.MustCompile(`^(([hsv]|xv)d[a-z]+|nvme\d+n\d+|mmcblk\d+)$`)

func isPhysical(name string) bool { return physicalRe.MatchString(name) }

// mdRe 匹配 Linux 软件 RAID 整阵列(md0/md127); 分区 md0p1 不算。
var mdRe = regexp.MustCompile(`^md\d+$`)

func isMD(name string) bool { return mdRe.MatchString(name) }

// parseDiskstats 解析 /proc/diskstats 全文, 返回 设备名→累计计数。
// 字段布局(内核固定, 0 基含 major/minor/name): 3=r_ops 5=r_sect 6=r_ms
// 7=w_ops 9=w_sect 10=w_ms 12=io_ticks(ms 繁忙时长) 13=weighted。
func parseDiskstats(data string) map[string]counters {
	out := map[string]counters{}
	for _, ln := range strings.Split(data, "\n") {
		f := strings.Fields(ln)
		if len(f) < 14 {
			continue
		}
		name := f[2]
		u := func(i int) uint64 {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			return v
		}
		out[name] = counters{
			rOps: u(3), rSect: u(5), rMs: u(6),
			wOps: u(7), wSect: u(9), wMs: u(10),
			busyMs: u(12),
		}
	}
	return out
}

// sub 安全做差: 计数器变小(设备重置/热插拔)时按 0 处理, 避免尖峰。
func sub(a, b uint64) uint64 {
	if b < a {
		return 0
	}
	return b - a
}

// diff 计算 cur-prev 区间指标, dtSec 为实际经过秒数(>0)。
func diff(prev, cur counters, dtSec float64) Metrics {
	dR := sub(prev.rSect, cur.rSect)
	dW := sub(prev.wSect, cur.wSect)
	dOps := sub(prev.rOps, cur.rOps) + sub(prev.wOps, cur.wOps)
	dMs := sub(prev.rMs, cur.rMs) + sub(prev.wMs, cur.wMs)
	m := Metrics{
		RBps: float64(dR) * 512 / dtSec,
		WBps: float64(dW) * 512 / dtSec,
	}
	if dOps > 0 {
		m.RespMs = float64(dMs) / float64(dOps)
	} else {
		m.RespMs = nan
	}
	m.BusyPct = float64(sub(prev.busyMs, cur.busyMs)) / (dtSec * 1000) * 100
	if m.BusyPct > 100 {
		m.BusyPct = 100
	}
	return m
}

// mountEntry 是 /proc/mounts 里一条真实块设备挂载。
type mountEntry struct {
	dev, mount, fstype string
}

// parseMounts 解析挂载表, 只保留 /dev/ 开头的设备行。
func parseMounts(data string) []mountEntry {
	var out []mountEntry
	for _, ln := range strings.Split(data, "\n") {
		f := strings.Fields(ln)
		if len(f) < 3 || !strings.HasPrefix(f[0], "/dev/") {
			continue
		}
		out = append(out, mountEntry{dev: f[0][len("/dev/"):], mount: unescapeMount(f[1]), fstype: f[2]})
	}
	return out
}

// unescapeMount 处理 octal escapes in /proc/mounts (e.g. \040 = space).
func unescapeMount(s string) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s)+1 && i+2 < len(s) &&
			s[i+1] == '0' && s[i+2] >= '0' && s[i+2] <= '7' {
			b.WriteByte(byte((s[i+1]-'0')*8 + (s[i+2] - '0')))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// partRe 判断 devName 是否是 disk 本身或其分区。
var partRe = regexp.MustCompile(`^p?\d+$`)

// pickMount 返回 disk 的挂载点: 自身或分区挂载都算, 多个时取路径最短者;
// swap 与无挂载返回 ""。
func pickMount(mounts []mountEntry, disk string) string {
	best := ""
	for _, m := range mounts {
		if m.fstype == "swap" {
			continue
		}
		rest := ""
		if strings.HasPrefix(m.dev, disk) {
			rest = m.dev[len(disk):]
		}
		if m.dev != disk && !partRe.MatchString(rest) {
			continue
		}
		if best == "" || len(m.mount) < len(best) {
			best = m.mount
		}
	}
	return best
}
