// SPDX-License-Identifier: GPL-2.0-or-later

// Command hermes-online is the HermesOnline server: a remote SDR transceiver
// for the Hermes-Lite 2 built on WDSP 2.11.
//
// Without a mode flag it runs the server: HL2 Protocol 1 client (or the
// built-in simulator with --sim), WDSP engine, TX watchdog, WebRTC and the
// HTTP / WebSocket API. Run with -h for every setting.
package main

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/dsp"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	fs := flag.NewFlagSet("hermes-online", flag.ContinueOnError)
	showVersion := fs.Bool("version", false, "print the HermesOnline and WDSP versions and exit")
	checkWDSP := fs.Bool("check-wdsp", false, "verify libwdsp.so (WDSP 2.11, 32-byte aligned allocator) and exit")
	simCheck := fs.Bool("sim-check", false, "stream from the built-in HL2 simulator and verify zero packet loss, then exit")
	simRate := fs.Int("sim-rate", 192000, "RX sample rate for --sim-check (48000, 96000, 192000, 384000)")
	simDur := fs.Duration("sim-duration", time.Second, "stream duration for --sim-check")
	buildWisdom := fs.Bool("build-wisdom", false, "plan FFTW wisdom into the data directory (slow, once) and exit")
	healthcheck := fs.Bool("healthcheck", false, "GET /api/health on the listen address and exit 0 when it answers 200 (Docker HEALTHCHECK)")
	sc := registerServeFlags(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fs.Visit(func(f *flag.Flag) { sc.explicit[f.Name] = true })

	switch {
	case *showVersion:
		fmt.Printf("HermesOnline %s (WDSP %s)\n", version, dsp.FormatWDSPVersion(dsp.WDSPVersion()))
		return 0
	case *healthcheck:
		return runHealthcheck(sc.HTTPAddr)
	case *checkWDSP:
		return checkWDSPLibrary()
	case *simCheck:
		return runSimCheck(*simRate, *simDur)
	case *buildWisdom:
		start := time.Now()
		r, err := dsp.InitWisdom(sc.DataDir)
		if err != nil {
			fmt.Printf("FAIL  FFTW wisdom: %v\n", err)
			return 1
		}
		fmt.Printf("OK    FFTW wisdom %s in %v: %s\n", r, time.Since(start).Round(time.Second), dsp.WisdomPath(sc.DataDir))
		return 0
	default:
		return runServe(sc)
	}
}

func checkWDSPLibrary() int {
	ok := true
	v := dsp.WDSPVersion()
	if err := dsp.CheckVersion(); err != nil {
		fmt.Printf("FAIL  WDSP version: %v\n", err)
		ok = false
	} else {
		fmt.Printf("OK    WDSP version: GetWDSPVersion() = %d (%s)\n", v, dsp.FormatWDSPVersion(v))
	}
	if err := dsp.CheckAlignment(); err != nil {
		fmt.Printf("FAIL  aligned allocator:\n%v\n", err)
		ok = false
	} else {
		fmt.Printf("OK    aligned allocator: wdsp_aligned_malloc/malloc0 return >= %d-byte aligned blocks\n", dsp.MinAlignment)
	}
	if !ok {
		return 1
	}
	return 0
}

// runHealthcheck probes the local API so the container image needs no curl.
func runHealthcheck(listen string) int {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		fmt.Println("healthcheck:", err)
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + net.JoinHostPort(host, port) + "/api/health")
	if err != nil {
		fmt.Println("healthcheck:", err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Println("healthcheck: HTTP", res.StatusCode)
		return 1
	}
	return 0
}
