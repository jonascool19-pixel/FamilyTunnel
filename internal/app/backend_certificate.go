package app

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

type backendCertificate struct {
	SHA256    string `json:"sha256"`
	Subject   string `json:"subject"`
	Issuer    string `json:"issuer"`
	NotBefore string `json:"not_before"`
	NotAfter  string `json:"not_after"`
}

// Inspection does not grant trust. Confirmation makes a fresh, pinned TLS
// connection to the exact saved endpoint and SNI name before saving anything.
func inspectBackendCertificate(ctx context.Context, route Route, expected string) (backendCertificate, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	u, err := url.Parse(route.Backend)
	if err != nil || u.Scheme != "https" {
		return backendCertificate{}, fmt.Errorf("Kein HTTPS-Dienst")
	}
	port := u.Port()
	if port == "" {
		port = "443"
	}
	conn, err := backendTransport.DialContext(ctx, "tcp", net.JoinHostPort(u.Hostname(), port))
	if err != nil {
		return backendCertificate{}, err
	}
	defer conn.Close()
	config := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	if expected != "" {
		config = pinnedTLS(expected)
	}
	config.ServerName = route.BackendServerName
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return backendCertificate{}, err
	}
	certs := tlsConn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return backendCertificate{}, fmt.Errorf("Lokales TLS-Zertifikat fehlt")
	}
	cert := certs[0]
	sum := sha256.Sum256(cert.Raw)
	return backendCertificate{SHA256: hex.EncodeToString(sum[:]), Subject: cert.Subject.String(), Issuer: cert.Issuer.String(), NotBefore: cert.NotBefore.UTC().Format(time.RFC3339), NotAfter: cert.NotAfter.UTC().Format(time.RFC3339)}, nil
}

func (s *Service) backendCertificateAPI(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Role != "client" || r.Method != http.MethodPost {
		fail(w, 405, "POST auf dem Heim-CT erforderlich")
		return
	}
	var in struct {
		ID             int64  `json:"id"`
		SHA256         string `json:"sha256"`
		PreviousSHA256 string `json:"previous_sha256"`
		Backend        string `json:"backend"`
		ServerName     string `json:"server_name"`
	}
	if decode(w, r, &in) != nil {
		fail(w, 400, "Ungültige Anfrage")
		return
	}
	web, err := routes(s.db)
	if err != nil {
		fail(w, 500, "Datenbank nicht verfügbar")
		return
	}
	var target *Route
	for i := range web {
		if web[i].ID == in.ID {
			target = &web[i]
			break
		}
	}
	if target == nil {
		fail(w, 404, "Dienst nicht gefunden")
		return
	}
	if s.localBackendRoots(*target) != nil {
		if in.SHA256 != "" {
			fail(w, 409, "Dieser Dienst prüft Zertifikate über seine konfigurierte lokale Zertifizierungsstelle")
			return
		}
		result := s.probeWebBackend(r.Context(), *target)
		if result["reachable"] != true {
			fail(w, 409, result["message"].(string))
			return
		}
		jsonOut(w, 200, map[string]any{
			"managed": true,
			"message": "Zertifikat über die lokale Zertifizierungsstelle verifiziert. Reguläre Erneuerungen benötigen keine Bestätigung.",
		})
		return
	}
	if err := target.validate(); err != nil || target.BackendCertSHA256 == "" {
		fail(w, 409, "Nur gespeicherte HTTPS-Dienste mit Zertifikatbindung können bestätigt werden")
		return
	}
	if in.SHA256 != "" {
		candidate := *target
		candidate.BackendCertSHA256 = in.SHA256
		if candidate.validate() != nil || in.PreviousSHA256 != target.BackendCertSHA256 || in.Backend != target.Backend || in.ServerName != target.BackendServerName {
			fail(w, 409, "Zertifikatbindung wurde geändert. Zertifikat erneut prüfen")
			return
		}
	}
	cert, err := inspectBackendCertificate(r.Context(), *target, in.SHA256)
	if err != nil {
		fail(w, 409, "Zertifikat nicht bestätigt. Bitte erneut prüfen: "+err.Error())
		return
	}
	if in.SHA256 == "" {
		jsonOut(w, 200, map[string]any{"certificate": cert, "previous_sha256": target.BackendCertSHA256, "backend": target.Backend, "server_name": target.BackendServerName, "changed": cert.SHA256 != target.BackendCertSHA256})
		return
	}
	s.routeMu.Lock()
	defer s.routeMu.Unlock()
	// Do not overwrite edits, deletion, or another certificate confirmation
	// that happened while the administrator was reviewing the certificate.
	result, err := s.db.Exec("UPDATE routes SET backend_cert_sha256=? WHERE id=? AND backend=? AND backend_server_name=? AND backend_cert_sha256=?", cert.SHA256, target.ID, target.Backend, target.BackendServerName, in.PreviousSHA256)
	if err != nil {
		fail(w, 500, "Zertifikat konnte nicht gespeichert werden")
		return
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		fail(w, 409, "Dienst wurde zwischenzeitlich geändert. Zertifikat erneut prüfen")
		return
	}
	event(s.db, "backend-certificate", fmt.Sprintf("Zertifikat für Dienst %d ausdrücklich bestätigt: %s → %s", target.ID, in.PreviousSHA256, cert.SHA256))
	s.notifyRoutes()
	web, err = routes(s.db)
	if err != nil {
		fail(w, 500, "Zertifikat gespeichert; Dienstliste bitte neu laden")
		return
	}
	jsonOut(w, 200, map[string]any{"routes": web, "message": "Neues Zertifikat bestätigt. Dienst und Freigabe bleiben erhalten."})
}
