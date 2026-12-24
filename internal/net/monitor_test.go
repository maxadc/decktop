//go:build linux

package net

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeProc(t *testing.T, dir, dev, tcp, udp string) string {
	t.Helper()
	root := filepath.Join(dir, "proc", "net")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"dev": dev, "tcp": tcp, "udp": udp} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sysRoot := filepath.Join(dir, "sys")
	for n, state := range map[string]string{"eno1": "up", "wlp7s0": "down", "tun0": "unknown"} {
		d := filepath.Join(sysRoot, "class", "net", n)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "operstate"), []byte(state), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "proc")
}

func fakeAddrs() []AddrInfo {
	return []AddrInfo{
		{Name: "lo", V4: []string{"127.0.0.1"}},
		{Name: "eno1", V4: []string{"192.0.2.154"}, V6: []string{"2001:db8::a2ad", "2001:db8::1"}},
		{Name: "wlp7s0"},
		{Name: "tun0", V4: []string{"198.51.100.254"}},
	}
}

func TestMonitorTwoFrames(t *testing.T) {
	dir := t.TempDir()
	dev1 := " lo: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n eno1: 1000 10 0 0 0 0 0 0 2000 20 0 0 0 0 0 0\n wlp7s0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n tun0: 5 5 0 0 0 0 0 0 5 5 0 0 0 0 0 0\n veth9: 7 7 0 0 0 0 0 0 7 7 0 0 0 0 0 0\n"
	m := NewMonitor(120)
	m.procRoot = writeProc(t, dir, dev1, "sl\n0: x\n1: y\n", "sl\n0: z\n")
	m.sysRoot = filepath.Join(dir, "sys")
	m.addrs = fakeAddrs

	m.sample()
	s1 := m.snapshot()
	if s1.Ready {
		t.Fatal("首帧不应 Ready")
	}

	m.prevTime = time.Now().Add(-2 * time.Second)
	dev2 := " lo: 2 2 0 0 0 0 0 0 2 2 0 0 0 0 0 0\n eno1: 1048576 100 0 0 0 0 0 0 4096 40 0 0 0 0 0 0\n wlp7s0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n tun0: 6 6 0 0 0 0 0 0 6 6 0 0 0 0 0 0\n veth9: 8 8 0 0 0 0 0 0 8 8 0 0 0 0 0 0\n"
	if err := os.WriteFile(filepath.Join(m.procRoot, "net", "dev"), []byte(dev2), 0o644); err != nil {
		t.Fatal(err)
	}
	m.sample()
	s2 := m.snapshot()
	if !s2.Ready {
		t.Fatal("第二帧应 Ready")
	}
	if len(s2.Ifaces) != 3 {
		t.Fatalf("应只剩 3 块可见网卡(lo/veth 被过滤), got %d: %+v", len(s2.Ifaces), s2.Ifaces)
	}
	// 枚举序保留: eno1, wlp7s0, tun0
	if s2.Ifaces[0].Name != "eno1" || s2.Ifaces[1].Name != "wlp7s0" || s2.Ifaces[2].Name != "tun0" {
		t.Fatalf("顺序错误: %+v", s2.Ifaces)
	}
	e := s2.Ifaces[0]
	if e.RBps < (1048576-1000)/2*0.9 || e.RBps > (1048576-1000)/2*1.1 {
		t.Errorf("eno1 下行速率异常: %v", e.RBps)
	}
	if e.TBps <= 0 {
		t.Errorf("eno1 上行应非零: %v", e.TBps)
	}
	if e.Down || e.IP != "192.0.2.154" {
		t.Errorf("eno1 状态/IP 错误: %+v", e)
	}
	if !s2.Ifaces[1].Down {
		t.Errorf("wlp7s0 operstate=down 应标记 Down")
	}
	if s2.Ifaces[1].IP != "" {
		t.Errorf("无 IP 应为空串, got %q", s2.Ifaces[1].IP)
	}
	if s2.Ifaces[2].Down {
		t.Errorf("tun0 operstate=unknown 不算 Down")
	}
	if s2.TCP != 2 || s2.UDP != 1 {
		t.Errorf("连接数错误: TCP=%d UDP=%d", s2.TCP, s2.UDP)
	}
	if len(s2.HistRX["eno1"]) != 1 {
		t.Errorf("历史应 1 点: %+v", s2.HistRX)
	}
	// 速率点必须带采样时刻(信息带"5s均"墙上时间窗的数据前置)
	if p := s2.HistRX["eno1"][0]; p.At.IsZero() || p.Bps <= 0 {
		t.Errorf("速率点应带采样时刻与非零速率: %+v", p)
	}
}

func TestMonitorDefaultSelectionHint(t *testing.T) {
	// UI 依赖: 快照里须能区分 UP 网卡(FirstUp 辅助)
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeProc(t, dir, " eno1: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n wlp7s0: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n", "", "")
	m.sysRoot = filepath.Join(dir, "sys")
	m.addrs = fakeAddrs
	m.sample()
	s := m.snapshot()
	if s.HasData() && s.FirstUp() < 0 {
		t.Fatal("有 UP 网卡时 FirstUp 应 >= 0")
	}
}

func TestMonitorReadErrorKeepsLast(t *testing.T) {
	dir := t.TempDir()
	m := NewMonitor(120)
	m.procRoot = writeProc(t, dir, " eno1: 1 1 0 0 0 0 0 0 1 1 0 0 0 0 0 0\n", "", "")
	m.sysRoot = filepath.Join(dir, "sys")
	m.addrs = fakeAddrs
	m.sample()
	if err := os.RemoveAll(m.procRoot); err != nil {
		t.Fatal(err)
	}
	m.sample()
	s := m.snapshot()
	if s.Err == "" || !s.HasData() {
		t.Fatalf("读失败应带 Err 且沿用旧值: %+v", s)
	}
}
