// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

/*
#include <stdlib.h>
#include "wdsp.h"
*/
import "C"

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// WisdomFileName is the file WDSPwisdom() reads and writes inside the data
// directory.
const WisdomFileName = "wdspWisdom01"

// WisdomSkipEnv disables FFTW wisdom planning when set to "1" (or "true").
// Planning every FFT size with FFTW_PATIENT takes minutes on first start, so
// unit tests and quick runs set WDSP_WISDOM_SKIP=1.
const WisdomSkipEnv = "WDSP_WISDOM_SKIP"

// WisdomResult says what InitWisdom did.
type WisdomResult int

const (
	// WisdomSkipped: WDSP_WISDOM_SKIP was set; FFTW plans at runtime.
	WisdomSkipped WisdomResult = iota
	// WisdomLoaded: an existing wisdom file was imported.
	WisdomLoaded
	// WisdomRebuilt: no usable wisdom file; plans were measured and saved.
	WisdomRebuilt
)

func (r WisdomResult) String() string {
	switch r {
	case WisdomSkipped:
		return "skipped"
	case WisdomLoaded:
		return "loaded"
	case WisdomRebuilt:
		return "rebuilt"
	}
	return fmt.Sprintf("WisdomResult(%d)", int(r))
}

// WisdomPath is where the wisdom file lives for a data directory, e.g.
// WisdomPath("/data") == "/data/wdspWisdom01".
func WisdomPath(dataDir string) string {
	return filepath.Join(dataDir, WisdomFileName)
}

// wisdomSkipRequested reports whether WDSP_WISDOM_SKIP asks to skip planning.
func wisdomSkipRequested() bool {
	v := strings.TrimSpace(os.Getenv(WisdomSkipEnv))
	return v == "1" || strings.EqualFold(v, "true")
}

// maxWisdomDirLen keeps the path within WDSPwisdom()'s 1024-byte buffer.
const maxWisdomDirLen = 1024 - len(WisdomFileName) - 1

// InitWisdom loads, or on first run builds and saves, FFTW wisdom in
// dataDir (created if missing). It must run once, before any WDSP channel is
// opened. The first build can take several minutes.
func InitWisdom(dataDir string) (WisdomResult, error) {
	if wisdomSkipRequested() {
		return WisdomSkipped, nil
	}
	if dataDir == "" {
		return 0, fmt.Errorf("wisdom: empty data directory")
	}
	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return 0, fmt.Errorf("wisdom: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return 0, fmt.Errorf("wisdom: %w", err)
	}
	// WDSPwisdom() concatenates directory + "wdspWisdom01" with no separator.
	dir := abs + string(os.PathSeparator)
	if len(dir) > maxWisdomDirLen {
		return 0, fmt.Errorf("wisdom: data directory path too long (%d bytes)", len(dir))
	}
	cdir := C.CString(dir)
	defer C.free(unsafe.Pointer(cdir))
	switch rc := C.WDSPwisdom(cdir); rc {
	case 0:
		return WisdomLoaded, nil
	case 1:
		return WisdomRebuilt, nil
	default:
		return 0, fmt.Errorf("wisdom: WDSPwisdom(%q) returned %d", dir, int(rc))
	}
}
