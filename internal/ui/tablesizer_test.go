package ui

import (
	"strings"
	"testing"

	"decktop/internal/disk"
	"decktop/internal/net"
)

// TestDeviceTablesStickyWidth io/net 表格列边界跨秒零移动:
// io 第二秒活动%/速率档位突变、net 第二秒 IP 变长且新增长网卡名 ——
// 同一 sizer 两帧对比, 数值列起点不得移动(已批 A 粘滞策略)。
func TestDeviceTablesStickyWidth(t *testing.T) {
	var ioSizer, netSizer tableSizer

	disks1 := []disk.Disk{
		{Name: "nvme0n1", Model: "WD_BLACK SN850X", Mount: "/", BusyPct: 3, RespMs: 0.4, RBps: 500, WBps: 900},
		{Name: "sda", Model: "ST1000DM010", Mount: "/data", BusyPct: 1, RespMs: 8.2, RBps: 1200, WBps: 0},
	}
	disks2 := []disk.Disk{ // 内容大变: 高活动/GB 级速率/长响应
		{Name: "nvme0n1", Model: "WD_BLACK SN850X", Mount: "/", BusyPct: 100, RespMs: 1234.5, RBps: 3.2e9, WBps: 2.8e9},
		{Name: "sda", Model: "ST1000DM010", Mount: "/data", BusyPct: 97, RespMs: 41.9, RBps: 9.9e8, WBps: 5.1e7},
	}
	// 预热: 先用"最宽历史"帧抬升粘滞宽(爬坡只发生在最初几帧), 再对比
	ioTableLines(disks2, true, 100, &ioSizer)
	a := ioTableLines(disks1, true, 100, &ioSizer)
	b := ioTableLines(disks2, true, 100, &ioSizer)
	for i := range a {
		for _, probe := range []string{"活动", "WD_BLACK SN850X", "ST1000DM010"} {
			if na, nb := strings.Index(a[i], probe), strings.Index(b[i], probe); na >= 0 && na != nb {
				t.Fatalf("io 帧%d probe %q 列位置 %d → %d\nA: %q\nB: %q", i, probe, na, nb, a[i], b[i])
			}
		}
		if na, nb := strings.Index(a[i], "读速"), strings.Index(b[i], "读速"); na != nb {
			t.Fatalf("io 帧%d 表头横移 %d → %d", i, na, nb)
		}
	}

	nifs1 := []net.Iface{{Name: "eth0", IP: "192.0.2.50", RBps: 1e5, TBps: 2e4}}
	nifs2 := []net.Iface{ // 新增长名网卡 + IPv6 + GB 级速率
		{Name: "eth0", IP: "fe80::dead:beef:cafe:1984", RBps: 8.7e8, TBps: 6.5e7},
		{Name: "docker-overlay-if01", IP: "172.20.0.1", RBps: 0, TBps: 0},
	}
	netTableLines(nifs2, true, 100, &netSizer) // 预热: 最长 IP/网卡名先锁定粘滞宽
	c := netTableLines(nifs1, true, 100, &netSizer)
	d := netTableLines(nifs2, true, 100, &netSizer)
	if na, nb := strings.Index(c[0], "下行"), strings.Index(d[0], "下行"); na != nb {
		t.Fatalf("net 表头横移 %d → %d\nA: %q\nB: %q", na, nb, c[0], d[0])
	}
	if !strings.Contains(d[1], "fe80::") || !strings.Contains(d[1], "MB/s") {
		t.Fatalf("net 帧1 内容缺失: %q", d[1])
	}
}
