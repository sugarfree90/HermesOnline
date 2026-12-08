// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/api"
)

func TestSafetyConfigOnlyStricter(t *testing.T) {
	store, err := api.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	logf := func(f string, a ...any) { t.Logf(f, a...) }
	if s := safetyConfigFrom(store, logf); s != (safetyFileConfig{}) {
		t.Fatalf("empty config gave %+v", s)
	}
	_ = store.PutConfig([]byte(`{"safety":{"max_drive":0.15,"swr_limit":1.8,"temp_limit_c":45,"tot_s":60}}`))
	s := safetyConfigFrom(store, logf)
	if s.MaxDrive != 0.15 || s.SWRLimit != 1.8 || s.TempLimitC != 45 || s.TOTSeconds != 60 {
		t.Fatalf("stricter limits not applied: %+v", s)
	}
	if w := s.watchdog(); w.SWRLimit != 1.8 || w.TempLimitC != 45 || w.TOT != time.Minute {
		t.Fatalf("watchdog config %+v", w)
	}
	// looser than the built-in limits: ignored (defaults stay), except the
	// TX timeout, which may be longer than the built-in 180 s
	_ = store.PutConfig([]byte(`{"safety":{"max_drive":2,"swr_limit":5,"temp_limit_c":80,"tot_s":600}}`))
	if s := safetyConfigFrom(store, logf); s != (safetyFileConfig{TOTSeconds: 600}) {
		t.Fatalf("looser limits accepted: %+v", s)
	}
	_ = store.PutConfig([]byte(`{"safety":{"swr_wind_back":true,"swr_tune_ignore_w":1.5,"swr_protection":false}}`))
	ext := safetyConfigFrom(store, logf)
	w := ext.watchdog()
	if !w.SWRWindBack || w.SWRTuneIgnoreW != 1.5 || !w.SWRProtectionDisabled {
		t.Fatalf("extended SWR safety fields not applied: %+v", w)
	}
}

func TestSafetyConfigTOT(t *testing.T) {
	logf := func(f string, a ...any) { t.Logf(f, a...) }
	for _, c := range []struct {
		raw string
		tot time.Duration // 0 = the watchdog's built-in 180 s
		off bool
	}{
		{`{}`, 0, false},
		{`{"safety":{"tot_s":10}}`, 10 * time.Second, false},
		{`{"safety":{"tot_s":600}}`, 10 * time.Minute, false},
		{`{"safety":{"tot_s":86400}}`, 24 * time.Hour, false},
		{`{"safety":{"tot_s":5}}`, 0, false},     // too short
		{`{"safety":{"tot_s":86401}}`, 0, false}, // over a day: use tot_off
		{`{"safety":{"tot_s":-1}}`, 0, false},
		{`{"safety":{"tot_off":true}}`, 0, true},
		{`{"safety":{"tot_off":true,"tot_s":60}}`, time.Minute, true},
	} {
		w := safetyConfigFromRaw(json.RawMessage(c.raw), logf).watchdog()
		if w.TOT != c.tot || w.TOTDisabled != c.off {
			t.Errorf("%s: TOT %v off %v, want %v off %v", c.raw, w.TOT, w.TOTDisabled, c.tot, c.off)
		}
	}
}
