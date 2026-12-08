// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pion/webrtc/v4"

	"github.com/sugarfree90/HermesOnline/server/internal/amp"
	"github.com/sugarfree90/HermesOnline/server/internal/api"
	"github.com/sugarfree90/HermesOnline/server/internal/cat"
	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
	"github.com/sugarfree90/HermesOnline/server/internal/extcat"
	"github.com/sugarfree90/HermesOnline/server/internal/hl2"
	"github.com/sugarfree90/HermesOnline/server/internal/power"
	"github.com/sugarfree90/HermesOnline/server/internal/rtc"
	"github.com/sugarfree90/HermesOnline/server/internal/station"
	"github.com/sugarfree90/HermesOnline/server/internal/webui"
)

// serveConfig holds every server setting (flags override environment).
type serveConfig struct {
	HTTPAddr     string
	DataDir      string
	Sim          bool
	RadioAddr    string
	SampleRate   int
	InitialHz    float64
	explicit     map[string]bool // flags given on the command line
	UDPPort      int
	ICETCP       bool
	NAT1To1      []string
	Ifaces       []string
	ifaceStr     string
	STUN         []string
	natStr       string
	stunStr      string
	AuthMode     string
	Password     string
	PasswordHash string
	SecureCookie bool
	HTTPSAddr    string // built-in HTTPS listener ("" = off)
	TLSCert      string
	TLSKey       string
	TLSHosts     string
	DevCORS      bool
	WebDir       string
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

// hl2AddrEnv reads HL2_ADDR, falling back to HL2_HOST; "auto" means
// broadcast discovery.
func hl2AddrEnv() string {
	v := env("HL2_ADDR", env("HL2_HOST", ""))
	if strings.EqualFold(v, "auto") {
		return ""
	}
	return v
}

func envBool(k string) bool {
	v := strings.ToLower(os.Getenv(k))
	return v == "1" || v == "true" || v == "yes"
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv(k)), 64); err == nil {
		return v
	}
	return def
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func registerServeFlags(fs *flag.FlagSet) *serveConfig {
	c := &serveConfig{explicit: map[string]bool{}}
	fs.StringVar(&c.HTTPAddr, "listen", env("HTTP_ADDR", ":8090"), "HTTP / WebSocket listen address (HTTP_ADDR)")
	fs.StringVar(&c.DataDir, "data", env("DATA_DIR", "/data"), "data directory: config.json, presets, JWT secret, FFTW wisdom, TX log (DATA_DIR)")
	fs.BoolVar(&c.Sim, "sim", envBool("HERMES_SIM"), "use the built-in HL2 simulator instead of a radio (HERMES_SIM)")
	fs.StringVar(&c.RadioAddr, "radio", hl2AddrEnv(), "HL2 address ip[:port]; empty = broadcast discovery (HL2_ADDR, alias HL2_HOST; \"auto\" = discovery)")
	fs.Float64Var(&c.InitialHz, "initial-hz", envFloat("HERMES_INITIAL_HZ", 0), "starting VFO A/B frequency in Hz (default 7100000) (HERMES_INITIAL_HZ)")
	fs.IntVar(&c.SampleRate, "rate", envInt("HL2_SAMPLE_RATE", 192000), "IQ sample rate 48000/96000/192000/384000 (HL2_SAMPLE_RATE)")
	fs.IntVar(&c.UDPPort, "webrtc-port", envInt("WEBRTC_UDP_PORT", 50000), "single ICE UDP mux port (WEBRTC_UDP_PORT)")
	fs.BoolVar(&c.ICETCP, "webrtc-tcp", envBool("WEBRTC_TCP"), "also accept ICE-TCP on the same port (WEBRTC_TCP)")
	fs.StringVar(&c.natStr, "nat1to1", env("WEBRTC_NAT1TO1_IPS", ""), "comma-separated public IPs advertised as extra candidates (WEBRTC_NAT1TO1_IPS)")
	fs.StringVar(&c.ifaceStr, "webrtc-interfaces", env("WEBRTC_INTERFACES", ""), "comma-separated interfaces advertised as ICE host candidates; empty = all except docker/bridge/veth (WEBRTC_INTERFACES)")
	fs.StringVar(&c.stunStr, "stun", env("WEBRTC_STUN", ""), "comma-separated STUN/TURN URLs, optional (WEBRTC_STUN)")
	fs.StringVar(&c.AuthMode, "auth", env("AUTH_MODE", ""), "access: none | password; empty = chosen in the web UI on the first start and kept in DATA_DIR/auth.json. ADMIN_PASSWORD / ADMIN_PASSWORD_HASH imply password (AUTH_MODE)")
	fs.BoolVar(&c.SecureCookie, "secure-cookie", envBool("SECURE_COOKIE"), "mark the session cookie Secure on every response; by default only HTTPS requests (direct or X-Forwarded-Proto: https) get a Secure cookie (SECURE_COOKIE)")
	fs.StringVar(&c.HTTPSAddr, "https-listen", env("HTTPS_ADDR", ""), "HTTPS listen address, e.g. :8091; empty = off. Needed for the microphone when the page is not on localhost (HTTPS_ADDR)")
	fs.StringVar(&c.TLSCert, "tls-cert", env("TLS_CERT", ""), "PEM certificate (chain) for HTTPS; empty = issued by the station CA in DATA_DIR/tls (TLS_CERT)")
	fs.StringVar(&c.TLSKey, "tls-key", env("TLS_KEY", ""), "PEM private key for -tls-cert (TLS_KEY)")
	fs.StringVar(&c.TLSHosts, "tls-hosts", env("TLS_HOSTS", ""), "extra comma-separated names / IPs for the station certificate, e.g. a VPN address (TLS_HOSTS)")
	fs.BoolVar(&c.DevCORS, "dev", envBool("HERMES_DEV"), "allow the Vite dev server origin http://localhost:5173 (HERMES_DEV)")
	fs.StringVar(&c.WebDir, "web-dir", env("WEB_DIR", ""), "serve the frontend from this directory instead of the embedded build (WEB_DIR)")
	c.Password = os.Getenv("ADMIN_PASSWORD")
	c.PasswordHash = os.Getenv("ADMIN_PASSWORD_HASH")
	return c
}

