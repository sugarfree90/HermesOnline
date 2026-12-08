// SPDX-License-Identifier: GPL-2.0-or-later

package dsp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWisdomPath(t *testing.T) {
	if got, want := WisdomPath("/data"), filepath.Join("/data", "wdspWisdom01"); got != want {
		t.Fatalf("WisdomPath(/data) = %q, want %q", got, want)
	}
}

func TestInitWisdomSkip(t *testing.T) {
	for _, v := range []string{"1", "true", "TRUE"} {
		t.Setenv(WisdomSkipEnv, v)
		dir := filepath.Join(t.TempDir(), "never-created")
		res, err := InitWisdom(dir)
		if err != nil {
			t.Fatalf("%s=%s: %v", WisdomSkipEnv, v, err)
		}
		if res != WisdomSkipped {
			t.Fatalf("%s=%s: result %v, want %v", WisdomSkipEnv, v, res, WisdomSkipped)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("%s=%s: data directory was created although planning was skipped", WisdomSkipEnv, v)
		}
	}
}

func TestInitWisdomRejectsEmptyDir(t *testing.T) {
	t.Setenv(WisdomSkipEnv, "0")
	if _, err := InitWisdom(""); err == nil {
		t.Fatal("InitWisdom(\"\") succeeded, want error")
	}
}

// Planning all FFT sizes with FFTW_PATIENT takes minutes, so the real call
// runs only on request: WDSP_WISDOM_TEST=1 go test ./internal/dsp -run Wisdom
func TestInitWisdomBuildsAndReloads(t *testing.T) {
	if os.Getenv("WDSP_WISDOM_TEST") != "1" {
		t.Skip("set WDSP_WISDOM_TEST=1 to plan FFTW wisdom (slow)")
	}
	t.Setenv(WisdomSkipEnv, "")
	dir := t.TempDir()
	res, err := InitWisdom(dir)
	if err != nil {
		t.Fatal(err)
	}
	if res != WisdomRebuilt {
		t.Fatalf("first InitWisdom = %v, want %v", res, WisdomRebuilt)
	}
	if _, err := os.Stat(WisdomPath(dir)); err != nil {
		t.Fatalf("wisdom file not written: %v", err)
	}
	if res, err = InitWisdom(dir); err != nil || res != WisdomLoaded {
		t.Fatalf("second InitWisdom = %v, %v; want %v, nil", res, err, WisdomLoaded)
	}
}
