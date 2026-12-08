// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

const waitingHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="5">
<title>HermesOnline - waiting for the radio</title>
<style>body{background:#0b1220;color:#cbd5e1;font:16px system-ui,sans-serif;display:grid;place-items:center;height:100vh;margin:0}
div{max-width:32rem;text-align:center}h1{font-size:1.25rem;color:#f1f5f9}small{color:#64748b}</style></head>
<body><div><h1>Waiting for the Hermes-Lite 2&hellip;</h1>
<p>The server is up, but no radio answered discovery yet. Switch the HL2 on and check its network cable;
this page reloads every 5&nbsp;s and the cockpit appears as soon as the radio is found.</p>
<small>HermesOnline %VERSION%</small></div></body></html>`

// serveWaitingPage answers on the HTTP address while the station waits for
// the radio (no API, no auth: nothing to control yet). The returned func
// shuts it down so the real API can bind the same address.
func serveWaitingPage(addr, ver string, logf func(string, ...any)) func() {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logf("waiting page: %v", err)
		return func() {}
	}
	started := time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable) // not healthy until the radio streams
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "waiting_for_radio", "version": ver,
			"mode": "real", "radio": map[string]any{"connected": false}, "waiting_s": int(time.Since(started).Seconds())})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.Error(w, "waiting for the radio", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(strings.ReplaceAll(waitingHTML, "%VERSION%", ver)))
	})
	hs := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logf("waiting page: %v", err)
		}
	}()
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hs.Shutdown(ctx)
	}
}
