// SPDX-License-Identifier: GPL-2.0-or-later

package amp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

func f64(v float64) *float64 { return &v }

const sampleJSON = `{
  "power": {"fwd": 812, "ref": 9.5, "swr_x10": 12},
  "pa": {"temps": [{"c": 41.5}, {"c": 77.0}], "vdd_mv": 50100, "idd": 21.3},
  "sensors": {"lpf": {"temp_c": 58.2}, "fan_rpm": "3150"},
  "status": {"mode": "oper", "band": "20m", "fault": ""},
  "flags": [true, false]
}`

func testConfig() Config {
	return Config{
		Enabled: true, Source: SourceHTTPPush, InterlockEnabled: true, StaleTimeoutSec: 5,
		Fields: map[string]FieldMap{
			FieldFwdW:        {Path: "power.fwd"},
			FieldRefW:        {Path: "power.ref"},
			FieldSWR:         {Path: "power.swr_x10", Scale: 0.1, WarnAbove: f64(2.0), CritAbove: f64(2.5)},
			FieldTempC:       {Path: "pa.temps[0].c", WarnAbove: f64(50), CritAbove: f64(60)},
			FieldVoltageV:    {Path: "pa.vdd_mv", Scale: 0.001},
			FieldCurrentA:    {Path: "pa.idd"},
			FieldBand:        {Path: "status.band"},
			FieldState:       {Path: "status.mode"},
			FieldFaultReason: {Path: "status.fault"},
		},
		CustomFields: []CustomField{
			{Key: "lpf_temp", Label: "Temp LPF", Path: "sensors.lpf.temp_c", Unit: "°C", Precision: 1, WarnAbove: f64(55), CritAbove: f64(70)},
			{Key: "pa2_temp", Label: "PA2", Path: "pa.temps[1].c", Unit: "°C", WarnAbove: f64(60), CritAbove: f64(90)},
			{Key: "fan", Label: "Fan", Path: "sensors.fan_rpm", Unit: "rpm"},
			{Key: "flag", Label: "Flag", Path: "flags[-2]"},
			{Key: "missing", Label: "Missing", Path: "sensors.nope[3].x"},
		},
	}
}

func TestResolve(t *testing.T) {
	var doc any
	_ = json.Unmarshal([]byte(sampleJSON), &doc)
	cases := map[string]any{
		"power.fwd":       812.0,
		"pa.temps[1].c":   77.0,
		"$.pa.temps[0].c": 41.5,
		"sensors.fan_rpm": "3150",
		"flags[0]":        true,
		"flags[-1]":       false,
		"status.band":     "20m",
		"pa.temps[2].c":   nil,
		"power.fwd.x":     nil,
		"pa.temps.c":      nil,
		"nope":            nil,
		"pa.temps[x]":     nil,
	}
	for p, want := range cases {
		got, ok := Resolve(doc, p)
		if want == nil {
			if ok {
				t.Errorf("%s: resolved %v, want missing", p, got)
			}
			continue
		}
		if !ok || got != want {
			t.Errorf("%s = %v (%v), want %v", p, got, ok, want)
		}
	}
	var arr any
	_ = json.Unmarshal([]byte(`[{"v":[1,[2,3]]}]`), &arr)
	if v, ok := Resolve(arr, "[0].v[1][1]"); !ok || v != 3.0 {
		t.Errorf("nested index: %v %v", v, ok)
	}
}

func TestMapper(t *testing.T) {
	cfg := testConfig()
	var doc any
	_ = json.Unmarshal([]byte(sampleJSON), &doc)
	m := Map(&cfg, doc)
	chk := func(name string, p *float64, want float64) {
		t.Helper()
		if p == nil || *p < want-1e-9 || *p > want+1e-9 {
			t.Errorf("%s = %v, want %v", name, p, want)
		}
	}
	chk("fwd", m.FwdW, 812)
	chk("ref", m.RefW, 9.5)
	chk("swr (scale 0.1)", m.Swr, 1.2)
	chk("temp (array index)", m.TempC, 41.5)
	chk("voltage (mV scale)", m.VoltageV, 50.1)
	chk("current", m.CurrentA, 21.3)
	if m.Band == nil || *m.Band != "20m" || m.State == nil || *m.State != StateOperate {
		t.Errorf("band %v state %v", m.Band, m.State)
	}
	want := map[string]string{"lpf_temp": StatusWarn, "pa2_temp": StatusWarn, "fan": StatusOK, "flag": StatusOK, "missing": StatusMissing}
	for _, cf := range m.CustomFields {
		if cf.Status != want[cf.Key] {
			t.Errorf("custom %s status %s, want %s (value %v)", cf.Key, cf.Status, want[cf.Key], cf.Value)
		}
	}
	if cf := m.CustomFields[2]; cf.Value == nil || *cf.Value != 3150 {
		t.Errorf("numeric string not converted: %+v", cf)
	}
	if cf := m.CustomFields[4]; cf.Value != nil || cf.Text != nil {
		t.Errorf("missing field has a value: %+v", cf)
	}
	if m.Status != StatusWarn {
		t.Errorf("overall %s, want warn", m.Status)
	}
	// Unmapped standard fields stay null; SWR derived from fwd/ref.
	cfg.Fields = map[string]FieldMap{FieldFwdW: {Path: "power.fwd"}, FieldRefW: {Path: "power.ref"}}
	m = Map(&cfg, doc)
	if m.TempC != nil || m.State != nil || m.Swr == nil || *m.Swr < 1.2 || *m.Swr > 1.25 {
		t.Errorf("derived SWR %v, temp %v", m.Swr, m.TempC)
	}
	b, _ := json.Marshal(m)
	if !strings.Contains(string(b), `"temp_c":null`) {
		t.Errorf("unmapped field not null in JSON: %s", b)
	}
}

