// SPDX-License-Identifier: GPL-2.0-or-later

// Package amp integrates an external power amplifier: telemetry over MQTT,
// HTTP push or HTTP poll, declarative JSON field mapping (standard fields
// plus user-defined custom fields), amplifier commands and the TX safety
// interlock.
package amp

// Sources.
const (
	SourceMQTT     = "mqtt"
	SourceHTTPPush = "http_push"
	SourceHTTPPoll = "http_poll"
)

// Canonical amplifier states.
const (
	StateStandby = "STANDBY"
	StateOperate = "OPERATE"
	StateTX      = "TX"
	StateFault   = "FAULT"
	StateWarmup  = "WARMUP"
)

// Status levels for fields and the whole amplifier.
const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusCrit    = "crit"
	StatusMissing = "missing"
)

// Standard field keys (Config.Fields).
const (
	FieldFwdW        = "fwd_w"
	FieldRefW        = "ref_w"
	FieldSWR         = "swr"
	FieldTempC       = "temp_c"
	FieldVoltageV    = "voltage_v"
	FieldCurrentA    = "current_a"
	FieldBand        = "band"
	FieldState       = "state"
	FieldFaultReason = "fault_reason"
)

// FieldMap maps one value from the amplifier JSON: value = raw*scale+offset
// (scale 0 means 1).
type FieldMap struct {
	Path      string   `json:"path"`
	Scale     float64  `json:"scale,omitempty"`
	Offset    float64  `json:"offset,omitempty"`
	WarnAbove *float64 `json:"warn_above,omitempty"`
	CritAbove *float64 `json:"crit_above,omitempty"`
}

// CustomField is a user-defined tile.
type CustomField struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Path      string   `json:"path"`
	Unit      string   `json:"unit,omitempty"`
	Precision int      `json:"precision,omitempty"`
	Scale     float64  `json:"scale,omitempty"`
	Offset    float64  `json:"offset,omitempty"`
	WarnAbove *float64 `json:"warn_above,omitempty"`
	CritAbove *float64 `json:"crit_above,omitempty"`
}

// MQTTConfig configures the MQTT provider.
type MQTTConfig struct {
	Broker           string `json:"broker,omitempty"` // default tcp://127.0.0.1:1883
	Username         string `json:"username,omitempty"`
	Password         string `json:"password,omitempty"`
	ClientID         string `json:"client_id,omitempty"`
	TelemetryTopic   string `json:"telemetry_topic,omitempty"`
	CommandTopic     string `json:"command_topic,omitempty"`
	BandPublishTopic string `json:"band_publish_topic,omitempty"`
	BandRetain       bool   `json:"band_retain,omitempty"`
	// BandPayload: "band" publishes e.g. "20m", "hz" the VFO in Hz,
	// "json" {"band":"20m","hz":14200000}.
	BandPayload string `json:"band_payload,omitempty"`
}

// PollConfig configures the HTTP poll provider.
type PollConfig struct {
	URL        string `json:"url,omitempty"`
	IntervalMs int    `json:"interval_ms,omitempty"` // default 1000 (500..2000 sensible)
	TimeoutMs  int    `json:"timeout_ms,omitempty"`  // default 1000
}

// CommandSpec maps an operator command to an MQTT payload and/or HTTP POST.
type CommandSpec struct {
	MQTTPayload string `json:"mqtt_payload,omitempty"`
	HTTPURL     string `json:"http_url,omitempty"`
	HTTPBody    string `json:"http_body,omitempty"`
}

// Config is the `amp` section of config.json.
type Config struct {
	Enabled         bool    `json:"enabled"`
	Source          string  `json:"source"`
	StaleTimeoutSec float64 `json:"stale_timeout_sec,omitempty"` // default 5
	// Fields maps standard keys (fwd_w, ref_w, swr, temp_c, voltage_v,
	// current_a, band, state, fault_reason) to JSON paths.
	Fields map[string]FieldMap `json:"fields,omitempty"`
	// StateMap translates raw state values ("1", "oper", ...) to
	// STANDBY / OPERATE / TX / FAULT / WARMUP (case-insensitive keys).
	StateMap     map[string]string `json:"state_map,omitempty"`
	CustomFields []CustomField     `json:"custom_fields,omitempty"`

	InterlockEnabled     bool `json:"interlock_enabled"`
	FailSafeOnDisconnect bool `json:"fail_safe_on_disconnect,omitempty"`
	// PowerInMeter shows the amplifier's forward power in place of the
	// S-meter while transmitting (needs fwd_w mapped).
	PowerInMeter bool `json:"power_in_meter,omitempty"`
	// PowerMeterMaxW is the full scale of that meter in W (0 = it follows
	// the peak: 10, 25, 50, 100 ... W).
	PowerMeterMaxW float64 `json:"power_meter_max_w,omitempty"`

	MQTT MQTTConfig `json:"mqtt,omitempty"`
	Poll PollConfig `json:"poll,omitempty"`
	// PushToken, when set, is required in X-Amp-Token on HTTP push.
	PushToken string `json:"push_token,omitempty"`
	// Commands: operate, standby, reset_fault, custom (or any name).
	Commands map[string]CommandSpec `json:"commands,omitempty"`
}

// CustomFieldValue is a resolved custom field.
type CustomFieldValue struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Unit      string   `json:"unit,omitempty"`
	Precision int      `json:"precision"`
	Value     *float64 `json:"value,omitempty"`
	Text      *string  `json:"text,omitempty"`
	WarnAbove *float64 `json:"warn_above,omitempty"`
	CritAbove *float64 `json:"crit_above,omitempty"`
	Status    string   `json:"status"`
}

// Telemetry is the unified amplifier state shown in the UI.
type Telemetry struct {
	Enabled           bool     `json:"enabled"`
	Connected         bool     `json:"connected"`
	Stale             bool     `json:"stale"`
	LastUpdatedUnixMs int64    `json:"last_updated_unix_ms"`
	Source            string   `json:"source"`
	Status            string   `json:"status"` // worst of all fields
	Interlock         string   `json:"interlock,omitempty"`
	Error             string   `json:"error,omitempty"`
	FwdW              *float64 `json:"fwd_w"`
	RefW              *float64 `json:"ref_w"`
	Swr               *float64 `json:"swr"`
	TempC             *float64 `json:"temp_c"`
	VoltageV          *float64 `json:"voltage_v"`
	CurrentA          *float64 `json:"current_a"`
	Band              *string  `json:"band"`
	State             *string  `json:"state"`
	FaultReason       *string  `json:"fault_reason"`
	// FieldStatus holds warn/crit levels of the standard numeric fields.
	FieldStatus  map[string]string  `json:"field_status,omitempty"`
	CustomFields []CustomFieldValue `json:"custom_fields"`
	// Commands lists the configured operator commands (operate, standby,
	// reset_fault, ...), so the UI shows only buttons that do something.
	Commands []string `json:"commands"`
	// PowerInMeter: the cockpit shows fwd_w in place of the S-meter in TX.
	PowerInMeter   bool    `json:"power_in_meter,omitempty"`
	PowerMeterMaxW float64 `json:"power_meter_max_w,omitempty"`
}
