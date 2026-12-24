//go:build linux

// P1 windows-platform-prd(GWT-W1/W9/W10): Linux 查找顺序照旧
// (XDG/~/.config/{decktop,gpumon}/./config.yml), 只加 build tag。
package config

import (
	"os"
	"path/filepath"
)

// ResolvePath 依次查找 -c 指定路径、$XDG_CONFIG_HOME/{decktop,gpumon}/config.yml、
// ~/.config/{decktop,gpumon}/config.yml、./config.yml，返回第一个存在的；都不存在返回 ""。
// gpumon 为改名(2026-11-30)前的旧名, 保留一轮版本的兼容查找。
func ResolvePath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	var cands []string
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		for _, n := range []string{"decktop", "gpumon"} {
			cands = append(cands, filepath.Join(x, n, "config.yml"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, n := range []string{"decktop", "gpumon"} {
			cands = append(cands, filepath.Join(home, ".config", n, "config.yml"))
		}
	}
	cands = append(cands, "config.yml")
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}
