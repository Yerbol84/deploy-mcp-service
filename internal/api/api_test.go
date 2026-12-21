package api_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/api"
	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
)

type fixture struct {
	srv    *httptest.Server
	token  string
	L      *ledger.Ledger
	pepper []byte
	future time.Time
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	pepper := []byte("pepper-pepper-pepper-pepper-1234")
	scopeID, err := auth.CreateScope(ctx, l, "op", "operator", []byte(`["*"]`), []byte(`["*"]`),
		[]byte(`["logs:read","deploy:execute","release:register"]`), "test")
	if err != nil {
		t.Fatal(err)
	}
	token, keyID, _, err := auth.NewKey("operator")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.InsertKey(ctx, l, pepper, keyID, token, scopeID, time.Now().Add(time.Hour), "test"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Version: "test", DataDir: dir, Edge: config.Edge{Mode: "disabled"}}
	deps := tools.Deps{L: l, Cfg: cfg, Docs: tools.Docs()}
	s := &api.Server{
		L: l, Cfg: cfg, Verifier: &auth.Verifier{L: l, Pepper: pepper},
		MCP: &mcp.Server{Version: "test", Tools: tools.Build(deps)},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)
	return fixture{srv: ts, token: token, L: l, pepper: pepper, future: time.Now().Add(time.Hour)}
}

func (f fixture) post(t *testing.T, body, key string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.srv.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// IQD-KEY-002 / AQ-MCP-004: без ключа — 401 JSON (не HTML, не redirect), ключ из query не принимается.
func TestNoKey401JSON(t *testing.T) {
	f := newFixture(t)
	for _, u := range []string{"/mcp"} {
		resp, err := http.Get(f.srv.URL + u)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("GET %s: %d", u, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
			t.Fatalf("GET %s: Content-Type=%q — туннель не должен получать HTML", u, ct)
		}
		if loc := resp.Header.Get("Location"); loc != "" {
			t.Fatalf("GET %s: redirect %q", u, loc)
		}
	}
	resp := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("без ключа: %d", resp.StatusCode)
	}
	q, _ := http.Post(f.srv.URL+"/mcp?api_key="+f.token, "application/json", strings.NewReader(`{}`))
	if q.StatusCode != http.StatusUnauthorized {
		t.Fatal("AQ-MCP-004: ключ в query принят")
	}
}

// IQD-MCP-001/004: initialize, tools/list с ttlMs/cacheScope, вызов инструмента.
func TestMCPFlow(t *testing.T) {
	f := newFixture(t)
	resp := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`,
		f.token, map[string]string{"Mcp-Method": "initialize"})
	if resp.StatusCode != 200 {
		t.Fatalf("initialize: %d", resp.StatusCode)
	}
	var init struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			Capabilities    struct {
				Tools any `json:"tools"`
			} `json:"capabilities"`
		} `json:"result"`
	}
	decode(t, resp, &init)
	if init.Result.ProtocolVersion != "2025-11-25" {
		t.Fatalf("IQD-MCP-001: protocolVersion=%q", init.Result.ProtocolVersion)
	}

	resp = f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, f.token,
		map[string]string{"Mcp-Method": "tools/list"})
	var list struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
			TTL   int              `json:"ttlMs"`
			Cache string           `json:"cacheScope"`
		} `json:"result"`
	}
	decode(t, resp, &list)
	if list.Result.TTL <= 0 || list.Result.Cache != "private" {
		t.Fatalf("IQD-MCP-003: ttlMs=%d cacheScope=%q", list.Result.TTL, list.Result.Cache)
	}
	names := map[string]bool{}
	for _, tl := range list.Result.Tools {
		names[tl["name"].(string)] = true
	}
	for _, want := range []string{"get_capabilities", "get_node_health", "list_docs", "read_doc", "integration_check"} {
		if !names[want] {
			t.Fatalf("AQ-MCP-007: нет инструмента %s", want)
		}
	}

	resp = f.post(t, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_capabilities","arguments":{}}}`,
		f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "get_capabilities"})
	var call struct {
		Result struct {
			Structured map[string]any   `json:"structuredContent"`
			Content    []map[string]any `json:"content"`
		} `json:"result"`
		Error any `json:"error"`
	}
	decode(t, resp, &call)
	if call.Error != nil {
		t.Fatalf("get_capabilities error: %v", call.Error)
	}
	if call.Result.Structured["ok"] != true {
		t.Fatal("AQ-MCP-008: нет ok=true в structuredContent")
	}
	if len(call.Result.Content) == 0 {
		t.Fatal("AQ-MCP-008: нет текстового summary")
	}
}