func runServe(c *serveConfig) int {
	c.NAT1To1, c.STUN, c.Ifaces = splitList(c.natStr), splitList(c.stunStr), splitList(c.ifaceStr)
	logger := log.New(os.Stderr, "", log.LstdFlags|log.Lmicroseconds)
	logf := logger.Printf
	logf("HermesOnline %s starting (WDSP %s, sim=%v)", version, dsp.FormatWDSPVersion(dsp.WDSPVersion()), c.Sim)
	if err := dsp.CheckVersion(); err != nil {
		logf("FATAL: %v", err)
		return 1
	}
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		logf("FATAL: data directory: %v", err)
		return 1
	}
	// FFTW wisdom: load it when present (fast start). Building it takes
	// many minutes, so it is never done implicitly: see --build-wisdom.
	if _, err := os.Stat(dsp.WisdomPath(c.DataDir)); err == nil {
		if r, err := dsp.InitWisdom(c.DataDir); err != nil {
			logf("FFTW wisdom: %v", err)
		} else {
			logf("FFTW wisdom: %s", r)
		}
	} else {
		logf("FFTW wisdom: none in %s (run --build-wisdom once for faster starts)", c.DataDir)
	}

	auth, err := api.NewAuth(api.AuthConfig{Mode: c.AuthMode, Password: c.Password, PasswordHash: c.PasswordHash,
		DataDir: c.DataDir, Secure: c.SecureCookie})
	if err != nil {
		logf("FATAL: %v", err)
		return 1
	}
	store, err := api.NewStore(c.DataDir)
	if err != nil {
		logf("FATAL: %v", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	baseCal := dsp.DefaultHL2CalOffsetDb
	if c.Sim {
		baseCal = dsp.DefaultSimCalOffsetDb
	}
	h := applyHL2Config(c, store, logf)
	engCfg := dsp.Config{
		RNNoiseModel: findModel(),
		CalOffsetDb:  baseCal + h.SMeterCalDb,
		CalOffsetSet: true,
	}
	if !c.Sim {
		engCfg.MinDb, engCfg.MaxDb = -145, 5
		engCfg.RetuneDelayS = 0.015 // EP2 carousel -> HL2 FPGA -> EP6 IQ pipeline latency
	}
	cal := hl2.DefaultCalibration()
	if h.BridgeVolt > 0 {
		cal.BridgeVolt = h.BridgeVolt
	}
	if h.SWRMinFwdW > 0 {
		cal.SWRMinFwdW = h.SWRMinFwdW
	}
	sf := safetyConfigFrom(store, logf)
	bp := bandplanConfigFrom(store, logf)
	st := station.New(station.Config{Sim: c.Sim, RadioAddr: c.RadioAddr, SampleRate: c.SampleRate,
		Engine: engCfg, Calibration: cal, Watchdog: sf.watchdog(), MaxDrive: sf.MaxDrive, WaitForRadio: !c.Sim, InitialHz: c.InitialHz,
		IOBoardControl: ioboardControlFrom(store, logf), SimIOBoard: true, Bandplan: bp, HL2: h,
		StatePath: filepath.Join(c.DataDir, "state.json"), TxLogDir: filepath.Join(c.DataDir, "txlog"), Logf: logf})
	if raw, err := store.Config(); err == nil {
		if _, atuAuto := ioboardSettingsFromRaw(raw, logf); atuAuto != nil {
			st.SetIOBoardATUAuto(*atuAuto)
		}
	}
	// The radio power switch first: a radio switched off by it must come on
	// before the station waits for it.
	pwr := power.New(logf)
	defer pwr.Close()
	applyPower := func(raw json.RawMessage) {
		pc := powerConfigFromRaw(raw, logf)
		pwr.Reconfigure(pc)
		if pc.Usable() {
			st.SetPowerSwitch(pwr, pc.HoldOn(), pc.MinOff())
		} else {
			st.SetPowerSwitch(nil, 0, 0)
		}
	}
	if raw, err := store.Config(); err == nil {
		applyPower(raw)
	}
	start := time.Now()
	stopWaiting := func() {}
	if !c.Sim {
		stopWaiting = serveWaitingPage(c.HTTPAddr, version, logf)
	}
	err = st.Start(ctx)
	stopWaiting()
	if err != nil {
		logf("FATAL: station: %v", err)
		return 1
	}
	defer st.Close()
	logf("station ready in %v (radio %s)", time.Since(start).Round(time.Millisecond), st.State().Radio.Addr)

	var ice []webrtc.ICEServer
	if len(c.STUN) > 0 {
		ice = []webrtc.ICEServer{{URLs: c.STUN}}
	}
	eng := st.Engine()
	rtcSrv, err := rtc.NewServer(rtc.Config{UDPPort: c.UDPPort, TCP: c.ICETCP, NAT1To1IPs: c.NAT1To1, Interfaces: c.Ifaces, ICEServers: ice, Logf: logf},
		rtc.Deps{Audio: eng.Audio(), Spectrum: eng.Spectrum(), IFSpectrum: eng.IFSpectrum(), Mic: func(id string, pcm []float32) {
			if st.MicAllowed(id) {
				eng.PushMic(pcm)
			}
		}})
	if err != nil {
		logf("FATAL: %v", err)
		return 1
	}
	defer rtcSrv.Close()
	go rtcSrv.Run(ctx)
	logf("WebRTC ICE UDP mux on %s", rtcSrv.UDPAddr())

	ampSvc := startAmp(ctx, st, store, logf)
	extSvc := startExtCAT(ctx, st, store, logf)
	defer extSvc.Close()

	var web fs.FS = webui.FS()
	if c.WebDir != "" {
		web = os.DirFS(c.WebDir)
	}
	var catSrv *cat.Server // created below, once the API knows the operators
	var tciSrv *cat.TCIServer
	apiSrv := api.NewServer(api.Options{Station: st, RTC: rtcSrv, Auth: auth, Store: store, Version: version,
		Sim: c.Sim, DevCORS: c.DevCORS, Web: web, Logf: logf,
		ExtraRoutes: map[string]http.Handler{
			"POST /api/amp/telemetry": ampSvc.PushHandler(auth.Authenticated),
			"POST /api/amp/command":   ampSvc.CommandHandler(),
			"GET /api/amp":            http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, ampSvc.Telemetry()) }),
			"GET /api/amp/raw":        http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, ampSvc.Raw()) }),
		},
		// The push endpoint checks X-Amp-Token itself (falls back to the
		// session cookie when no token is configured).
		PublicRoutes: map[string]bool{"POST /api/amp/telemetry": true},
		OnConfigChange: func(raw json.RawMessage) {
			ampSvc.Reconfigure(ampConfigFrom(raw, logf))
			extSvc.Reconfigure(extcatConfigFromRaw(raw, logf))
			if catSrv != nil {
				if err := catSrv.Reconfigure(catConfigFrom(raw, logf)); err != nil {
					logf("%v", err)
				}
			}
			if tciSrv != nil {
				if err := tciSrv.Reconfigure(tciConfigFrom(raw, logf)); err != nil {
					logf("%v", err)
				}
			}
			st.ApplyHL2Config(hl2ConfigFromRaw(raw, logf), baseCal)
			ioCtrl, ioAtuAuto := ioboardSettingsFromRaw(raw, logf)
			st.SetIOBoardControl(ioCtrl)
			if ioAtuAuto != nil {
				st.SetIOBoardATUAuto(*ioAtuAuto)
			}
			sfNew := safetyConfigFromRaw(raw, logf)
			st.ApplySafetyConfig(sfNew.watchdog(), sfNew.MaxDrive)
			st.SetBandplan(bandplanConfigFromRaw(raw, logf))
			applyPower(raw)
		},
		HealthExtra: func() map[string]any {
			t, cfg := ampSvc.Telemetry(), ampSvc.Config()
			a := map[string]any{"enabled": t.Enabled, "source": t.Source, "connected": t.Connected, "stale": t.Stale}
			if cfg.Enabled && cfg.Source == "mqtt" {
				a["broker"] = cfg.MQTT.Broker
			}
			h := map[string]any{"amp": a, "ext_cat": extSvc.State(), "power_switch": pwr.Status()}
			if _, port, err := net.SplitHostPort(c.HTTPSAddr); err == nil {
				h["https_port"] = port // the UI links there when opened over plain HTTP
			}
			if catSrv != nil {
				if addr := catSrv.Addr(); addr != nil {
					h["cat"] = map[string]any{"listen": addr.String()}
				}
			}
			if tciSrv != nil {
				if addr := tciSrv.Addr(); addr != nil {
					h["tci"] = map[string]any{"listen": addr.String()}
				}
			}
			return h
		},
	})
	catSrv = cat.New(stationCAT{st}, apiSrv.ActiveOperator, logf)
	if raw, err := store.Config(); err == nil {
		if err := catSrv.Reconfigure(catConfigFrom(raw, logf)); err != nil {
			logf("%v", err)
		}
	}
	defer catSrv.Close()
	tciSrv = cat.NewTCI(stationCAT{st}, apiSrv.ActiveOperator, logf)
	if raw, err := store.Config(); err == nil {
		if err := tciSrv.Reconfigure(tciConfigFrom(raw, logf)); err != nil {
			logf("%v", err)
		}
	}
	defer tciSrv.Close()

	ln, err := net.Listen("tcp", c.HTTPAddr)
	if err != nil {
		logf("FATAL: %v", err)
		return 1
	}
	handler := apiSrv.Handler()
	var hss *http.Server
	if c.HTTPSAddr != "" {
		tm, err := loadOrCreateTLS(filepath.Join(c.DataDir, "tls"), c.TLSCert, c.TLSKey, tlsHosts(c.TLSHosts), time.Now())
		if err != nil {
			logf("FATAL: HTTPS: %v", err)
			return 1
		}
		handler = withCADownload(handler, tm.caPEM)
		lns, err := net.Listen("tcp", c.HTTPSAddr)
		if err != nil {
			logf("FATAL: %v", err)
			return 1
		}
		hss = &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second,
			TLSConfig: &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{tm.cert}}}
		if tm.caPEM != nil {
			logf("HTTPS on %s, station certificate for %s (install the CA from /hermes-ca.crt)", lns.Addr(), strings.Join(tm.hosts, ", "))
		} else {
			logf("HTTPS on %s (%s)", lns.Addr(), c.TLSCert)
		}
		go func() {
			// plain HTTP on this port gets a redirect to https:// (sniffListener)
			if err := hss.ServeTLS(newSniffListener(lns), "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logf("HTTPS: %v", err)
			}
		}()
	}
	hs := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = hs.Shutdown(sctx)
		if hss != nil {
			_ = hss.Shutdown(sctx)
		}
	}()
	logf("HTTP API on %s (auth %s, UI %v)", ln.Addr(), auth.Mode(), web != nil)
	if auth.Mode() == api.AuthSetup {
		choice := " (or choose no password)"
		if !auth.AllowNone() {
			choice = " (AUTH_MODE=password: no password is not offered)"
		}
		logf("access not set up yet: open the web UI and set a password%s; the station stays locked until then", choice)
	}
	if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logf("HTTP: %v", err)
		return 1
	}
	logf("shutting down")
	return 0
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// The TX timeout may be set from 10 s to 24 h, or turned off (tot_off).
const (
	minTOTSeconds = 10
	maxTOTSeconds = 24 * 60 * 60
)

