// SPDX-License-Identifier: GPL-2.0-or-later

package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStationTLS(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	hosts := []string{"localhost", "127.0.0.1", "192.0.2.10", "radio.example"}
	m, err := loadOrCreateTLS(dir, "", "", hosts, now)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(m.caPEM) {
		t.Fatal("CA PEM")
	}
	leaf, _ := x509.ParseCertificate(m.cert.Certificate[0])
	for _, h := range hosts {
		if _, err := leaf.Verify(x509.VerifyOptions{DNSName: h, Roots: pool}); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	if leaf.NotAfter.Sub(now) > 398*24*time.Hour {
		t.Errorf("leaf valid %v", leaf.NotAfter.Sub(now))
	}
	// restart: same CA and leaf reused
	m2, err := loadOrCreateTLS(dir, "", "", hosts, now.Add(time.Hour))
	if err != nil || string(m2.caPEM) != string(m.caPEM) || string(m2.cert.Certificate[0]) != string(m.cert.Certificate[0]) {
		t.Fatalf("not reused: %v", err)
	}
	// a new address: new leaf from the same CA
	m3, _ := loadOrCreateTLS(dir, "", "", append(hosts, "198.51.100.7"), now.Add(time.Hour))
	if string(m3.caPEM) != string(m.caPEM) || string(m3.cert.Certificate[0]) == string(m.cert.Certificate[0]) {
		t.Fatal("leaf not reissued for a new host")
	}
	// close to expiry: renewed
	m4, _ := loadOrCreateTLS(dir, "", "", hosts, now.Add(380*24*time.Hour))
	if string(m4.cert.Certificate[0]) == string(m3.cert.Certificate[0]) {
		t.Fatal("leaf not renewed")
	}

	// served over TLS, CA downloadable
	srv := httptest.NewUnstartedServer(withCADownload(http.NotFoundHandler(), m.caPEM))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{m.cert}}
	srv.StartTLS()
	defer srv.Close()
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: "localhost"}}}
	resp, err := cl.Get(srv.URL + "/hermes-ca.crt")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != string(m.caPEM) {
		t.Fatal("CA download")
	}
}

func TestTLSHostsSkipsBridges(t *testing.T) {
	h := tlsHosts("vpn.example, 10.8.0.1")
	has := map[string]bool{}
	for _, x := range h {
		has[x] = true
	}
	if !has["localhost"] || !has["vpn.example"] || !has["10.8.0.1"] {
		t.Fatalf("hosts %v", h)
	}
}

func TestHTTPSPortRedirectsPlainHTTP(t *testing.T) {
	m, err := loadOrCreateTLS(t.TempDir(), "", "", []string{"localhost", "127.0.0.1"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{
		Handler:   http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok "+r.URL.Path) }),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{m.cert}},
	}
	served := make(chan error, 1)
	go func() { served <- srv.ServeTLS(newSniffListener(ln), "", "") }()
	addr := ln.Addr().String()

	// a client that connects and says nothing must not block the others
	idle, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer idle.Close()

	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 5 * time.Second}
	resp, err := noFollow.Get("http://" + addr + "/cockpit?x=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusPermanentRedirect || resp.Header.Get("Location") != "https://"+addr+"/cockpit?x=1" {
		t.Fatalf("plain HTTP: %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(m.caPEM)
	cl := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, Timeout: 5 * time.Second}
	resp, err = cl.Get("https://" + addr + "/hello")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok /hello" {
		t.Fatalf("HTTPS: %q", b)
	}

	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		t.Fatalf("serve returned %v", err)
	}
}