func TestHTTPPushWarnCrit(t *testing.T) {
	cfg := testConfig()
	cfg.PushToken = "amp-secret"
	var changes atomic.Int32
	s := NewService(cfg, Hooks{OnChange: func(Telemetry) { changes.Add(1) }}, nil)
	ts := httptest.NewServer(s.PushHandler(func(*http.Request) bool { return false }))
	defer ts.Close()

	post := func(token, body string) (int, Telemetry) {
		req, _ := http.NewRequest("POST", ts.URL, strings.NewReader(body))
		if token != "" {
			req.Header.Set("X-Amp-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var tel Telemetry
		b, _ := io.ReadAll(resp.Body)
		_ = json.Unmarshal(b, &tel)
		return resp.StatusCode, tel
	}
	if code, _ := post("", sampleJSON); code != 401 {
		t.Fatalf("push without token: %d", code)
	}
	if code, _ := post("wrong", sampleJSON); code != 401 {
		t.Fatalf("push with wrong token: %d", code)
	}
	if code, _ := post("amp-secret", "{not json"); code != 400 {
		t.Fatalf("bad JSON: %d", code)
	}
	code, tel := post("amp-secret", sampleJSON)
	if code != 200 || !tel.Connected || tel.Stale || tel.Source != SourceHTTPPush || tel.FwdW == nil || *tel.FwdW != 812 {
		t.Fatalf("push: %d %+v", code, tel)
	}
	if tel.Status != StatusWarn {
		t.Fatalf("status %s, want warn (LPF 58.2 > 55)", tel.Status)
	}
	hot := strings.Replace(sampleJSON, `"temp_c": 58.2`, `"temp_c": 71.0`, 1)
	_, tel = post("amp-secret", hot)
	var lpf CustomFieldValue
	for _, cf := range tel.CustomFields {
		if cf.Key == "lpf_temp" {
			lpf = cf
		}
	}
	t.Logf("LPF %.1f %s → %s, overall %s", *lpf.Value, lpf.Unit, lpf.Status, tel.Status)
	if lpf.Status != StatusCrit || tel.Status != StatusCrit {
		t.Fatalf("LPF 71 °C status %s / %s, want crit", lpf.Status, tel.Status)
	}
	if s.Telemetry().LastUpdatedUnixMs == 0 || changes.Load() < 2 {
		t.Fatal("telemetry not updated / no change callbacks")
	}
}

// interlockRig wires the service to a real dsp.Watchdog.
type interlockRig struct {
	svc   *Service
	wd    *dsp.Watchdog
	mox   atomic.Bool
	drops atomic.Int32
	clk   *clock
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newInterlockRig(cfg Config) *interlockRig {
	r := &interlockRig{clk: &clock{t: time.Unix(1_700_000_000, 0)}}
	r.wd = dsp.NewWatchdog(dsp.WatchdogConfig{}, r.clk.now, func(a dsp.Alert) {
		r.mox.Store(false) // the station's drop: MOX off, TX IQ flushed
		r.drops.Add(1)
	})
	r.svc = NewService(cfg, Hooks{
		TX:              r.mox.Load,
		ForceDropTX:     r.wd.ForceDropTX,
		InterlockReason: r.wd.Interlock,
		ClearInterlock:  r.wd.ClearInterlock,
	}, r.clk.now)
	return r
}

func (r *interlockRig) key(t *testing.T) {
	t.Helper()
	if err := r.wd.CanTransmit(); err != nil {
		t.Fatalf("keying refused: %v", err)
	}
	r.mox.Store(true)
	r.wd.SetTX(true)
}

func TestInterlockFault(t *testing.T) {
	r := newInterlockRig(testConfig())
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	r.key(t)
	fault := strings.Replace(strings.Replace(sampleJSON, `"mode": "oper"`, `"mode": "FAULT"`, 1), `"fault": ""`, `"fault": "high reflected power"`, 1)
	start := time.Now()
	_ = r.svc.Ingest(SourceHTTPPush, []byte(fault))
	if r.mox.Load() || r.drops.Load() != 1 {
		t.Fatalf("FAULT did not drop TX (mox %v drops %d)", r.mox.Load(), r.drops.Load())
	}
	t.Logf("FAULT → TX dropped in %v, interlock %q", time.Since(start), r.wd.Interlock())
	if !strings.HasPrefix(r.wd.Interlock(), "AMP FAULT: high reflected power") {
		t.Fatalf("interlock %q", r.wd.Interlock())
	}
	if r.wd.CanTransmit() == nil {
		t.Fatal("keying allowed while the amplifier is in FAULT")
	}
	// Amplifier recovers (operator reset): interlock released.
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	if r.wd.Interlock() != "" {
		t.Fatalf("interlock not released: %q", r.wd.Interlock())
	}
	r.key(t)
}

func TestInterlockCritDuringTX(t *testing.T) {
	r := newInterlockRig(testConfig())
	hotSWR := strings.Replace(sampleJSON, `"swr_x10": 12`, `"swr_x10": 31`, 1)
	// Not transmitting: crit values only raise the status, no drop.
	_ = r.svc.Ingest(SourceHTTPPush, []byte(hotSWR))
	if r.drops.Load() != 0 || r.wd.Interlock() != "" {
		t.Fatal("dropped while not transmitting")
	}
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	r.key(t)
	_ = r.svc.Ingest(SourceHTTPPush, []byte(hotSWR))
	if r.mox.Load() {
		t.Fatal("SWR 3.1 above crit 2.5 did not drop TX")
	}
	t.Logf("crit SWR → %q", r.wd.Interlock())
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	r.key(t)
	hotLPF := strings.Replace(sampleJSON, `"temp_c": 58.2`, `"temp_c": 75`, 1)
	_ = r.svc.Ingest(SourceHTTPPush, []byte(hotLPF))
	if r.mox.Load() || !strings.Contains(r.wd.Interlock(), "Temp LPF") {
		t.Fatalf("custom crit field did not drop TX (interlock %q)", r.wd.Interlock())
	}
	t.Logf("crit custom field → %q", r.wd.Interlock())
}

func TestStaleAndFailSafe(t *testing.T) {
	cfg := testConfig()
	cfg.FailSafeOnDisconnect = true
	r := newInterlockRig(cfg)
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	r.svc.Tick()
	if tel := r.svc.Telemetry(); tel.Stale || !tel.Connected {
		t.Fatalf("fresh telemetry: %+v", tel)
	}
	r.key(t)
	r.clk.add(4900 * time.Millisecond)
	r.wd.FeedTxHeartbeat()
	r.svc.Tick()
	if r.svc.Telemetry().Stale || !r.mox.Load() {
		t.Fatal("stale before the 5 s timeout")
	}
	r.clk.add(200 * time.Millisecond)
	r.wd.FeedTxHeartbeat()
	r.svc.Tick()
	tel := r.svc.Telemetry()
	t.Logf("after 5.1 s without data: stale %v connected %v, MOX %v, interlock %q", tel.Stale, tel.Connected, r.mox.Load(), r.wd.Interlock())
	if !tel.Stale || tel.Connected {
		t.Fatal("telemetry not marked stale")
	}
	if r.mox.Load() {
		t.Fatal("fail-safe did not drop TX on stale telemetry")
	}
	_ = r.svc.Ingest(SourceHTTPPush, []byte(sampleJSON))
	if r.svc.Telemetry().Stale || r.wd.Interlock() != "" {
		t.Fatal("fresh data did not clear stale / interlock")
	}
}

func TestHTTPPoll(t *testing.T) {
	var hits atomic.Int32
	amp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, sampleJSON)
	}))
	defer amp.Close()
	cfg := testConfig()
	cfg.Source = SourceHTTPPoll
	cfg.Poll = PollConfig{URL: amp.URL, IntervalMs: 50}
	s := NewService(cfg, Hooks{}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for hits.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	tel := s.Telemetry()
	if hits.Load() < 3 || tel.Source != SourceHTTPPoll || !tel.Connected || tel.FwdW == nil {
		t.Fatalf("poll: %d hits, %+v", hits.Load(), tel)
	}
	amp.Close()
	time.Sleep(150 * time.Millisecond)
	if s.Telemetry().Connected {
		t.Fatal("poll failure not reported")
	}
}

func TestCommands(t *testing.T) {
	var got []string
	var mu sync.Mutex
	amp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.URL.Path+" "+string(b))
		mu.Unlock()
	}))
	defer amp.Close()
	cfg := testConfig()
	cfg.Commands = map[string]CommandSpec{
		"operate":     {HTTPURL: amp.URL + "/op", HTTPBody: `{"op":1}`},
		"reset_fault": {HTTPURL: amp.URL + "/reset", HTTPBody: `{}`},
	}
	s := NewService(cfg, Hooks{}, nil)
	ts := httptest.NewServer(s.CommandHandler())
	defer ts.Close()
	resp, _ := http.Post(ts.URL, "application/json", strings.NewReader(`{"cmd":"operate"}`))
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("operate: %d", resp.StatusCode)
	}
	if err := s.Command("standby", nil); err == nil {
		t.Fatal("unconfigured command accepted")
	}
	if err := s.Command("reset_fault", nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != `/op {"op":1}` || got[1] != "/reset {}" {
		t.Fatalf("amplifier received %v", got)
	}
}
