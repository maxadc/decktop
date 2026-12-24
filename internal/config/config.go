// Package config 加载 decktop 的 YAML 配置并提供默认值。
package config

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration 允许 YAML 里写 "1s" / "500ms" 这类字符串。
type Duration struct{ time.Duration }

// UnmarshalYAML 实现 yaml.Node 到 time.Duration 的解析。
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Command 是一条被托管进 Tab 的外部命令。
type Command struct {
	Name     string `yaml:"name"`
	Cmd      string `yaml:"cmd"`
	MaxLines int    `yaml:"max_lines"`
}

// Host 是一条 TUI 远程订阅主机配置(remote-web PRD §3.8)。
type Host struct {
	Name  string `yaml:"name"`
	Addr  string `yaml:"addr"`
	Token string `yaml:"token"`
}

// AgentConfig 是被监控端 agent 配置(remote-web PRD §3.7/§3.8)。
type AgentConfig struct {
	Listen      string   `yaml:"listen"`       // 默认 127.0.0.1:7575(U17)
	Token       string   `yaml:"token"`        // 非回环必填
	CORSOrigins []string `yaml:"cors_origins"` // 例如 ["*"]
}

// Config 对应 config.yml 的全部字段。
type Config struct {
	Interval    Duration    `yaml:"interval"`
	Mode        string      `yaml:"mode"` // line | bar
	HistorySize int         `yaml:"history_size"`
	PowerYTicks int         `yaml:"power_y_ticks"`
	MemYTicks   int         `yaml:"mem_y_ticks"`
	Commands    []Command   `yaml:"commands"`
	Agent       AgentConfig `yaml:"agent"`
	Hosts       []Host      `yaml:"hosts"`
}

// Default 返回一份内置默认配置。
func Default() Config {
	return Config{
		Interval:    Duration{time.Second},
		Mode:        "line",
		HistorySize: 120,
		PowerYTicks: 10,
		MemYTicks:   10,
		Agent:       AgentConfig{Listen: "127.0.0.1:7575"}, // U17: 默认 7575 不用 8080
	}
}

// Load 读取 path 指向的配置文件；文件不存在时返回默认值。
// 所有字段缺省/非法时回落到默认值。
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	cfg.sanitize()
	return cfg, nil
}

func (c *Config) sanitize() {
	if c.Interval.Duration <= 0 {
		c.Interval.Duration = time.Second
	}
	if c.HistorySize <= 0 {
		c.HistorySize = 120
	}
	if c.PowerYTicks < 2 {
		c.PowerYTicks = 10
	}
	if c.MemYTicks < 2 {
		c.MemYTicks = 10
	}
	switch c.Mode {
	case "line", "bar":
	default:
		c.Mode = "line"
	}
	if c.Agent.Listen == "" {
		c.Agent.Listen = "127.0.0.1:7575"
	}
	for i := range c.Commands {
		cu := &c.Commands[i]
		if cu.MaxLines <= 0 {
			cu.MaxLines = 500
		}
		if cu.Name == "" {
			cu.Name = CommandName(cu.Cmd)
		}
	}
}

// ResolvePath 的平台实现在 config_linux.go(XDG/gpumon 兼容名照旧)与
// config_windows.go(-c > %AppData%\decktop > ./config.yml), 签名一致。

// CommandName 从命令行里取第一个词（basename）作为默认 Tab 名。
func CommandName(cmd string) string {
	fields := strings.Fields(cmd)
	if len(fields) == 0 {
		return "cmd"
	}
	base := filepath.Base(fields[0])
	if base == "." || base == "/" || base == ".." {
		return "cmd"
	}
	return base
}