// IQD-MCP-004: несовпадение Mcp-Method/Mcp-Name с телом отклоняется.
func TestHeaderMismatch(t *testing.T) {
	f := newFixture(t)
	resp := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"get_capabilities"}}`,
		f.token, map[string]string{"Mcp-Method": "initialize"})
	var r map[string]any
	decode(t, resp, &r)
	if r["error"] == nil {
		t.Fatal("IQD-MCP-004: несовпадение Mcp-Method не отклонено")
	}
	resp = f.post(t, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_capabilities"}}`,
		f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "deploy_release"})
	decode(t, resp, &r)
	if r["error"] == nil {
		t.Fatal("IQD-MCP-004: несовпадение Mcp-Name не отклонено")
	}
}

// IQD-SEC-005/AQ-DOMAIN-003: чужой Origin на /mcp отклоняется.
func TestForeignOriginRejected(t *testing.T) {
	f := newFixture(t)
	resp := f.post(t, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, f.token,
		map[string]string{"Mcp-Method": "initialize", "Origin": "https://evil.example"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("чужой Origin: %d", resp.StatusCode)
	}
}

// IQD-MCP-005: состояние — только handle, сессий нет; второй запрос без initialize работает.
func TestStatelessSecondRequest(t *testing.T) {
	f := newFixture(t)
	resp := f.post(t, `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"get_node_health","arguments":{}}}`,
		f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "get_node_health"})
	var r map[string]any
	decode(t, resp, &r)
	if r["error"] != nil {
		t.Fatalf("IQD-MCP-005: stateless-вызов без initialize не прошёл: %v", r["error"])
	}
}

// AQ-MCP-011: read_doc отдаёт только встроенные доки, чужой slug — NOT_FOUND.
func TestReadDoc(t *testing.T) {
	f := newFixture(t)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_doc","arguments":{"slug":"agent-protocol"}}}`
	resp := f.post(t, body, f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "read_doc"})
	var r struct {
		Result struct {
			Structured map[string]any `json:"structuredContent"`
			IsError    bool           `json:"isError"`
		} `json:"result"`
	}
	decode(t, resp, &r)
	if r.Result.IsError || r.Result.Structured["markdown"] == "" {
		t.Fatal("read_doc не вернул документ")
	}
	body = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"read_doc","arguments":{"slug":"etc/passwd"}}}`
	resp = f.post(t, body, f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "read_doc"})
	decode(t, resp, &r)
	if !r.Result.IsError {
		t.Fatal("read_doc: чтение вне встроенного набора разрешено")
	}
}

func decode(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("decode: %v", err)
	}
}

// Дашборд: GET / отдаёт HTML-карточку (только точный /), /assets/* — встроенные файлы.
func TestDashboardServed(t *testing.T) {
	f := newFixture(t)
	resp, err := http.Get(f.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET /: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if !strings.Contains(string(body), "<title>IQDeployMCP</title>") {
		t.Fatal("GET /: нет заголовка дашборда")
	}
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatal("нет CSP")
	}
	js, err := http.Get(f.srv.URL + "/assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	js.Body.Close()
	if js.StatusCode != http.StatusOK {
		t.Fatalf("/assets/app.js: %d", js.StatusCode)
	}
	// Вложенный путь не должен отдавать дашборд.
	nf, _ := http.Get(f.srv.URL + "/admin")
	nf.Body.Close()
	if nf.StatusCode != http.StatusNotFound {
		t.Fatalf("/admin: %d", nf.StatusCode)
	}
}
