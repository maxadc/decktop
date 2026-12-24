package gpu

import "testing"

func TestParsePDHInstance(t *testing.T) {
	cases := []struct {
		in      string
		pid     int
		adapter string
	}{
		{"pid_1234_luid_0x00000000_0x00005678_phys_0_eng_0_engtype_3D", 1234, "luid_0x00000000_0x00005678_phys_0"},
		{"pid_99_luid_0x0_0x1_phys_2", 99, "luid_0x0_0x1_phys_2"},
		{"luid_0x00000000_0x00005678_phys_1", -1, "luid_0x00000000_0x00005678_phys_1"},
		{"garbage", -1, "garbage"},
	}
	for _, c := range cases {
		pid, ad := parsePDHInstance(c.in)
		if pid != c.pid || ad != c.adapter {
			t.Errorf("parsePDHInstance(%q) = (%d, %q), want (%d, %q)", c.in, pid, ad, c.pid, c.adapter)
		}
	}
}

func TestPDHPhysOf(t *testing.T) {
	if n, ok := pdhPhysOf("luid_0x0_0x1_phys_7"); !ok || n != 7 {
		t.Errorf("phys_7 → %d,%v", n, ok)
	}
	if _, ok := pdhPhysOf("nope"); ok {
		t.Error("无 phys_ 应 false")
	}
	if n, ok := pdhPhysOf("phys_3"); !ok || n != 3 {
		t.Errorf("phys_3 → %d,%v", n, ok)
	}
}
