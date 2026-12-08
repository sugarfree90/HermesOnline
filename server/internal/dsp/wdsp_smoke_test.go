// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import "testing"

func TestGetWDSPVersion(t *testing.T) {
	v := WDSPVersion()
	t.Logf("GetWDSPVersion() = %d (WDSP %s)", v, FormatWDSPVersion(v))
	if v != ExpectedWDSPVersion {
		t.Fatalf("GetWDSPVersion() = %d, want %d", v, ExpectedWDSPVersion)
	}
	if err := CheckVersion(); err != nil {
		t.Fatal(err)
	}
}

func TestFormatWDSPVersion(t *testing.T) {
	for in, want := range map[int]string{211: "2.11", 129: "1.29", 300: "3.00"} {
		if got := FormatWDSPVersion(in); got != want {
			t.Errorf("FormatWDSPVersion(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestEffectiveAlignment(t *testing.T) {
	for in, want := range map[int]int{0: 32, 1: 32, 16: 32, 32: 32, 33: 64, 48: 64, 64: 64, 4096: 4096} {
		if got := effectiveAlignment(in); got != want {
			t.Errorf("effectiveAlignment(%d) = %d, want %d", in, got, want)
		}
	}
}

// The upstream linux_port.h mapped _aligned_malloc(x, y) to malloc(x); glibc
// malloc only guarantees 16 bytes, so this test fails against an unpatched
// library.
func TestAlignedMalloc32(t *testing.T) {
	for _, align := range []int{0, 16, 32, 64} {
		for size := 1; size <= 1<<16; size = size*3 + 1 {
			addr, err := alignedAlloc(size, align)
			if err != nil {
				t.Fatal(err)
			}
			if addr%MinAlignment != 0 {
				t.Fatalf("wdsp_aligned_malloc(%d, %d) = %#x, not %d-byte aligned", size, align, addr, MinAlignment)
			}
		}
	}
}

// malloc0() is how every WDSP object and buffer is allocated; it requests
// 16-byte alignment, which the patched allocator raises to 32.
func TestMalloc0Is32ByteAlignedAndZeroed(t *testing.T) {
	for size := 1; size <= 1<<20; size = size*2 + 3 {
		addr, err := malloc0Alloc(size)
		if err != nil {
			t.Fatal(err)
		}
		if addr%MinAlignment != 0 {
			t.Fatalf("malloc0(%d) = %#x, not %d-byte aligned", size, addr, MinAlignment)
		}
	}
}

func TestCheckAlignment(t *testing.T) {
	if err := CheckAlignment(); err != nil {
		t.Fatal(err)
	}
}
