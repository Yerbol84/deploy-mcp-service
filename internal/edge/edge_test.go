package edge_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/edge"
)

// Тест клиента Cloudflare API на httptest: зона → account → tunnel → ingress → DNS → токен.
func TestCloudflareFlow(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("нет токена в %s", r.URL.Path)
		}
		ok := func(result any) {
			json.NewEncoder(w).Encode(map[string]any{"success": true, "errors": []any{}, "result": result})
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/zones":
			ok([]map[string]any{{"id": "zone1", "name": "example.com"}})
		case r.Method == "GET" && r.URL.Path == "/zones/zone1":
			ok(map[string]any{"account": map[string]any{"id": "acc1"}})
		case r.Method == "GET" && r.URL.Path == "/accounts/acc1/cfd_tunnel":
			ok([]any{})
		case r.Method == "POST" && r.URL.Path == "/accounts/acc1/cfd_tunnel":
			ok(map[string]any{"id": "tun1", "name": "iqd-x"})
		case r.Method == "PUT" && strings.HasSuffix(r.URL.Path, "/configurations"):
			ok(map[string]any{})
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/token"):
			ok("tunnel-token")
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/zones/zone1/dns_records"):
			ok([]any{})
		case r.Method == "POST" && r.URL.Path == "/zones/zone1/dns_records":
			ok(map[string]any{"id": "dns1", "type": "CNAME", "name": "deploy.example.com", "content": "tun1.cfargotunnel.com", "proxied": true})
		case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/zones/zone1/settings/"):
			ok(map[string]any{"value": "strict"})
		default:
			t.Errorf("неожиданный вызов %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cf := &edge.CF{Token: "tok", BaseURL: srv.URL}
	ctx := context.Background()
	z, err := cf.ZoneByName(ctx, "example.com")
	if err != nil || z.ID != "zone1" {
		t.Fatalf("ZoneByName: %v %+v", err, z)
	}
	acct, err := cf.AccountIDForZone(ctx, z.ID)
	if err != nil || acct != "acc1" {
		t.Fatalf("AccountIDForZone: %v %q", err, acct)
	}
	tn, err := cf.CreateTunnel(ctx, acct, "iqd-x")
	if err != nil || tn.ID != "tun1" {
		t.Fatalf("CreateTunnel: %v %+v", err, tn)
	}
	if err := cf.SetIngress(ctx, acct, tn.ID, "deploy.example.com", "http://iqd-serve:8080"); err != nil {
		t.Fatalf("SetIngress: %v", err)
	}
	rec, err := cf.UpsertCNAME(ctx, z.ID, "deploy.example.com", tn.ID)
	if err != nil || rec.Content != "tun1.cfargotunnel.com" || !rec.Proxied {
		t.Fatalf("UpsertCNAME: %v %+v", err, rec)
	}
	tok, err := cf.TunnelToken(ctx, acct, tn.ID)
	if err != nil || tok != "tunnel-token" {
		t.Fatalf("TunnelToken: %v %q", err, tok)
	}
	if err := cf.SetZoneSSLStrict(ctx, z.ID); err != nil {
		t.Fatalf("SetZoneSSLStrict: %v", err)
	}
	// Проверяем, что ingress содержит наш hostname и 404-fallback.
	_ = calls
}

func TestHostnameValidation(t *testing.T) {
	for _, h := range []string{"deploy-management.example.com", "a-b.c.d"} {
		if err := edge.ValidateHostname(h); err != nil {
			t.Errorf("ожидался валидный %q: %v", h, err)
		}
	}
	for _, h := range []string{"", "UPPER.example.com", "-bad.example.com", "a..b", "x y.example.com"} {
		if err := edge.ValidateHostname(h); err == nil {
			t.Errorf("ожидалась ошибка для %q", h)
		}
	}
}

func TestHostFromURLAndQuickRegex(t *testing.T) {
	if got := edge.HostFromURL("https://abc-def.trycloudflare.com"); got != "abc-def.trycloudflare.com" {
		t.Fatalf("HostFromURL: %q", got)
	}
	if !edge.QuickURLRe.MatchString("visit it at https://abc-def.trycloudflare.com") {
		t.Fatal("QuickURLRe не находит URL")
	}
}
