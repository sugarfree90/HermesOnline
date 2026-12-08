// SPDX-License-Identifier: GPL-2.0-or-later

package main

// Built-in HTTPS. Browsers expose the microphone (getUserMedia) only to
// secure origins, and a station reached by its LAN / VPN IP address cannot
// get a public certificate. So, unless TLS_CERT / TLS_KEY name a certificate,
// the server keeps a private CA in DATA_DIR/tls and issues itself a
// certificate for its own addresses. Installing that CA once on the
// operator's PC (GET /hermes-ca.crt) makes the origin trusted: no warnings,
// microphone and PWA install work. Nothing leaves the station.

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	caValidity     = 10 * 365 * 24 * time.Hour
	leafValidity   = 397 * 24 * time.Hour // browsers reject longer server certificates
	leafRenewAhead = 30 * 24 * time.Hour
)

// tlsMaterial is the serving certificate plus the CA certificate (PEM) that
// operators install; caPEM is nil for an operator-supplied certificate.
type tlsMaterial struct {
	cert  tls.Certificate
	caPEM []byte
	hosts []string
}

// loadOrCreateTLS returns the certificate to serve: the operator's
// (certFile / keyFile) or one issued by the station CA for hosts.
func loadOrCreateTLS(dir, certFile, keyFile string, hosts []string, now time.Time) (*tlsMaterial, error) {
	if certFile != "" || keyFile != "" {
		c, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("TLS_CERT / TLS_KEY: %w", err)
		}
		return &tlsMaterial{cert: c}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	caCert, caKey, caPEM, err := loadOrCreateCA(dir, now)
	if err != nil {
		return nil, err
	}
	leafCrt, leafKey := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	if c, err := tls.LoadX509KeyPair(leafCrt, leafKey); err == nil && leafCovers(c, hosts, caCert, now) {
		return &tlsMaterial{cert: c, caPEM: caPEM, hosts: hosts}, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial(),
		Subject:      pkix.Name{CommonName: "HermesOnline", Organization: []string{"HermesOnline station"}},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(leafValidity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	// the chain (leaf + CA) so clients can build the path from the root
	chain := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), caPEM...)
	if err := writeFile(leafCrt, chain, 0o644); err != nil {
		return nil, err
	}
	if err := writeFile(leafKey, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, err
	}
	c, err := tls.LoadX509KeyPair(leafCrt, leafKey)
	if err != nil {
		return nil, err
	}
	return &tlsMaterial{cert: c, caPEM: caPEM, hosts: hosts}, nil
}

func loadOrCreateCA(dir string, now time.Time) (*x509.Certificate, *ecdsa.PrivateKey, []byte, error) {
	crtPath, keyPath := filepath.Join(dir, "ca.crt"), filepath.Join(dir, "ca.key")
	if crtPEM, err := os.ReadFile(crtPath); err == nil {
		keyPEM, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("station CA: %w", err)
		}
		cb, _ := pem.Decode(crtPEM)
		kb, _ := pem.Decode(keyPEM)
		if cb == nil || kb == nil {
			return nil, nil, nil, errors.New("station CA: bad PEM")
		}
		cert, err := x509.ParseCertificate(cb.Bytes)
		if err != nil {
			return nil, nil, nil, err
		}
		key, err := x509.ParseECPrivateKey(kb.Bytes)
		if err != nil {
			return nil, nil, nil, err
		}
		if now.Before(cert.NotAfter.Add(-leafValidity)) {
			return cert, key, crtPEM, nil
		}
		// expiring: issue a new CA (operators re-install it)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber:          serial(),
		Subject:               pkix.Name{CommonName: "HermesOnline station CA (" + host + ")", Organization: []string{"HermesOnline station"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(caValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, nil, err
	}
	cert, _ := x509.ParseCertificate(der)
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, nil, err
	}
	crtPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := writeFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		return nil, nil, nil, err
	}
	if err := writeFile(crtPath, crtPEM, 0o644); err != nil {
		return nil, nil, nil, err
	}
	return cert, key, crtPEM, nil
}

