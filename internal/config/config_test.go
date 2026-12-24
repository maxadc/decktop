package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadDefaultsWhenMissing(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "nope.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval.Duration != time.Second || cfg.HistorySize != 120 ||
		cfg.PowerYTicks != 10 || cfg.MemYTicks != 10 || cfg.Mode != "line" {
		t.Fatalf("默认值不对: %+v", cfg)
	}
}

func TestLoadFull(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	data := `
interval: 500ms
mode: bar
history_size: 60
power_y_ticks: 6
mem_y_ticks: 8
commands:
  - name: sysinfo
    cmd: uptime
  - cmd: journalctl -f
    max_lines: 100
`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval.Duration != 500*time.Millisecond || cfg.Mode != "bar" ||
		cfg.HistorySize != 60 || cfg.PowerYTicks != 6 || cfg.MemYTicks != 8 {
		t.Fatalf("解析不对: %+v", cfg)
	}
	if len(cfg.Commands) != 2 {
		t.Fatalf("命令数不对: %+v", cfg.Commands)
	}
	if cfg.Commands[0].Name != "sysinfo" || cfg.Commands[0].MaxLines != 500 {
		t.Fatalf("第一条命令不对: %+v", cfg.Commands[0])
	}
	// 无名命令取第一个词做 Tab 名
	if cfg.Commands[1].Name != "journalctl" || cfg.Commands[1].MaxLines != 100 {
		t.Fatalf("第二条命令不对: %+v", cfg.Commands[1])
	}
}

func TestCommandName(t *testing.T) {
	cases := map[string]string{
		"top":               "top",
		"df -h":             "df",
		"/usr/bin/uptime":   "uptime",
		"tail -f a.log b.l": "tail",
		"":                  "cmd",
	}
	for in, want := range cases {
		if got := CommandName(in); got != want {
			t.Errorf("CommandName(%q) = %q, 期望 %q", in, got, want)
		}
	}
}
