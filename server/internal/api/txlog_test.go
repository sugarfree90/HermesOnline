// SPDX-License-Identifier: GPL-2.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/sugarfree90/HermesOnline/server/internal/station"
)

// Simulator only: no RF. A short TUNE shows up in the TX log list and its
// file is served as JSON Lines; names outside the log are refused.
func TestTxLogEndpoints(t *testing.T) {
	st := station.New(station.Config{Sim: true, InitialHz: 7_150_000, TxLogDir: t.TempDir(), Logf: t.Logf})
	if err := st.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := httptest.NewServer(NewServer(Options{Station: st, Sim: true, Logf: t.Logf}).Handler())
	defer ts.Close()
	c := ts.Client()

	if code, body := do(t, c, "GET", ts.URL+"/api/txlog", ""); code != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty list: %d %s", code, body)
	}
	if err := st.SetPTT("op", true, true); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		time.Sleep(100 * time.Millisecond)
		st.TxHeartbeat("op")
	}
	_ = st.SetPTT("op", false, false)

	var list []station.TxLogHead
	for deadline := time.Now().Add(5 * time.Second); len(list) == 0; {
		if time.Now().After(deadline) {
			t.Fatal("the TX log stays empty")
		}
		time.Sleep(20 * time.Millisecond)
		code, body := do(t, c, "GET", ts.URL+"/api/txlog", "")
		if code != 200 || json.Unmarshal([]byte(body), &list) != nil {
			t.Fatalf("list: %d %s", code, body)
		}
	}
	h := list[0]
	if h.Kind != "TUNE" || h.Owner != "op" || h.Tx != nil || h.Samples == 0 {
		t.Fatalf("entry %+v", h)
	}

	resp, err := c.Get(ts.URL + "/api/txlog/" + h.File)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var head station.TxLogHead
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&head); err != nil || resp.StatusCode != 200 ||
		resp.Header.Get("Content-Type") != "application/x-ndjson" || head.File != h.File || head.Tx == nil {
		t.Fatalf("file: %d %s %v %+v", resp.StatusCode, resp.Header.Get("Content-Type"), err, head)
	}
	n := 0
	for {
		var smp station.TxLogSample
		if dec.Decode(&smp) != nil {
			break
		}
		n++
	}
	if n != head.Samples {
		t.Fatalf("%d samples in the file, head says %d", n, head.Samples)
	}

	for name, want := range map[string]int{
		"..%2Fconfig.json":          http.StatusBadRequest,
		"state.json":                http.StatusBadRequest,
		"20200101-000000-MOX.jsonl": http.StatusNotFound,
	} {
		if code, body := do(t, c, "GET", ts.URL+"/api/txlog/"+name, ""); code != want {
			t.Errorf("%s: %d %s, want %d", name, code, body, want)
		}
	}
}
