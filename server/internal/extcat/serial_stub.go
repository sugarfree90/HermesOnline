// SPDX-License-Identifier: GPL-2.0-or-later
//go:build !linux

package extcat

import (
	"fmt"
	"io"
	"runtime"
)

func openSerial(string, int) (io.ReadWriteCloser, error) {
	return nil, fmt.Errorf("serial CAT is only supported on Linux (running on %s)", runtime.GOOS)
}
