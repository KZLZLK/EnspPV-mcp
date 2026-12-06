//go:build amd64

package envcheck

import "testing"

// CPUID 叶 0 返回 CPU 厂商串（如 GenuineIntel / AuthenticAMD）。
// 参数和结果的栈偏移若写错，这里读到的就不是一串可打印 ASCII。
func TestCPUIDVendor(t *testing.T) {
	max, b, c, d := cpuidLow(0, 0)
	if max == 0 {
		t.Fatal("CPUID 叶 0 返回的最大叶号为 0")
	}
	vendor := string([]byte{
		byte(b), byte(b >> 8), byte(b >> 16), byte(b >> 24),
		byte(d), byte(d >> 8), byte(d >> 16), byte(d >> 24),
		byte(c), byte(c >> 8), byte(c >> 16), byte(c >> 24),
	})
	for i := 0; i < len(vendor); i++ {
		if vendor[i] < 0x20 || vendor[i] > 0x7e {
			t.Fatalf("厂商串不是可打印 ASCII（偏移可能写错）: %q", vendor)
		}
	}
	t.Logf("CPU 厂商: %s", vendor)
}
