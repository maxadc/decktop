//  i18n 约定前置 — 机制原型(分支 feat/i18n-proto)。
// 约束对照: 零第三方依赖(embed map); 启动时定语言(--lang / config), 不运行时热切;
// key 规范见 docs/product/i18n-plan.md; 缺 key 回落中文, 再缺回落 key 本身(不崩不空)。
// G4 产物: 门=go test 绿; 自测=go test ./internal/i18n/ + decktop -lang en 看 gpu 页表头。
package i18n

import "sync"

// key 命名规范: <页/域>.<区域>.<项>, 全小写 ASCII + 点分层。
// 页/域前缀: common/sys(头部)/gpu/cpu/mem/io/net/host/term/notice。

var (
	mu       sync.RWMutex
	lang     = "zh"
	fallback = "zh"
)

// SetLang 设语言("zh"/"en"; 未知值回落 zh)。启动时调用一次。
func SetLang(l string) {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := catalogs[l]; ok {
		lang = l
	} else {
		lang = "zh"
	}
}

// Lang 当前语言。
func Lang() string {
	mu.RLock()
	defer mu.RUnlock()
	return lang
}

// T 取文案: 当前目录 → zh 回落 → key 本身(缺翻译可发现, 不空屏)。
func T(key string) string {
	mu.RLock()
	defer mu.RUnlock()
	if v, ok := catalogs[lang][key]; ok {
		return v
	}
	if v, ok := catalogs["zh"][key]; ok {
		return v
	}
	return key
}
