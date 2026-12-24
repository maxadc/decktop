package net

import (
	"regexp"
	"strconv"
	"strings"
)

// counters 是 /proc/net/dev 单行里做区间速率的累计字节数。
type counters struct {
	rxBytes, txBytes uint64
}

type ifaceCounters struct {
	name string
	counters
}

// parseNetDev 按文件原始顺序解析网卡计数(内核按 ifindex 序, 顺序稳定,
// 表格排序直接沿用, 不按指标动态排)。列布局(冒号后 0 基): rx_bytes(0) tx_bytes(8)。
// 两行表头无冒号自然跳过。
func parseNetDev(data string) []ifaceCounters {
	var out []ifaceCounters
	for _, ln := range strings.Split(data, "\n") {
		i := strings.Index(ln, ":")
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(ln[:i])
		f := strings.Fields(ln[i+1:])
		if name == "" || len(f) < 9 {
			continue
		}
		u := func(k int) uint64 {
			v, _ := strconv.ParseUint(f[k], 10, 64)
			return v
		}
		out = append(out, ifaceCounters{name: name, counters: counters{rxBytes: u(0), txBytes: u(8)}})
	}
	return out
}

// 显示白名单(PRD §3.1): 物理网卡恒显示 + tun/tap/wg/bond;
// 其余(lo/docker*/veth*/br-*/virbr*/kube*/cni*/flannel*/sit*/ifb*/gre*)隐藏。
var (
	physicalRe = regexp.MustCompile(`^(en|eth|wl|wwan|ib)[a-zA-Z0-9._-]*$`)
	tunnelRe   = regexp.MustCompile(`^(tun|tap|wg|bond)\d+$`)
)

func visible(name string) bool {
	return physicalRe.MatchString(name) || tunnelRe.MatchString(name)
}

// rate 下/上行字节速率(字节/秒); 计数器变小(接口重建)按 0 处理。
func rate(prev, cur counters, dtSec float64) (rbps, tbps float64) {
	if cur.rxBytes > prev.rxBytes {
		rbps = float64(cur.rxBytes-prev.rxBytes) / dtSec
	}
	if cur.txBytes > prev.txBytes {
		tbps = float64(cur.txBytes-prev.txBytes) / dtSec
	}
	return
}

// countSockets 统计 /proc/net/{tcp,udp} 的条目数(首行表头除外)。
func countSockets(data string) int {
	n := 0
	lines := strings.Split(data, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			n++
		}
	}
	return n
}
