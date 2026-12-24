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
