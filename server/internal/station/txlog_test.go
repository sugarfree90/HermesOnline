// SPDX-License-Identifier: GPL-2.0-or-later

package station

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// Simulator only: no RF. A TUNE and a MOX with a tone from the
// "microphone" each leave a TX log file whose levels match what went in.
func TestTxLog(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	var lines []string
	logf := func(f string, a ...any) {
		mu.Lock()
		lines = append(lines, fmt.Sprintf(f, a...))
		mu.Unlock()
		t.Logf(f, a...)
	}
	s := New(Config{Sim: true, InitialHz: 7_150_000, TxLogDir: dir, Logf: logf})
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	pa := true
	if err := s.SetDrive(1, &pa); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMode("USB"); err != nil {
		t.Fatal(err)
	}

	// TUNE at the default level (0.5 of full scale) and full drive
	if err := s.SetPTT("op", true, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		time.Sleep(100 * time.Millisecond)
		s.TxHeartbeat("op")
	}
	_ = s.SetPTT("op", false, false)

	// MOX with a 1 kHz tone at -20 dBFS, pushed as the RTC layer does
	if err := s.SetPTT("op", true, false); err != nil {
		t.Fatal(err)
	}
	mic := make([]float32, 960)
	ph := 0.0
	tick := time.NewTicker(20 * time.Millisecond)
	beat := time.Now()
	for end := time.Now().Add(1200 * time.Millisecond); time.Now().Before(end); {
		<-tick.C
		for i := range mic {
			mic[i] = float32(0.1 * math.Sin(ph))
			ph += 2 * math.Pi * 1000 / 48000
		}
		s.Engine().PushMic(mic)
		if time.Since(beat) > 100*time.Millisecond {
			s.TxHeartbeat("op")
			beat = time.Now()
		}
	}
	tick.Stop()
	_ = s.SetPTT("op", false, false)

	var list []TxLogHead
	waitUntil(t, "two TX log files", 5*time.Second, func() bool {
		l, err := s.TxLogs()
		list = l
		return err == nil && len(l) == 2
	})
	mox, tune := list[0], list[1] // newest first
	for _, h := range list {
		t.Logf("%s: %s %.2f s, %d samples, summary %+v", h.File, h.Kind, h.DurationS, h.Samples, h.Summary)
		if h.Tx != nil || h.Type != "tx" || h.Samples < 5 || h.End != "released" || !txLogNameRE.MatchString(h.File) {
			t.Errorf("list entry %+v", h)
		}
	}
	if tune.Kind != "TUNE" || mox.Kind != "MOX" || tune.Drive != 1 || tune.DriveCode != 15 || tune.IQScale != 1 || !tune.PA ||
		tune.Mode != "USB" || tune.TxHz != 7_150_000 {
		t.Fatalf("heads: TUNE %+v / MOX %+v", tune, mox)
	}
	// TUNE: the tone envelope is the tune level, -6 dBFS; the simulator's
	// PA makes 5 W at full scale, so 1.25 W
	// (no microphone: the MIC meter reads silence, nothing left from before)
	if ts := tune.Summary; math.Abs(ts.IQPk+6) > 0.3 || ts.IQRMS > -5.7 || ts.IQRMS < -7 || ts.MicGapPct != 0 ||
		ts.FwdPkW < 1 || ts.FwdPkW > 1.5 || ts.FwdAvgW <= 0 || ts.MicPk != -200 || math.Abs(ts.OutPk+6) > 0.5 {
		t.Errorf("TUNE summary %+v", ts)
	}
	// MOX: the microphone tone as it went in, the leveler adding its 5 dB
	// to a quiet signal, something out to the radio (the MIC meter comes
	// after the phase rotator: a gap in a slow run rings a few dB above)
	ms := mox.Summary
	if math.Abs(ms.MicInPk+20) > 0.5 || math.Abs(ms.MicInRMS-(-20-3.01)) > 0.5 || ms.MicPk < -25 || ms.MicPk > -10 ||
		ms.IQPk < -40 || ms.IQRMS > ms.IQPk || ms.LvlrGainMax == nil || math.Abs(*ms.LvlrGainMax-5) > 0.5 ||
		ms.ALCCompMax == nil || ms.FwdPkW <= 0 {
		t.Errorf("MOX summary %+v", ms)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "TX MOX by \"op\" released after") ||
		!strings.Contains(strings.Join(lines, "\n"), "; log "+mox.File) {
		t.Error("no summary line naming the log file")
	}

	// the file: the head with the settings, then the samples
	f, err := s.OpenTxLog(mox.File)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	var head TxLogHead
	var samples []TxLogSample
	for sc.Scan() {
		if head.Type == "" {
			if err := json.Unmarshal(sc.Bytes(), &head); err != nil {
				t.Fatal(err)
			}
			continue
		}
		var smp TxLogSample
		if err := json.Unmarshal(sc.Bytes(), &smp); err != nil {
			t.Fatalf("sample %d: %v", len(samples), err)
		}
		samples = append(samples, smp)
	}
	if head.Tx == nil || head.Stages == nil || len(samples) != head.Samples {
		t.Fatalf("head %+v with %d samples", head, len(samples))
	}
	var micBlocks int
	for i, smp := range samples {
		if smp.TxLogDSP == nil || (i > 0 && smp.T <= samples[i-1].T) {
			t.Fatalf("sample %d: %+v", i, smp)
		}
		if i < 4 {
			b, _ := json.Marshal(smp)
			t.Logf("MOX sample %d: %s", i, b)
		}
		micBlocks += smp.MicBlocks
	}
	last := samples[len(samples)-1]
	t.Logf("last MOX sample: %+v %+v", last, *last.TxLogDSP)
	if micBlocks == 0 || last.TxLogAmp != nil {
		t.Errorf("%d mic blocks; amplifier %+v", micBlocks, last.TxLogAmp)
	}

	if _, err := s.OpenTxLog("../state.json"); !errors.Is(err, ErrTxLogName) {
		t.Errorf("bad name: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, tune.File)); err != nil {
		t.Error(err)
	}
}

// The newest txLogKeep files stay, and a name left from before a restart
// is never overwritten.
func TestTxLogKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	s := New(Config{Sim: true, TxLogDir: dir, Logf: t.Logf})
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.Local)
	for i := 0; i < txLogKeep+3; i++ {
		h := TxLogHead{Type: "tx", Time: t0.Add(time.Duration(i) * time.Minute), Kind: "MOX"}
		s.mu.Lock()
		h.File = s.txLogNameLocked(h)
		s.mu.Unlock()
		s.writeTxLog(txLogJob{head: h, samples: []TxLogSample{{T: 0.05}}})
	}
	names, err := txLogFiles(dir)
	if err != nil || len(names) != txLogKeep {
		t.Fatalf("%d files (%v)", len(names), err)
	}
	if names[0] != "20261207-100300-MOX.jsonl" {
		t.Fatalf("oldest kept: %s", names[0])
	}
	// the same second again (a restart): saved under the next number
	h := TxLogHead{Type: "tx", Time: t0.Add(time.Duration(txLogKeep+2) * time.Minute), Kind: "MOX"}
	h.File = h.Time.Format(txLogTimeFormat) + "-MOX.jsonl"
	s.writeTxLog(txLogJob{head: h})
	l, err := s.TxLogs()
	if err != nil || len(l) != txLogKeep {
		t.Fatalf("after a name clash: %v, %d files", err, len(l))
	}
	clash := "20261207-105200-MOX-2.jsonl"
	if !l[0].Time.Equal(h.Time) || (l[0].File != clash && l[1].File != clash) {
		t.Fatalf("after a name clash, newest: %s %s / %s %s", l[0].Time, l[0].File, l[1].Time, l[1].File)
	}
	// two transmissions keyed within one second get numbered names
	s.mu.Lock()
	a := s.txLogNameLocked(TxLogHead{Time: t0.Add(time.Hour), Kind: "TUNE"})
	b := s.txLogNameLocked(TxLogHead{Time: t0.Add(time.Hour), Kind: "TUNE"})
	s.mu.Unlock()
	if a != "20261207-110000-TUNE.jsonl" || b != "20261207-110000-TUNE-2.jsonl" {
		t.Fatalf("names %s, %s", a, b)
	}
}