// safetyFileConfig is the "safety" section of config.json. The drive, SWR
// and temperature limits may only be stricter than the built-in ones (full
// drive, SWR 2.5, 55 °C); the TX timeout is the operator's choice: any
// length (default 180 s) or none. Applied at start-up and on every save.
type safetyFileConfig struct {
	MaxDrive       float64 `json:"max_drive,omitempty"`         // 0..1 of full power
	SWRLimit       float64 `json:"swr_limit,omitempty"`         // 1.2..2.5
	TempLimitC     float64 `json:"temp_limit_c,omitempty"`      // 30..55 °C
	TOTSeconds     int     `json:"tot_s,omitempty"`             // 10 s..24 h (0 = 180 s)
	TOTOff         bool    `json:"tot_off,omitempty"`           // no TX time limit
	SWRProtection  *bool   `json:"swr_protection,omitempty"`    // nil/true = enabled
	SWRWindBack    bool    `json:"swr_wind_back,omitempty"`     // auto drive foldback on high SWR
	SWRTuneIgnoreW float64 `json:"swr_tune_ignore_w,omitempty"` // 0..5 W ignored during TUNE
}

func safetyConfigFrom(store *api.Store, logf func(string, ...any)) safetyFileConfig {
	raw, _ := store.Config()
	return safetyConfigFromRaw(raw, logf)
}

