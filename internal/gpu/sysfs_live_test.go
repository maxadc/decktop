package gpu

import (
	"os"
	"testing"
)

// 活体集成测试: 真机有 DRM sysfs 时跑真实采样(无卡环境自动跳过)。
// 断言只查数值合理域, 具体值随硬件而异。
func TestSysfsLive(t *testing.T) {
	if _, err := os.Stat("/sys/class/drm"); err != nil {
		t.Skip("no DRM sysfs")
	}
	states, _, err := (&sysfsSource{drmRoot: "/sys/class/drm"}).sampleAlt()
	if err != nil {
		t.Fatal(err)
	}
	if len(states) == 0 {
		t.Skip("no non-NVIDIA DRM cards")
	}
	for _, st := range states {
		t.Logf("card %d: %s util=%.0f%% mem=%.0f/%.0f MiB power=%.1fW lim=%.1fW temp=%.1f",
			st.Index, st.Name, st.Util, st.MemUsed, st.MemTotal, st.Power, st.PowerLim, st.Temp)
		if st.Util < 0 || st.Util > 100 {
			t.Fatalf("util 越界: %v", st.Util)
		}
		if st.MemUsed < 0 || st.MemTotal < 0 {
			t.Fatalf("显存越界: %+v", st)
		}
	}
}
