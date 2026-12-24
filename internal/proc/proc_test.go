//go:build linux

package proc

import (
	"os"
	"path/filepath"
	"testing"
)

func writePID(t *testing.T, root, pid, stat, statm string) {
	t.Helper()
	d := filepath.Join(root, pid)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "statm"), []byte(statm), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanBasics(t *testing.T) {
	root := t.TempDir()
	writePID(t, root, "1",
		"1 (systemd) S 0 1 1 0 -1 4194560 19365 0 112 921 14 44 324 281 20 0 1 0 6 23000 1523470336",
		"1523470 2495 291 0 0 0 0")
	writePID(t, root, "4321",
		"4321 (my app (x)) R 4000 4321 4000 0 -1 4194304 100 0 0 0 700 300 0 0 20 0 1 0 123 456 0",
		"1000 500 100 0 0 0 0")
	// 非数字目录与缺文件目录应被跳过
	if err := os.MkdirAll(filepath.Join(root, "sysrq-trigger"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "9999"), 0o755); err != nil {
		t.Fatal(err)
	}

	ps := Scan(root)
	if len(ps) != 2 {
		t.Fatalf("应只扫到 2 个进程, got %d: %+v", len(ps), ps)
	}
	byID := map[int]Process{}
	for _, p := range ps {
		byID[p.PID] = p
	}
	p1, p2 := byID[1], byID[4321]
	if p1.Name != "systemd" || p1.CPUTicks != 58 || p1.RSSKB == 0 {
		t.Errorf("pid1 解析错误: %+v", p1)
	}
	// comm 含空格与括号: 取第一个 '(' 与最后一个 ')' 之间
	if p2.Name != "my app (x)" {
		t.Errorf("comm 解析错误: %q", p2.Name)
	}
	if p2.CPUTicks != 1000 { // utime 700 + stime 300
		t.Errorf("pid4321 CPU ticks 错误: %d", p2.CPUTicks)
	}
	ps0 := os.Getpagesize()
	if want := uint64(500) * uint64(ps0) / 1024; p2.RSSKB != want {
		t.Errorf("RSS 应为 %d KB, got %d", want, p2.RSSKB)
	}
}

func TestScanMissingStatmKeepsZeroRSS(t *testing.T) {
	root := t.TempDir()
	writePID(t, root, "7", "7 (p) S 0 0 0 0 0 0 0 0 0 0 5 5 0 0 20 0 1 0 1 1 0", "x")
	if err := os.Remove(filepath.Join(root, "7", "statm")); err != nil {
		t.Fatal(err)
	}
	ps := Scan(root)
	if len(ps) != 1 || ps[0].RSSKB != 0 || ps[0].CPUTicks != 10 {
		t.Fatalf("statm 缺失应保留进程且 RSS=0: %+v", ps)
	}
}
