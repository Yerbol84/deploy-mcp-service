package docker

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Ворк 013/014: CreateContainer передаёт Aliases в EndpointsConfig edge-сети и MemoryReservation.
func TestCreateContainerAliasesAndReservation(t *testing.T) {
	var createBody map[string]any
	var connected []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/containers/create":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &createBody)
			w.Write([]byte(`{"Id":"cid1"}`))
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/connect"):
			connected = append(connected, r.URL.Path)
			w.Write([]byte(`{}`))
		default:
			t.Errorf("неожиданный вызов %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL)
	_, err := c.CreateContainer(context.Background(), ContainerSpec{
		Name: "iqd-app-production-a", Image: "img@sha256:x",
		Networks: []string{"iqd_app_edge", "iqd_app_int"},
		Aliases:  map[string][]string{"iqd_app_edge": {"app"}},
		CPUs:     1, Memory: 512 << 20, MemoryReservation: 256 << 20, PidsLimit: 128,
	})
	if err != nil {
		t.Fatal(err)
	}
	netCfg := createBody["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)
	ep := netCfg["iqd_app_edge"].(map[string]any)
	al, _ := ep["Aliases"].([]any)
	if len(al) != 1 || al[0] != "app" {
		t.Fatalf("Aliases edge-сети: %v", ep)
	}
	hc := createBody["HostConfig"].(map[string]any)
	if got := int64(hc["MemoryReservation"].(float64)); got != 256<<20 {
		t.Fatalf("MemoryReservation=%d", got)
	}
	if len(connected) != 1 || !strings.Contains(connected[0], "iqd_app_int") {
		t.Fatalf("вторая сеть не подключена: %v", connected)
	}
}

// Ворк 014: Exec передаёт команду/env и возвращает stdout/код выхода.
func TestExec(t *testing.T) {
	var gotCmd []string
	var gotEnv []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/exec"):
			var body struct {
				Cmd []string
				Env []string
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotCmd, gotEnv = body.Cmd, body.Env
			w.Write([]byte(`{"Id":"e1"}`))
		case r.Method == "POST" && r.URL.Path == "/exec/e1/start":
			w.Write([]byte("ready\n"))
		case r.Method == "GET" && r.URL.Path == "/exec/e1/json":
			w.Write([]byte(`{"ExitCode":0,"Running":false}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL)
	out, code, err := c.Exec(context.Background(), "db", []string{"pg_isready", "-U", "u"}, []string{"PGPASSWORD=secret"})
	if err != nil || code != 0 || strings.TrimSpace(out) != "ready" {
		t.Fatalf("Exec: out=%q code=%d err=%v", out, code, err)
	}
	if len(gotCmd) == 0 || gotCmd[0] != "pg_isready" || len(gotEnv) != 1 || gotEnv[0] != "PGPASSWORD=secret" {
		t.Fatalf("cmd=%v env=%v", gotCmd, gotEnv)
	}
}

// Ворк 012: CopyToContainer отправляет tar через PUT /containers/{id}/archive (без путей хоста).
func TestCopyToContainer(t *testing.T) {
	var gotPath, gotCT string
	var entries map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/containers/cid/archive" {
			t.Errorf("неожиданный вызов %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		gotPath = r.URL.Query().Get("path")
		gotCT = r.Header.Get("Content-Type")
		entries = map[string]string{}
		tr := tar.NewReader(r.Body)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("tar: %v", err)
			}
			b, _ := io.ReadAll(tr)
			entries[h.Name] = string(b)
			if h.Typeflag == tar.TypeDir {
				entries[h.Name] = "<dir>"
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := NewHTTP(srv.URL)
	err := c.CopyToContainer(context.Background(), "cid", "/", map[string][]byte{
		"etc/caddy/Caddyfile":                 []byte("site"),
		"srv/iqd/pages/demo/maintenance.html": []byte("page"),
		"run/caddy/":                          nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/" || gotCT != "application/x-tar" {
		t.Fatalf("path=%q content-type=%q", gotPath, gotCT)
	}
	if entries["etc/caddy/Caddyfile"] != "site" || entries["srv/iqd/pages/demo/maintenance.html"] != "page" {
		t.Fatalf("файлы: %v", entries)
	}
	if entries["run/caddy/"] != "<dir>" {
		t.Fatalf("каталог run/caddy не создан: %v", entries)
	}
}