// leafCovers reports whether c was issued by ca, is valid for a while yet and
// names every host.
func leafCovers(c tls.Certificate, hosts []string, ca *x509.Certificate, now time.Time) bool {
	if len(c.Certificate) == 0 {
		return false
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil || leaf.CheckSignatureFrom(ca) != nil || now.After(leaf.NotAfter.Add(-leafRenewAhead)) {
		return false
	}
	for _, h := range hosts {
		if leaf.VerifyHostname(h) != nil {
			return false
		}
	}
	return true
}

// tlsHosts lists the names / addresses the certificate must carry: localhost,
// the host name, the addresses of real interfaces (not Docker / VM bridges)
// and the operator's extra names (TLS_HOSTS, e.g. a VPN address or DNS name).
func tlsHosts(extra string) []string {
	hosts := []string{"localhost", "127.0.0.1", "::1"}
	if h, err := os.Hostname(); err == nil && h != "" {
		hosts = append(hosts, h)
	}
	ifs, _ := net.Interfaces()
	for _, ifc := range ifs {
		n := ifc.Name
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 ||
			n == "docker0" || strings.HasPrefix(n, "br-") || strings.HasPrefix(n, "veth") || strings.HasPrefix(n, "virbr") {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && !ipn.IP.IsLinkLocalUnicast() {
				hosts = append(hosts, ipn.IP.String())
			}
		}
	}
	for _, h := range strings.Split(extra, ",") {
		if h = strings.TrimSpace(h); h != "" {
			hosts = append(hosts, h)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// withCADownload serves the station CA at /hermes-ca.crt (public: it is a
// certificate, not a secret) in front of h.
func withCADownload(h http.Handler, caPEM []byte) http.Handler {
	if caPEM == nil {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/hermes-ca.crt" {
			w.Header().Set("Content-Type", "application/x-x509-ca-cert")
			w.Header().Set("Content-Disposition", `attachment; filename="hermes-online-ca.crt"`)
			_, _ = w.Write(caPEM)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func serial() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	return n
}

func writeFile(path string, b []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// sniffListener passes TLS connections on and answers plain HTTP ones (an
// operator typed http://host:8091 or left the scheme out) with a redirect to
// https:// instead of Go's bare "client sent an HTTP request to an HTTPS
// server". Each new connection is sniffed in its own goroutine, so a client
// that connects and says nothing cannot hold up the others.
type sniffListener struct {
	net.Listener
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
	err   error // why Accept stopped; set before done is closed
}

func newSniffListener(l net.Listener) *sniffListener {
	s := &sniffListener{Listener: l, conns: make(chan net.Conn), done: make(chan struct{})}
	go s.loop()
	return s
}

func (s *sniffListener) loop() {
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			if te, ok := err.(interface{ Temporary() bool }); ok && te.Temporary() {
				time.Sleep(5 * time.Millisecond) // EMFILE and the like, as net/http does
				continue
			}
			s.err = err
			s.once.Do(func() { close(s.done) })
			return
		}
		go s.sniff(c)
	}
}

func (s *sniffListener) sniff(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	br := bufio.NewReader(c)
	b, err := br.Peek(1)
	if err != nil {
		_ = c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if b[0] != 0x16 { // not a TLS handshake record
		redirectToHTTPS(c, br)
		return
	}
	select {
	case s.conns <- &peekedConn{Conn: c, r: br}:
	case <-s.done:
		_ = c.Close()
	}
}

func (s *sniffListener) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.done:
		return nil, s.err
	}
}

// peekedConn replays the bytes the sniffer buffered.
type peekedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func redirectToHTTPS(c net.Conn, br *bufio.Reader) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	req, err := http.ReadRequest(br) // validates Host, so it is safe to echo
	if err != nil {
		return
	}
	host := req.Host
	if host == "" {
		host = c.LocalAddr().String()
	}
	u := "https://" + host + req.URL.RequestURI()
	body := "HermesOnline: use " + u + "\n"
	_, _ = fmt.Fprintf(c, "HTTP/1.1 308 Permanent Redirect\r\nLocation: %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", u, len(body), body)
}