func safetyConfigFromRaw(raw json.RawMessage, logf func(string, ...any)) safetyFileConfig {
	var f struct {
		Safety safetyFileConfig `json:"safety"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &f); err != nil {
			logf("config.json safety section: %v", err)
		}
	}
	s := f.Safety
	clampTo := func(name string, v *float64, lo, hi float64) {
		if *v == 0 {
			return
		}
		if *v < lo || *v > hi {
			logf("config.json: safety.%s %.2f outside %.2f..%.2f ignored (only stricter limits are allowed)", name, *v, lo, hi)
			*v = 0
		}
	}
	clampTo("max_drive", &s.MaxDrive, 0.01, 1)
	clampTo("swr_limit", &s.SWRLimit, 1.2, 2.5)
	clampTo("temp_limit_c", &s.TempLimitC, 30, 55)
	clampTo("swr_tune_ignore_w", &s.SWRTuneIgnoreW, 0.05, 5.0)
	if s.TOTSeconds != 0 && (s.TOTSeconds < minTOTSeconds || s.TOTSeconds > maxTOTSeconds) {
		logf("config.json: safety.tot_s %d outside %d..%d ignored", s.TOTSeconds, minTOTSeconds, maxTOTSeconds)
		s.TOTSeconds = 0
	}
	if s != (safetyFileConfig{}) {
		tot := strconv.Itoa(s.TOTSeconds) + "s (0 = default)"
		if s.TOTOff {
			tot = "off"
		}
		logf("TX safety limits from config.json: max_drive=%.2f swr=%.2f temp=%.0f°C tot=%s", s.MaxDrive, s.SWRLimit, s.TempLimitC, tot)
	}
	return s
}

func bandplanConfigFrom(store *api.Store, logf func(string, ...any)) station.BandplanConfig {
	raw, _ := store.Config()
	return bandplanConfigFromRaw(raw, logf)
}

func bandplanConfigFromRaw(raw json.RawMessage, logf func(string, ...any)) station.BandplanConfig {
	var f struct {
		Bandplan *station.BandplanConfig `json:"bandplan"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &f); err != nil {
			logf("config.json bandplan section: %v", err)
		}
	}
	if f.Bandplan == nil {
		return station.DefaultBandplanConfig()
	}
	return f.Bandplan.Normalize()
}

