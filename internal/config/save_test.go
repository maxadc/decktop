// 运行时主机持久化(config. SaveHosts) round-trip 与"其它字段/注释保留"单测。
package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSaveHostsRoundTripPreservesOthers(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yml")
	orig := `# 顶部注释: 保留我
interval: 2s
history_size: 60   # 行尾注释
mode: bar
commands:
  - name: sh
    cmd: /bin/sh
agent:
  listen: "127.0.0.1:7575"
  token: abc
hosts:
  - name: old
    addr: "http://1.1.1.1:7575"
`
	if err := os.WriteFile(p, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	want := []Host{
		{Name: "node-a", Addr: "http://192.0.2.150:7575", Token: "SECRET"},
		{Name: "box", Addr: "http://192.0.2.50:7575"},
	}
	if err := SaveHosts(p, want); err != nil {
		t.Fatalf("SaveHosts: %v", err)
	}
	raw, _ := os.ReadFile(p)
	s := string(raw)
	// 其它字段/注释保留
	for _, keep := range []string{"# 顶部注释: 保留我", "行尾注释", "interval: 2s", "history_size: 60", "mode: bar", "cmd: /bin/sh", "token: abc"} {
		if !strings.Contains(s, keep) {
			t.Fatalf("写回丢字段/注释 %q: %s", keep, s)
		}
	}
	if strings.Contains(s, "1.1.1.1") {
		t.Fatalf("旧 hosts 条目未替换: %s", s)
	}
	// 权限 0600(含 token); Windows 不按 POSIX 权限位生效, 跳过
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("文件权限应 0600, got %v err=%v", st.Mode().Perm(), err)
		}
	}
	// Load round-trip
	cfg, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.Hosts) != 2 || cfg.Hosts[0] != want[0] || cfg.Hosts[1] != want[1] {
		t.Fatalf("hosts round-trip 错: %+v", cfg.Hosts)
	}
	if cfg.Interval.Duration.String() != "2s" || cfg.Mode != "bar" || len(cfg.Commands) != 1 {
		t.Fatalf("其它字段丢了: %+v", cfg)
	}
	// 再存一次空列表 → hosts: [] 且 Load 后空
	if err := SaveHosts(p, nil); err != nil {
		t.Fatalf("SaveHosts(nil): %v", err)
	}
	cfg2, err := Load(p)
	if err != nil || len(cfg2.Hosts) != 0 {
		t.Fatalf("空 hosts round-trip: %v %+v", err, cfg2.Hosts)
	}
}

// 配置文件不存在: 新建(只有 hosts 段), 可被 Load 读回。
func TestSaveHostsCreatesFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.yml")
	want := []Host{{Name: "a", Addr: "http://h:7575", Token: "t"}}
	if err := SaveHosts(p, want); err != nil {
		t.Fatalf("SaveHosts: %v", err)
	}
	cfg, err := Load(p)
	if err != nil || len(cfg.Hosts) != 1 || cfg.Hosts[0] != want[0] {
		t.Fatalf("新建文件 round-trip 错: %v %+v", err, cfg.Hosts)
	}
	if cfg.Interval.Duration.String() != "1s" || cfg.Agent.Listen != "127.0.0.1:7575" {
		t.Fatalf("默认值未生效: %+v", cfg)
	}
}
