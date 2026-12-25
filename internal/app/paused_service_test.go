package app

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPausedPortSurvivesScanResetRestartAndReactivation(t *testing.T) {
	for _, reset := range []bool{false, true} {
		t.Run(map[bool]string{false: "rescan", true: "reset"}[reset], func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "state.db")
			db, err := openDB(path)
			if err != nil {
				t.Fatal(err)
			}
			s := &Service{db: db, cfg: Config{Role: "client"}, routeChanges: make(chan struct{}, 1)}
			port := PortForward{ID: 1, Name: "Saved game", Protocol: "tcp", TargetIP: "192.168.50.20", TargetPort: 7777, PublicPort: 17777, Enabled: true}
			if err := replaceAllRoutes(db, nil, []PortForward{port}); err != nil {
				t.Fatal(err)
			}
			update := func(enabled bool) {
				port.Enabled = enabled
				body, err := json.Marshal(port)
				if err != nil {
					t.Fatal(err)
				}
				out := httptest.NewRecorder()
				s.portAPI(out, httptest.NewRequest("PUT", "/api/ports/1", strings.NewReader(string(body))))
				if out.Code != 202 {
					t.Fatal(out.Code, out.Body.String())
				}
			}
			update(false)
			_, err = db.Exec(`INSERT INTO scan_results(target_ip,target_port,protocol,found_at) VALUES('192.168.50.20',7777,'tcp','now'),('192.168.50.20',8888,'tcp','now'); INSERT INTO port_forwards(name,protocol,target_ip,target_port,public_port,enabled,saved) VALUES('suggestion','tcp','192.168.50.20',8888,8888,0,0)`)
			if err != nil {
				t.Fatal(err)
			}
			if reset {
				out := httptest.NewRecorder()
				s.resetScanAPI(out, httptest.NewRequest("POST", "/api/scan/reset", nil))
				if out.Code != 200 {
					t.Fatal(out.Body.String())
				}
			} else if err := s.clearScannedTargets([]string{port.TargetIP}); err != nil {
				t.Fatal(err)
			}
			db.Close()
			db, err = openDB(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			s.db = db
			ports, err := portForwards(db)
			if err != nil || len(ports) != 1 || ports[0].ID != port.ID || ports[0].Enabled || !ports[0].Saved {
				t.Fatal("paused service lost", ports, err)
			}
			update(true)
			ports, err = portForwards(db)
			if err != nil || len(ports) != 1 || !ports[0].Enabled || ports[0].PublicPort != 17777 || ports[0].Name != port.Name {
				t.Fatal("reactivation changed configuration", ports, err)
			}
		})
	}
}

func TestLegacyInactivePortIsPreservedByMigration(t *testing.T) {
	s := maintenanceTestService(t, "client")
	if _, err := s.db.Exec(`ALTER TABLE port_forwards DROP COLUMN saved; INSERT INTO port_forwards(name,protocol,target_ip,target_port,public_port,enabled) VALUES('legacy paused','tcp','192.168.50.20',7777,7777,0)`); err != nil {
		t.Fatal(err)
	}
	var path string
	if err := s.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&path); err != nil {
		t.Fatal(err)
	}
	s.db.Close()
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ports, err := portForwards(db)
	if err != nil || len(ports) != 1 || !ports[0].Saved || ports[0].Enabled {
		t.Fatal("legacy paused entry not retained", ports, err)
	}
}