func ioboardSettingsFromRaw(raw json.RawMessage, logf func(string, ...any)) (bool, *bool) {
	var f struct {
		IOBoard struct {
			Control bool  `json:"control"`
			ATUAuto *bool `json:"atu_auto"`
		} `json:"ioboard"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &f); err != nil {
			logf("config.json ioboard section: %v", err)
		}
	}
	return f.IOBoard.Control, f.IOBoard.ATUAuto
}

func ioboardControlFromRaw(raw json.RawMessage, logf func(string, ...any)) bool {
	ctrl, _ := ioboardSettingsFromRaw(raw, logf)
	return ctrl
}

// ioboardControlFrom reads config.json "ioboard": {"control": true}: allow
// writes to an HL2 IO board (band data, antennas, ATU tune). Off by default:
// the board is then only detected and its status read.
func ioboardControlFrom(store *api.Store, logf func(string, ...any)) bool {
	raw, err := store.Config()
	if err != nil {
		return false
	}
	on := ioboardControlFromRaw(raw, logf)
	if on {
		logf("IO board control enabled (config.json ioboard.control)")
	}
	return on
}

func (s safetyFileConfig) watchdog() dsp.WatchdogConfig {
	swrDisabled := s.SWRProtection != nil && !*s.SWRProtection
	return dsp.WatchdogConfig{
		SWRLimit:              s.SWRLimit,
		TempLimitC:            s.TempLimitC,
		TOT:                   time.Duration(s.TOTSeconds) * time.Second,
		TOTDisabled:           s.TOTOff,
		SWRProtectionDisabled: swrDisabled,
		SWRWindBack:           s.SWRWindBack,
		SWRTuneIgnoreW:        s.SWRTuneIgnoreW,
	}
}

func hl2ConfigFromRaw(raw json.RawMessage, logf func(string, ...any)) hl2.HardwareConfig {
	var f struct {
		HL2 hl2.HardwareConfig `json:"hl2"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &f); err != nil {
			logf("config.json hl2 section: %v", err)
		}
	}
	return f.HL2
}

