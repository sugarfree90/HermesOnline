// SPDX-License-Identifier: GPL-2.0-or-later

package amp

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Resolve walks a decoded JSON document along a dotted path with array
// indices: "power.fwd", "pa.temps[0].c", "[1].v", "a.b[2][0]". It returns
// false when any step is missing or of the wrong kind.
func Resolve(doc any, path string) (any, bool) {
	cur := doc
	p := strings.TrimSpace(path)
	if p == "" || p == "$" {
		return cur, true
	}
	p = strings.TrimPrefix(strings.TrimPrefix(p, "$"), ".")
	for len(p) > 0 {
		switch {
		case p[0] == '[':
			end := strings.IndexByte(p, ']')
			if end < 0 {
				return nil, false
			}
			idx, err := strconv.Atoi(strings.TrimSpace(p[1:end]))
			arr, ok := cur.([]any)
			if err != nil || !ok {
				return nil, false
			}
			if idx < 0 {
				idx += len(arr)
			}
			if idx < 0 || idx >= len(arr) {
				return nil, false
			}
			cur = arr[idx]
			p = p[end+1:]
		case p[0] == '.':
			p = p[1:]
		default:
			end := strings.IndexAny(p, ".[")
			if end < 0 {
				end = len(p)
			}
			key := p[:end]
			obj, ok := cur.(map[string]any)
			if !ok {
				return nil, false
			}
			cur, ok = obj[key]
			if !ok {
				return nil, false
			}
			p = p[end:]
		}
	}
	return cur, true
}

// ToFloat converts a JSON value to float64 (numbers, numeric strings,
// booleans as 0/1).
func ToFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x) && !math.IsInf(x, 0)
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

// ToString renders a JSON scalar as text.
func ToString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(x), true
	case nil:
		return "", false
	}
	return fmt.Sprint(v), true
}

func scaled(v, scale, offset float64) float64 {
	if scale == 0 {
		scale = 1
	}
	return v*scale + offset
}

func level(v float64, warn, crit *float64) string {
	switch {
	case crit != nil && v > *crit:
		return StatusCrit
	case warn != nil && v > *warn:
		return StatusWarn
	}
	return StatusOK
}

func worse(a, b string) string {
	rank := map[string]int{"": 0, StatusMissing: 0, StatusOK: 1, StatusWarn: 2, StatusCrit: 3}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// Map applies cfg to a decoded document and returns the mapped fields
// (connection / freshness fields are left to the service).
func Map(cfg *Config, doc any) Telemetry {
	t := Telemetry{FieldStatus: map[string]string{}, CustomFields: []CustomFieldValue{}, Status: StatusOK}
	num := func(key string) *float64 {
		fm, ok := cfg.Fields[key]
		if !ok || fm.Path == "" {
			return nil
		}
		raw, ok := Resolve(doc, fm.Path)
		if !ok {
			return nil
		}
		f, ok := ToFloat(raw)
		if !ok {
			return nil
		}
		v := scaled(f, fm.Scale, fm.Offset)
		st := level(v, fm.WarnAbove, fm.CritAbove)
		t.FieldStatus[key] = st
		t.Status = worse(t.Status, st)
		return &v
	}
	str := func(key string) *string {
		fm, ok := cfg.Fields[key]
		if !ok || fm.Path == "" {
			return nil
		}
		raw, ok := Resolve(doc, fm.Path)
		if !ok {
			return nil
		}
		s, ok := ToString(raw)
		if !ok {
			return nil
		}
		return &s
	}
	t.FwdW, t.RefW, t.Swr = num(FieldFwdW), num(FieldRefW), num(FieldSWR)
	t.TempC, t.VoltageV, t.CurrentA = num(FieldTempC), num(FieldVoltageV), num(FieldCurrentA)
	t.Band, t.FaultReason = str(FieldBand), str(FieldFaultReason)
	if s := str(FieldState); s != nil {
		st := NormalizeState(*s, cfg.StateMap)
		t.State = &st
		if st == StateFault {
			t.Status = StatusCrit
		}
	}
	// SWR from forward / reflected power when not mapped directly.
	if t.Swr == nil && t.FwdW != nil && t.RefW != nil && *t.FwdW > 0 {
		r := math.Sqrt(math.Max(0, *t.RefW) / *t.FwdW)
		if r < 0.999 {
			swr := math.Round((1+r)/(1-r)*100) / 100
			t.Swr = &swr
		}
	}
	for _, cf := range cfg.CustomFields {
		v := CustomFieldValue{Key: cf.Key, Label: cf.Label, Unit: cf.Unit, Precision: cf.Precision,
			WarnAbove: cf.WarnAbove, CritAbove: cf.CritAbove, Status: StatusMissing}
		if v.Label == "" {
			v.Label = cf.Key
		}
		if raw, ok := Resolve(doc, cf.Path); ok {
			if f, ok := ToFloat(raw); ok {
				x := scaled(f, cf.Scale, cf.Offset)
				v.Value = &x
				v.Status = level(x, cf.WarnAbove, cf.CritAbove)
				t.Status = worse(t.Status, v.Status)
			} else if s, ok := ToString(raw); ok {
				v.Text = &s
				v.Status = StatusOK
			}
		}
		t.CustomFields = append(t.CustomFields, v)
	}
	return t
}

// NormalizeState maps a raw state to the canonical names.
func NormalizeState(raw string, m map[string]string) string {
	r := strings.TrimSpace(raw)
	for k, v := range m {
		if strings.EqualFold(k, r) {
			return strings.ToUpper(v)
		}
	}
	u := strings.ToUpper(r)
	switch u {
	case "OPER", "ON", "OPERATE":
		return StateOperate
	case "STBY", "STANDBY", "OFF":
		return StateStandby
	case "TX", "TRANSMIT", "KEYED":
		return StateTX
	case "FAULT", "ERROR", "TRIP", "PROTECT":
		return StateFault
	case "WARMUP", "WARM", "WARMING":
		return StateWarmup
	}
	return u
}
