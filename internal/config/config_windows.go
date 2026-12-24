//go:build windows

// P1 windows-platform-prd(GWT-W1/W9): 查找顺序 -c > os.UserConfigDir()
// (%AppData%\decktop\config.yml) > ./config.yml; 不查 gpumon 旧名。
package config

import (
	"os"
	"path/filepath"
)

// ResolvePath 依次查找 -c 指定路径、%AppData%\decktop\config.yml、./config.yml,
// 返回第一个存在的; 都不存在返回 ""。
func ResolvePath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	var cands []string
	if dir, err := os.UserConfigDir(); err == nil {
		cands = append(cands, filepath.Join(dir, "decktop", "config.yml"))
	}
	cands = append(cands, "config.yml")
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}
