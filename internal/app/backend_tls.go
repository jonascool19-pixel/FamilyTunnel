package app

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

var errBackendCertificateChanged = errors.New("Lokales TLS-Zertifikat hat sich geändert; Zertifikat prüfen und ausdrücklich bestätigen")

type backendIdentity struct {
	Backend    string `json:"backend"`
	ServerName string `json:"server_name"`
}

type backendAuthority struct {
	backendIdentity
	RootPEM string `json:"root_pem"`
}

func loadBackendAuthorities(role string, entries []backendAuthority) (map[backendIdentity]*x509.CertPool, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	if role != "client" || len(entries) > 200 {
		return nil, errors.New("Lokale Zertifizierungsstellen nur auf dem Heim-Client konfigurieren (maximal 200)")
	}
	roots := make(map[backendIdentity]*x509.CertPool, len(entries))
	for i, entry := range entries {
		id := entry.backendIdentity
		target := Route{Domain: id.ServerName, Backend: id.Backend, BackendServerName: id.ServerName}
		if id.ServerName == "" || target.validate() != nil || roots[id] != nil {
			return nil, fmt.Errorf("Ungültiges oder doppeltes HTTPS-Ziel für lokale Zertifizierungsstelle %d", i+1)
		}
		rootPEM := strings.TrimSpace(entry.RootPEM)
		block, rest := pem.Decode([]byte(rootPEM))
		if !strings.HasPrefix(rootPEM, "-----BEGIN CERTIFICATE-----") || block == nil || block.Type != "CERTIFICATE" || strings.TrimSpace(string(rest)) != "" {
			return nil, fmt.Errorf("Genau ein öffentliches CA-Stammzertifikat für Eintrag %d erforderlich", i+1)
		}
		root, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !root.IsCA || root.CheckSignatureFrom(root) != nil {
			return nil, fmt.Errorf("Ungültiges CA-Stammzertifikat für Eintrag %d", i+1)
		}
		pool := x509.NewCertPool()
		pool.AddCert(root)
		roots[id] = pool
	}
	return roots, nil
}

func (s *Service) localBackendRoots(route Route) *x509.CertPool {
	return s.cfg.backendRoots[backendIdentity{Backend: route.Backend, ServerName: route.BackendServerName}]
}

func (s *Service) routeBackendTransport(route Route) *http.Transport {
	if roots := s.localBackendRoots(route); roots != nil {
		transport := backendTransport.Clone()
		// Use only the configured root and the saved DNS name. Standard TLS
		// verification checks the chain, hostname, validity and server usage.
		transport.TLSClientConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    roots,
			ServerName: route.BackendServerName,
		}
		return transport
	}
	if route.BackendCertSHA256 != "" || route.BackendServerName != "" {
		return backendNamedTransport(route.BackendCertSHA256, route.BackendServerName)
	}
	return backendTransport
}

// Pins are trusted only after the user selects the discovered LAN service.
// Subsequent connections must present this exact certificate; no automatic repinning.
func pinnedTLS(pin string) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) == 0 {
			return fmt.Errorf("Lokales TLS-Zertifikat fehlt")
		}
		sum := sha256.Sum256(state.PeerCertificates[0].Raw)
		if hex.EncodeToString(sum[:]) != pin {
			return errBackendCertificateChanged
		}
		return nil
	}}
}
func backendHTTPTransport(pin string) *http.Transport {
	transport := backendTransport.Clone()
	if pin != "" {
		transport.TLSClientConfig = pinnedTLS(pin)
	}
	return transport
}
func backendNamedTransport(pin, serverName string) *http.Transport {
	transport := backendHTTPTransport(pin)
	if serverName != "" {
		if transport.TLSClientConfig == nil {
			transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		}
		transport.TLSClientConfig.ServerName = serverName
	}
	return transport
}
