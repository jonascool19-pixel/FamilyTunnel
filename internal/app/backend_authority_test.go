package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalCAAcceptsRenewalAndRejectsUntrustedBackends(t *testing.T) {
	const hostname = "media.example.net"
	now := time.Now()
	makeCert := func(serial int64, name string, expires time.Time, parent *x509.Certificate, signer ed25519.PrivateKey) (*x509.Certificate, ed25519.PrivateKey) {
		t.Helper()
		pub, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		template := &x509.Certificate{
			SerialNumber: big.NewInt(serial), NotBefore: now.Add(-time.Hour), NotAfter: expires,
			BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		}
		if parent == nil {
			template.IsCA = true
			template.KeyUsage |= x509.KeyUsageCertSign
			parent, signer = template, key
		} else {
			template.DNSNames = []string{name}
			template.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, pub, signer)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return cert, key
	}
	root, rootKey := makeCert(1, "", now.Add(24*time.Hour), nil, nil)
	otherRoot, otherKey := makeCert(2, "", now.Add(24*time.Hour), nil, nil)
	pair := func(serial int64, name string, expires time.Time, parent *x509.Certificate, key ed25519.PrivateKey) *tls.Certificate {
		leaf, leafKey := makeCert(serial, name, expires, parent, key)
		return &tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: leafKey}
	}
	first := pair(3, hostname, now.Add(time.Hour), root, rootKey)
	next := pair(4, hostname, now.Add(2*time.Hour), root, rootKey)
	var current atomic.Pointer[tls.Certificate]
	current.Store(first)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	server.TLS = &tls.Config{GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return current.Load(), nil
	}}
	server.StartTLS()
	defer server.Close()
	address := server.Listener.Addr().String()
	testBackendDial(t, &address)

	route := Route{ID: 1, Domain: hostname, Backend: "https://192.168.50.20:8920", Enabled: true, PublicPort: 8920,
		BackendServerName: hostname, BackendCertSHA256: strings.Repeat("a", 64)}
	authority := backendAuthority{
		backendIdentity: backendIdentity{Backend: route.Backend, ServerName: hostname},
		RootPEM:         string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: root.Raw})),
	}
	dir := t.TempDir()
	data, err := json.Marshal(Config{Role: "client", Token: strings.Repeat("x", 32), BackendAuthorities: []backendAuthority{authority}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := maintenanceTestService(t, "client")
	s.cfg = cfg
	s.traffic.data = map[string]counters{}
	if err := replaceRoutes(s.db, []Route{route}); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name string
		cert *tls.Certificate
		want int
	}{
		{"original", first, 204},
		{"renewed using a new key", next, 204},
		{"different CA", pair(5, hostname, now.Add(time.Hour), otherRoot, otherKey), 502},
		{"wrong hostname", pair(6, "other.example.net", now.Add(time.Hour), root, rootKey), 502},
		{"expired", pair(7, hostname, now.Add(-time.Minute), root, rootKey), 502},
		{"recovers with the correct renewal", next, 204},
	} {
		t.Run(step.name, func(t *testing.T) {
			current.Store(step.cert)
			req := httptest.NewRequest(http.MethodGet, "https://media.example.net:8920/", nil)
			req.RemoteAddr = "10.77.0.1:12345"
			out := httptest.NewRecorder()
			s.proxy(out, req)
			if out.Code != step.want {
				t.Fatalf("proxy returned %d, want %d", out.Code, step.want)
			}
			result := s.probeWebBackend(context.Background(), route)
			if result["reachable"] != (step.want == 204) {
				t.Fatal(result)
			}
		})
	}
	other := route
	other.Backend = "https://192.168.50.20:1337"
	if result := s.probeWebBackend(context.Background(), other); result["code"] != "certificate_changed" {
		t.Fatalf("an unconfigured endpoint inherited trust: %v", result)
	}
	if _, err := loadBackendAuthorities("client", []backendAuthority{authority, authority}); err == nil {
		t.Fatal("duplicate trust configuration accepted")
	}
}
