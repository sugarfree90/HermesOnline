// SPDX-License-Identifier: GPL-2.0-or-later

package amp

import (
	"encoding/json"
	"testing"
)

// A flat telemetry document as sent by a typical ESP32 MQTT bridge for a
// 50 W amplifier: 0/1 TX flag mapped to a state, alarm bits as custom
// fields whose "crit" status trips the interlock.
func TestMapFlatBridgeJSON(t *testing.T) {
	cfg := Config{
		Enabled: true, Source: SourceMQTT, InterlockEnabled: true,
		Fields: map[string]FieldMap{
			FieldFwdW:     {Path: "pwr_fwd", WarnAbove: f64(55)},
			FieldRefW:     {Path: "pwr_ref", WarnAbove: f64(5), CritAbove: f64(10)},
			FieldSWR:      {Path: "vswr", WarnAbove: f64(2), CritAbove: f64(3)},
			FieldTempC:    {Path: "temp_c", WarnAbove: f64(60), CritAbove: f64(70)},
			FieldVoltageV: {Path: "vdd", WarnAbove: f64(15), CritAbove: f64(16)},
			FieldBand:     {Path: "band"},
			FieldState:    {Path: "tx"},
		},
		StateMap: map[string]string{"0": "RX", "1": "TX"},
		CustomFields: []CustomField{
			{Key: "swr_alarm", Label: "Alarm SWR", Path: "swr_alarm", CritAbove: f64(0.5)},
			{Key: "pwr_alarm", Label: "Alarm mocy", Path: "pwr_alarm", CritAbove: f64(0.5)},
		},
	}
	doc := func(s string) any {
		var d any
		if err := json.Unmarshal([]byte(s), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	tel := Map(&cfg, doc(`{"pwr_fwd":42.5,"pwr_ref":0.8,"vswr":1.32,"tx":1,"temp_c":38.4,"vdd":13.7,"band":"20m","swr_alarm":0,"pwr_alarm":0,"temp_alarm":0,"any_alarm":0}`))
	if *tel.FwdW != 42.5 || *tel.RefW != 0.8 || *tel.Swr != 1.32 || *tel.TempC != 38.4 || *tel.VoltageV != 13.7 || *tel.Band != "20m" || *tel.State != "TX" {
		t.Fatalf("mapped %+v", tel)
	}
	if tel.Status != StatusOK || tel.CurrentA != nil {
		t.Fatalf("status %q current %v", tel.Status, tel.CurrentA)
	}
	tel = Map(&cfg, doc(`{"pwr_fwd":0,"pwr_ref":0,"vswr":1,"tx":0,"temp_c":25,"vdd":13.8,"band":"40m","swr_alarm":1,"pwr_alarm":0}`))
	if *tel.State != "RX" || tel.Status != StatusCrit || tel.CustomFields[0].Status != StatusCrit {
		t.Fatalf("alarm not critical: %+v", tel)
	}
}

func TestTelemetryListsConfiguredCommands(t *testing.T) {
	s := NewService(Config{Enabled: true, Source: SourceMQTT, Commands: map[string]CommandSpec{
		"standby": {MQTTPayload: "stby"}, "operate": {MQTTPayload: "oper"}, "reset_fault": {},
	}}, Hooks{}, nil)
	if c := s.Telemetry().Commands; len(c) != 2 || c[0] != "operate" || c[1] != "standby" {
		t.Fatalf("commands %v", c)
	}
	if c := NewService(Config{Enabled: true}, Hooks{}, nil).Telemetry().Commands; c == nil || len(c) != 0 {
		t.Fatalf("no commands -> %v, want []", c)
	}
}
