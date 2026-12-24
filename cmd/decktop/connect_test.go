//  新需求 F1 · PRD §3.11 CLI 直连(-connect)/GWT-R15(2026-12-24)。
// 约束对照: 同址幂等去重; 不覆盖已有 token(仅原 token 为空时补); 地址规范化同 NormalizeAddr;
// 落盘走 config.SaveHosts(保注释/原子写/0600); 连不上不阻塞启动(merge 与探测解耦)。
package main

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"decktop/internal/config"
)

func TestParseCLIAcceptsConnect(t *testing.T) {
	o, _, err := parseCLI([]string{"--connect", "192.0.2.12:7575", "-token", "S"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.connect != "192.0.2.12:7575" || o.token != "S" {
		t.Fatalf("got %+v", o)
	}
	// --connect= 等号写法
	o, _, err = parseCLI([]string{"--connect=scheme://host:1"}, io.Discard)
	if err != nil || o.connect != "scheme://host:1" {
		t.Fatalf("eq form: %+v %v", o, err)
	}
	// 与 -h 互不干扰: -h 仍是 ErrHelp
	if _, _, err = parseCLI([]string{"-h"}, io.Discard); err == nil {
		t.Fatal("-h 应返回 ErrHelp")
	}
}

func TestMergeConnectHostIdempotent(t *testing.T) {
	cfg := &config.Config{Hosts: []config.Host{
		{Name: "old", Addr: "http://192.0.2.12:7575", Token: "T1"},
	}}
	// 1) 新地址 → 追加
	changed, err := mergeConnectHost(cfg, "192.0.2.13", "")
	if err != nil || !changed {
		t.Fatalf("append: %v %v", changed, err)
	}
	if len(cfg.Hosts) != 2 || cfg.Hosts[1].Addr != "http://192.0.2.13:7575" || cfg.Hosts[1].Name != "192.0.2.13" {
		t.Fatalf("hosts=%+v", cfg.Hosts)
	}
	// 2) 同址(写法/路径差异不算异址) → 覆盖更新: 给出 -token → 更新 token, 不产生第二条
	changed, err = mergeConnectHost(cfg, "192.0.2.13:7575/x", "T2")
	if err != nil || !changed {
		t.Fatalf("overwrite: %v %v", changed, err)
	}
	if len(cfg.Hosts) != 2 || cfg.Hosts[1].Token != "T2" {
		t.Fatalf("hosts=%+v", cfg.Hosts)
	}
	// 3) 再次同址 + 未给 token → 保留原值, 无变更
	changed, err = mergeConnectHost(cfg, "192.0.2.13", "")
	if err != nil || changed || cfg.Hosts[1].Token != "T2" {
		t.Fatalf("keep-token: %v %v %+v", changed, err, cfg.Hosts[1])
	}
	// 4) 给出不同 token → 覆盖
	changed, err = mergeConnectHost(cfg, "192.0.2.13:7575", "T9")
	if err != nil || !changed || cfg.Hosts[1].Token != "T9" {
		t.Fatalf("token-overwrite: %v %v %+v", changed, err, cfg.Hosts[1])
	}
}

func TestMergeConnectHostTokenFill(t *testing.T) {
	cfg := &config.Config{Hosts: []config.Host{
		{Name: "a", Addr: "http://h:7575", Token: ""},
		{Name: "b", Addr: "http://b:7575", Token: "keep"},
	}}
	// 空 token → 给出则更新(v1.2 覆盖语义)
	if changed, _ := mergeConnectHost(cfg, "h:7575", "new"); !changed || cfg.Hosts[0].Token != "new" {
		t.Fatalf("fill: %+v", cfg.Hosts[0])
	}
	// 已有 token → 给出新值覆盖(v1.2)
	if changed, _ := mergeConnectHost(cfg, "http://h:7575", "other"); !changed || cfg.Hosts[0].Token != "other" {
		t.Fatalf("overwrite: %+v", cfg.Hosts[0])
	}
	if changed, _ := mergeConnectHost(cfg, "b:7575", "other"); !changed || cfg.Hosts[1].Token != "other" {
		t.Fatalf("overwrite b: %+v", cfg.Hosts[1])
	}
	// 非法地址
	if _, err := mergeConnectHost(cfg, "  ", "x"); err == nil {
		t.Fatal("空地址应报错")
	}
}

// 端到端: merge → SaveHosts 落盘(原注释/字段保留) → Load 回来仍有该行。
func TestConnectPersistRoundTrip(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yml")
	os.WriteFile(p, []byte("# 我的配置\ninterval: 2s\nmode: line # 行尾注释\nhosts:\n  - name: keep\n    addr: \"http://k:7575\"\n    token: KT\n"), 0o600)
	cfg, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := mergeConnectHost(&cfg, "192.0.2.7", "CT"); err != nil || !changed {
		t.Fatalf("merge: %v %v", changed, err)
	}
	if err := config.SaveHosts(p, cfg.Hosts); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" { // Windows 不按 POSIX 权限位生效
		st, _ := os.Stat(p)
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("perm=%v", st.Mode().Perm())
		}
	}
	cfg2, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg2.Hosts) != 2 || cfg2.Hosts[1].Addr != "http://192.0.2.7:7575" || cfg2.Hosts[1].Token != "CT" {
		t.Fatalf("reload=%+v", cfg2.Hosts)
	}
	data, _ := os.ReadFile(p)
	if !strings.Contains(string(data), "# 我的配置") || !strings.Contains(string(data), "行尾注释") || !strings.Contains(string(data), "interval: 2s") {
		t.Fatalf("注释/字段丢失:\n%s", data)
	}
}