func applyHL2Config(c *serveConfig, store *api.Store, logf func(string, ...any)) hl2.HardwareConfig {
	raw, _ := store.Config()
	h := hl2ConfigFromRaw(raw, logf)
	if h.SampleRate != 0 && !c.explicit["rate"] && os.Getenv("HL2_SAMPLE_RATE") == "" {
		switch h.SampleRate {
		case 48000, 96000, 192000, 384000:
			c.SampleRate = h.SampleRate
		default:
			logf("config.json: unsupported hl2.sample_rate %d ignored", h.SampleRate)
		}
	}
	if h.Addr != "" && !c.explicit["radio"] && hl2AddrEnv() == "" {
		c.RadioAddr = h.Addr
	}
	return h
}

// powerConfigFromRaw reads config.json "power_switch" (MQTT_BROKER is the
// default broker, as for the amplifier).
func powerConfigFromRaw(raw json.RawMessage, logf func(string, ...any)) power.Config {
	var c struct {
		P power.Config `json:"power_switch"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			logf("config.json power_switch section: %v", err)
		}
	}
	if c.P.Broker == "" {
		c.P.Broker = os.Getenv("MQTT_BROKER")
	}
	return c.P
}

func ampConfigFrom(raw json.RawMessage, logf func(string, ...any)) amp.Config {
	var c struct {
		Amp amp.Config `json:"amp"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &c); err != nil {
			logf("config.json amp section: %v", err)
		}
	}
	// MQTT_BROKER (docker-compose) is the default broker when config.json
	// does not name one.
	if c.Amp.MQTT.Broker == "" {
		c.Amp.MQTT.Broker = os.Getenv("MQTT_BROKER")
	}
	return c.Amp
}

