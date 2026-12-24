package net

import (
	"testing"
)

const devFixture = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 124366820  328756    0    0    0     0          0         0 124366820  328756    0    0    0     0       0          0
  eno1: 129509040  418157    0 1295    0     0          0       156 236810191  664230    0    0    0     0       0          0
 wlp7s0:       0       0    0    0    0     0          0         0        0       0    0    2    0     0       0          0
  tun0: 5838901   90564    0    0    0     0          0         0 44584548  155847    0    0    0     0       0          0
veth12ab: 111   11    0    0    0     0          0         0 222  22    0    0    0     0       0          0
docker0: 333   33    0    0    0     0          0         0 444  44    0    0    0     0       0          0
`

func TestParseNetDevPreservesOrder(t *testing.T) {
	es := parseNetDev(devFixture)
	names := make([]string, len(es))
	for i, e := range es {
		names[i] = e.name
	}
	want := []string{"lo", "eno1", "wlp7s0", "tun0", "veth12ab", "docker0"}
	if len(names) != len(want) {
		t.Fatalf("顺序/数量不符: %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("须保持 procfs 枚举序: want %v got %v", want, names)
		}
	}
	if es[1].rxBytes != 129509040 || es[1].txBytes != 236810191 {
		t.Errorf("eno1 计数错误: %+v", es[1])
	}
}

func TestVisible(t *testing.T) {
	show := []string{"eno1", "eth0", "wlp7s0", "wwan0", "tun0", "tap1", "wg0", "bond0", "enp3s0", "enx112233445566"}
	hide := []string{"lo", "veth12ab", "docker0", "br-3344ff", "virbr0", "kube-ipvs0", "cni0", "flannel.1", "sit0", "ifb0", "gre0", "erspan0"}
	for _, n := range show {
		if !visible(n) {
			t.Errorf("应显示: %s", n)
		}
	}
	for _, n := range hide {
		if visible(n) {
			t.Errorf("应隐藏: %s", n)
		}
	}
}

func TestNetRate(t *testing.T) {
	prev := counters{rxBytes: 1000, txBytes: 2000}
	cur := counters{rxBytes: 1000 + 1024*1024, txBytes: 2000 + 512*1024}
	r, t_ := rate(prev, cur, 2.0)
	if r != 1024*1024/2 || t_ != 512*1024/2 {
		t.Fatalf("速率错误: %v %v", r, t_)
	}
	// 计数器回绕按 0 处理
	r, t_ = rate(cur, counters{rxBytes: 10, txBytes: 10}, 2.0)
	if r != 0 || t_ != 0 {
		t.Fatalf("回绕应归零: %v %v", r, t_)
	}
}

func TestCountSockets(t *testing.T) {
	tcp := `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:9B33 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 12345 1 0000000000000000 100 0 0 10 0
   1: 020011AC:8E6E 10FA310A:0050 01 00000000:00000000 00:00000000 00000000  1000        0 6789 2 0000000000000000 20 4 30 10 -1
`
	if got := countSockets(tcp); got != 2 {
		t.Fatalf("应排除表头计数 2, got %d", got)
	}
	if got := countSockets(""); got != 0 {
		t.Fatalf("空文件应 0, got %d", got)
	}
}
