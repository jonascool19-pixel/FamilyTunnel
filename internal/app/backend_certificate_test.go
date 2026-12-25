package app

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testBackendDial(t *testing.T, address *string) {
	t.Helper()
	old := backendTransport
	backendTransport = old.Clone()
	backendTransport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, *address)
	}
	t.Cleanup(func() { backendTransport.CloseIdleConnections(); backendTransport = old })
}

func TestCertificateReviewRequiresExactExplicitConfirmation(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("media")) }))
	defer server.Close()
	address := server.Listener.Addr().String()
	testBackendDial(t, &address)
	s := maintenanceTestService(t, "client")
	s.routeChanges = make(chan struct{}, 1)
	route := Route{ID: 1, Name: "Media", Domain: "media.example.net", Backend: "https://192.168.50.20:8920", PublicPort: 18920, BackendCertSHA256: strings.Repeat("0", 64), BackendServerName: "media.example.net"}
	if err := replaceRoutes(s.db, []Route{route}); err != nil {
		t.Fatal(err)
	}
	server.TLS.GetConfigForClient = func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
		if hello.ServerName != route.BackendServerName {
			t.Error("saved SNI was lost", hello.ServerName)
		}
		return nil, nil
	}
	if result := probeWebBackend(context.Background(), route); result["reachable"] != false || result["code"] != "certificate_changed" {
		t.Fatal(result)
	}
	request := func(input map[string]any) *httptest.ResponseRecorder {
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		out := httptest.NewRecorder()
		s.backendCertificateAPI(out, httptest.NewRequest("POST", "/api/backend-certificate", strings.NewReader(string(body))))
		return out
	}
	preview := request(map[string]any{"id": 1})
	if preview.Code != 200 {
		t.Fatal(preview.Code, preview.Body.String())
	}
	var view struct {
		Certificate backendCertificate `json:"certificate"`
		Changed     bool               `json:"changed"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &view); err != nil || !view.Changed || len(view.Certificate.SHA256) != 64 {
		t.Fatal(err, preview.Body.String())
	}
	saved, _ := routes(s.db)
	if saved[0] != route || len(s.routeChanges) != 0 {
		t.Fatal("inspection changed service or trust")
	}
	input := map[string]any{"id": 1, "sha256": strings.Repeat("a", 64), "previous_sha256": route.BackendCertSHA256, "backend": route.Backend, "server_name": route.BackendServerName}
	if out := request(input); out.Code != 409 {
		t.Fatal("unseen certificate accepted", out.Body.String())
	}
	input["sha256"] = view.Certificate.SHA256
	input["previous_sha256"] = strings.Repeat("b", 64)
	if out := request(input); out.Code != 409 {
		t.Fatal("stale confirmation accepted")
	}
	input["previous_sha256"] = route.BackendCertSHA256
	input["backend"] = "https://192.168.50.21:8920"
	if out := request(input); out.Code != 409 {
		t.Fatal("changed endpoint accepted")
	}
	input["backend"] = route.Backend
	if out := request(input); out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	saved, _ = routes(s.db)
	route.BackendCertSHA256 = view.Certificate.SHA256
	if saved[0] != route || saved[0].Enabled {
		t.Fatal("confirmation changed unrelated settings or enabled paused service", saved)
	}
	if result := probeWebBackend(context.Background(), saved[0]); result["reachable"] != true {
		t.Fatal(result)
	}
	if out := request(input); out.Code != 409 {
		t.Fatal("replayed stale confirmation accepted")
	}
	if out := request(map[string]any{"id": 99}); out.Code != 404 {
		t.Fatal("missing service accepted")
	}
}

func TestBackendRecoversAfterRealListenerRestartWithoutNewSetup(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("media recovered")) })
	server := httptest.NewTLSServer(handler)
	address := server.Listener.Addr().String()
	testBackendDial(t, &address)
	cert, err := inspectBackendCertificate(context.Background(), Route{Backend: server.URL}, "")
	if err != nil {
		t.Fatal(err)
	}
	route := Route{ID: 1, Domain: "media.example.net", Backend: "https://192.168.50.20:8920", PublicPort: 8920, Enabled: true, BackendCertSHA256: cert.SHA256}
	s := maintenanceTestService(t, "client")
	s.traffic.data = map[string]counters{}
	if err := replaceRoutes(s.db, []Route{route}); err != nil {
		t.Fatal(err)
	}
	proxy := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "https://media.example.net:8920/", nil)
		req.RemoteAddr = "10.77.0.1:12345"
		out := httptest.NewRecorder()
		s.proxy(out, req)
		return out
	}
	if out := proxy(); out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	config := server.TLS.Clone()
	server.Close()
	if out := proxy(); out.Code != 502 {
		t.Fatal("outage not detected", out.Code)
	}
	restarted := httptest.NewUnstartedServer(handler)
	restarted.TLS = config
	restarted.StartTLS()
	defer restarted.Close()
	address = restarted.Listener.Addr().String()
	if out := proxy(); out.Code != 200 || out.Body.String() != "media recovered" {
		t.Fatal("did not reconnect", out.Code, out.Body.String())
	}
	saved, _ := routes(s.db)
	if len(saved) != 1 || saved[0] != route {
		t.Fatal("reconnection changed saved service", saved)
	}
}
