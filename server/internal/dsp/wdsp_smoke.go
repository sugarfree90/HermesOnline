// SPDX-License-Identifier: GPL-2.0-or-later

// Package dsp is the CGo bridge to libwdsp.so (WDSP 2.11, native/).
//
// This file is the smoke surface: the library version and a check of the
// 32-byte aligned allocator patched into native/wdsp/linux_port.{h,c}. The
// RX/TX channels, the analyzer and the dedicated OS thread are in engine.go.
package dsp

/*
#cgo CFLAGS: -I${SRCDIR}/../../../native/wdsp
#cgo LDFLAGS: -L${SRCDIR}/../../../native/build -lwdsp -lfftw3 -lfftw3f -lm -lpthread
#cgo LDFLAGS: -Wl,-rpath,${SRCDIR}/../../../native/build -Wl,-rpath,$ORIGIN/../../native/build
#include <stdint.h>
#include <stdlib.h>
#include <string.h>
#include "wdsp.h"

static uintptr_t ho_addr(void *p) { return (uintptr_t)p; }

// Returns 1 when every byte of p[0..n) is zero.
static int ho_all_zero(const void *p, size_t n) {
	const unsigned char *b = (const unsigned char *)p;
	for (size_t i = 0; i < n; i++) if (b[i] != 0) return 0;
	return 1;
}
*/
import "C"

import (
	"errors"
	"fmt"
)

// ExpectedWDSPVersion is what GetWDSPVersion() returns for WDSP 2.11
// (version number * 100).
const ExpectedWDSPVersion = 211

// MinAlignment is the alignment every WDSP allocation must honour (AVX2).
// It mirrors WDSP_MIN_ALIGNMENT in native/wdsp/linux_port.h.
const MinAlignment = 32

// WDSPVersion returns GetWDSPVersion() from libwdsp.so, e.g. 211.
func WDSPVersion() int {
	return int(C.GetWDSPVersion())
}

// FormatWDSPVersion renders a GetWDSPVersion() value: 211 -> "2.11".
func FormatWDSPVersion(v int) string {
	return fmt.Sprintf("%d.%02d", v/100, v%100)
}

// CheckVersion fails unless the loaded library is WDSP 2.11.
func CheckVersion() error {
	if v := WDSPVersion(); v != ExpectedWDSPVersion {
		return fmt.Errorf("libwdsp version %d (%s), want %d", v, FormatWDSPVersion(v), ExpectedWDSPVersion)
	}
	return nil
}

// alignedAlloc allocates through wdsp_aligned_malloc (the target of the
// _aligned_malloc macro inside WDSP), fills the block, frees it and reports
// the address it got.
func alignedAlloc(size, alignment int) (uintptr, error) {
	p := C.wdsp_aligned_malloc(C.size_t(size), C.size_t(alignment))
	if p == nil {
		return 0, fmt.Errorf("wdsp_aligned_malloc(%d, %d) returned NULL", size, alignment)
	}
	defer C.wdsp_aligned_free(p)
	if size > 0 {
		// Touch every byte: a short or misplaced block shows up under ASan/valgrind.
		C.memset(p, 0xA5, C.size_t(size))
	}
	return uintptr(C.ho_addr(p)), nil
}

// malloc0Alloc allocates through WDSP's own malloc0() (which asks
// _aligned_malloc for 16-byte alignment), checks the block is zeroed, frees
// it and reports the address it got.
func malloc0Alloc(size int) (uintptr, error) {
	p := C.malloc0(C.int(size))
	if p == nil {
		return 0, fmt.Errorf("malloc0(%d) returned NULL", size)
	}
	defer C.wdsp_aligned_free(p)
	if C.ho_all_zero(p, C.size_t(size)) != 1 {
		return 0, fmt.Errorf("malloc0(%d) returned a block that is not zeroed", size)
	}
	return uintptr(C.ho_addr(p)), nil
}

// effectiveAlignment is the alignment wdsp_aligned_malloc promises for a
// request: at least MinAlignment, rounded up to a power of two.
func effectiveAlignment(requested int) int {
	a := MinAlignment
	for a < requested {
		a <<= 1
	}
	return a
}

// CheckAlignment allocates a spread of sizes through both the raw aligned
// allocator and malloc0() and fails if any block is not aligned to at least
// MinAlignment bytes (or to the larger alignment requested).
func CheckAlignment() error {
	sizes := []int{1, 7, 16, 24, 33, 100, 1000, 4096, 4097, 65536, 1 << 20}
	alignments := []int{0, 1, 8, 16, 32, 48, 64, 4096}
	var errs []error
	for _, size := range sizes {
		for _, align := range alignments {
			addr, err := alignedAlloc(size, align)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if want := effectiveAlignment(align); addr%uintptr(want) != 0 {
				errs = append(errs, fmt.Errorf("wdsp_aligned_malloc(%d, %d) = %#x, not %d-byte aligned", size, align, addr, want))
			}
		}
		addr, err := malloc0Alloc(size)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if addr%MinAlignment != 0 {
			errs = append(errs, fmt.Errorf("malloc0(%d) = %#x, not %d-byte aligned", size, addr, MinAlignment))
		}
	}
	return errors.Join(errs...)
}