// startAmp creates the amplifier service from config.json and wires it to
// the station: telemetry into meters / `amp` events, commands, the safety
// interlock, and band publishing on band changes.
func startAmp(ctx context.Context, st *station.Station, store *api.Store, logf func(string, ...any)) *amp.Service {
	raw, err := store.Config()
	if err != nil {
		logf("config.json: %v", err)
	}
	wd := st.Watchdog()
	svc := amp.NewService(ampConfigFrom(raw, logf), amp.Hooks{
		TX:              st.Transmitting,
		ForceDropTX:     st.ForceDropTX,
		InterlockReason: wd.Interlock,
		ClearInterlock:  st.ClearInterlock,
		OnChange:        func(t amp.Telemetry) { st.PublishAmp(t) },
		Logf:            logf,
	}, nil)
	st.SetAmpHooks(station.AmpHooks{Telemetry: svc.JSON, Command: svc.Command})
	go svc.Run(ctx)
	events, cancel := st.Subscribe()
	go func() {
		defer cancel()
		s0 := st.State()
		svc.BandChanged(s0.Band, s0.VFOA)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if p, isPatch := ev.Data.(map[string]json.RawMessage); isPatch && ev.Type == station.EventPatch {
					if _, b := p["band"]; b {
						s := st.State()
						svc.BandChanged(s.Band, s.VFOA)
					} else if _, f := p["vfo_a"]; f {
						s := st.State()
						svc.BandChanged(s.Band, s.VFOA)
					}
				}
			}
		}
	}()
	if svc.Config().Enabled {
		logf("amplifier: %s telemetry, interlock %v", svc.Config().Source, svc.Config().InterlockEnabled)
	}
	return svc
}

func extcatConfigFromRaw(raw json.RawMessage, logf func(string, ...any)) extcat.Config {
	var f struct {
		ExtCAT extcat.Config `json:"ext_cat"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &f); err != nil {
			logf("config.json ext_cat section: %v", err)
		}
	}
	return f.ExtCAT
}

func txFreqFromState(s station.State) int64 {
	hz := s.VFOA
	if s.Split && s.VFOB > 0 {
		hz = s.VFOB
	}
	return int64(hz)
}

func startExtCAT(ctx context.Context, st *station.Station, store *api.Store, logf func(string, ...any)) *extcat.Service {
	raw, _ := store.Config()
	cfg := extcatConfigFromRaw(raw, logf)
	svc := extcat.New(ctx, cfg, extcat.Hooks{
		OnTrip:  func(reason string) { st.ForceDropTX(reason) },
		OnState: func(es extcat.State) { st.SetExtCATState(es) },
		Logf:    logf,
	})
	st.SetExtCATState(svc.State())
	st.SetExtCATHook(func(action string, args json.RawMessage) error {
		var p struct {
			Action string `json:"action"`
			On     *bool  `json:"on"`
			Raw    string `json:"raw"`
		}
		if len(args) > 0 {
			_ = json.Unmarshal(args, &p)
		}
		if action == "" {
			action = p.Action
		}
		switch action {
		case "tune":
			on := !svc.State().Tuning
			if p.On != nil {
				on = *p.On
			}
			return svc.Tune(on)
		case "reset_trip":
			return svc.ResetTrip()
		case "poll":
			if _, err := svc.SendRaw("ZZZA;"); err != nil {
				return err
			}
			_, err := svc.SendRaw("ZZZS;")
			return err
		case "raw":
			_, err := svc.SendRaw(p.Raw)
			return err
		default:
			return errors.New("unknown ext_cat action")
		}
	})
	events, cancel := st.Subscribe()
	go func() {
		defer cancel()
		s0 := st.State()
		svc.SetFreqHz(txFreqFromState(s0))
		svc.SetAntennas(s0.IOBoard.RxAnt, s0.IOBoard.TxAnt)
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-events:
				if !ok {
					return
				}
				if p, isPatch := ev.Data.(map[string]json.RawMessage); isPatch && ev.Type == station.EventPatch {
					_, fBand := p["band"]
					_, fA := p["vfo_a"]
					_, fB := p["vfo_b"]
					_, fSp := p["split"]
					_, fIO := p["ioboard"]
					if fBand || fA || fB || fSp || fIO {
						s := st.State()
						if fBand || fA || fB || fSp {
							svc.SetFreqHz(txFreqFromState(s))
						}
						if fIO {
							svc.SetAntennas(s.IOBoard.RxAnt, s.IOBoard.TxAnt)
						}
					}
				}
			}
		}
	}()
	return svc
}

// findModel locates the RNNoise model next to the binary or in the repo.
func findModel() string {
	cands := []string{os.Getenv("RNNOISE_MODEL"), "/usr/share/hermes-online/rnnoise-default.bin", "native/assets/rnnoise-default.bin",
		"../native/assets/rnnoise-default.bin"}
	if exe, err := os.Executable(); err == nil {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "rnnoise-default.bin"))
	}
	for _, p := range cands {
		if p == "" {
			continue
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}
