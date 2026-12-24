package i18n

import "testing"

func TestTLangFallback(t *testing.T) {
	SetLang("en")
	if got := T("gpu.table.vram"); got != "VRAM" {
		t.Errorf("en got %q", got)
	}
	if got := T("gpu.proc.none"); got != "no compute processes" {
		t.Errorf("en got %q", got)
	}
	SetLang("zh")
	if got := T("gpu.proc.none"); got != "无计算进程" {
		t.Errorf("zh got %q", got)
	}
	// 未知语言回落 zh; 缺 key 回落 key 本身(可发现, 不空屏)。
	SetLang("fr")
	if Lang() != "zh" {
		t.Errorf("未知语言应回落 zh, got %s", Lang())
	}
	if got := T("no.such.key"); got != "no.such.key" {
		t.Errorf("缺 key 应回落本身, got %q", got)
	}
}

// tw/en 目录键集必须与 zh 一致(缺键→回落 zh, 测试保证不悄悄漂移)。
func TestTwCatalogKeysComplete(t *testing.T) {
	for k := range zhCatalog {
		if _, ok := enCatalog[k]; !ok {
			t.Errorf("en 缺键 %q", k)
		}
	}
	for k := range enCatalog {
		if _, ok := zhCatalog[k]; !ok {
			t.Errorf("en 多键 %q(zh 无)", k)
		}
	}
	for k := range zhCatalog {
		if _, ok := twCatalog[k]; !ok {
			t.Errorf("tw 缺键 %q", k)
		}
	}
	for k := range twCatalog {
		if _, ok := zhCatalog[k]; !ok {
			t.Errorf("tw 多键 %q(zh 无)", k)
		}
	}
	SetLang("tw")
	defer SetLang("zh")
	if got := T("gpu.proc.none"); got != "無計算程序" {
		t.Errorf("tw got %q", got)
	}
	if got := T("sys.mem.label"); got != "記憶體:" {
		t.Errorf("tw mem label got %q", got)
	}
}
