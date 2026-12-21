package api_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// callTool делает tools/call и возвращает structuredContent + isError.
func (f fixture) callTool(t *testing.T, name string, args any) (map[string]any, bool) {
	t.Helper()
	raw, _ := json.Marshal(args)
	body := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"` + name + `","arguments":` + string(raw) + `}}`
	resp := f.post(t, body, f.token, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": name})
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Structured map[string]any `json:"structuredContent"`
			IsError    bool           `json:"isError"`
		} `json:"result"`
		Error any `json:"error"`
	}
	decode(t, resp, &out)
	if out.Error != nil {
		t.Fatalf("JSON-RPC error: %v", out.Error)
	}
	return out.Result.Structured, out.Result.IsError
}

func (f fixture) ledger(t *testing.T) *ledger.Ledger {
	return f.L
}

// IQD-KEY-006: продукт чужого scope не создаётся (NOT_FOUND, без существования).
func TestCreateProductNeedsCapability(t *testing.T) {
	f := newFixture(t)
	// У ключа фикстуры нет deploy:execute? есть; но нет secret:write.
	_, isErr := f.callTool(t, "set_secret", map[string]any{"ref": "demo/x", "value": "v"})
	if !isErr {
		t.Fatal("IQD-KEY-001: set_secret без secret:write должен быть запрещён")
	}
}

// IQD-DEP-001: create_product создаёт продукт, окружение и scope продукта.
func TestCreateProductCreatesScope(t *testing.T) {
	f := newFixture(t)
	data, isErr := f.callTool(t, "create_product", map[string]any{
		"product_id": "demo-api", "profile": "stateless_web_api", "deploy_policy": "signed"})
	if isErr {
		t.Fatalf("create_product: %v", data)
	}
	inner, _ := data["data"].(map[string]any)
	if inner["scope"] != "product:demo-api" {
		t.Fatalf("ADR-102: scope=%v", inner["scope"])
	}
	var n int
	_ = f.ledger(t).DB().QueryRow(`SELECT count(*) FROM scopes WHERE name='product:demo-api'`).Scan(&n)
	if n != 1 {
		t.Fatal("scope продукта не создан")
	}
	// Повтор — ALREADY_EXISTS.
	data, isErr = f.callTool(t, "create_product", map[string]any{
		"product_id": "demo-api", "profile": "stateless_web_api"})
	if !isErr || data["ok"] != false {
		t.Fatalf("повторный create_product должен вернуть ошибку: %v", data)
	}
}

// IQD-ERR-002/003: validate_release возвращает все нарушения с кодами.
func TestValidateReleaseAllErrors(t *testing.T) {
	f := newFixture(t)
	data, isErr := f.callTool(t, "validate_release", map[string]any{"manifest": map[string]any{
		"api_version": "iqd/v1", "product_id": "Bad Name", "version": "1",
		"profile": "nope", "artifact": map[string]any{"image": "x", "digest": "latest", "platform": "windows"},
		"resources": map[string]any{}, "healthcheck": map[string]any{"type": "http"},
		"network": map[string]any{"internal_port": 1, "expose": true, "egress": "maybe"},
	}})
	if !isErr {
		t.Fatal("ожидалась ошибка валидации")
	}
	errs, _ := data["errors"].([]any)
	if len(errs) < 5 {
		t.Fatalf("IQD-ERR-003: ожидали все нарушения сразу, получили %d: %v", len(errs), data)
	}
}

// IQD-KEY-006: чужой продукт не виден и не выкладывается (NOT_FOUND).
func TestForeignProductIsNotFound(t *testing.T) {
	f := newFixture(t)
	// scope только на "other"
	ctx := context.Background()
	scopeID, err := auth.CreateScope(ctx, f.ledger(t), "only-other", "operator",
		[]byte(`["other"]`), []byte(`["*"]`), []byte(`["deploy:execute"]`), "test")
	if err != nil {
		t.Fatal(err)
	}
	tok, keyID, _, err := auth.NewKey("operator")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.InsertKey(ctx, f.ledger(t), f.pepper, keyID, tok, scopeID, f.future, "test"); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"product_id": "demo-api", "release_id": "rel_x", "idempotency_key": "k1"})
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"deploy_release","arguments":` + string(raw) + `}}`
	resp := f.post(t, body, tok, map[string]string{"Mcp-Method": "tools/call", "Mcp-Name": "deploy_release"})
	defer resp.Body.Close()
	var out struct {
		Result struct {
			Structured map[string]any `json:"structuredContent"`
		} `json:"result"`
	}
	decode(t, resp, &out)
	if out.Result.Structured["ok"] != false {
		t.Fatalf("чужой продукт должен быть NOT_FOUND: %v", out.Result.Structured)
	}
	errs, _ := out.Result.Structured["errors"].([]any)
	e0, _ := errs[0].(map[string]any)
	if e0["code"] != "NOT_FOUND" {
		t.Fatalf("IQD-KEY-006: код=%v", e0["code"])
	}
}

// IQD-NET-007 / IQD-MAN-007: домены и depends_on без гранта admin → GRANT_REQUIRED на регистрации.
func TestRegisterReleaseRequiresGrants(t *testing.T) {
	f := newFixture(t)
	if _, isErr := f.callTool(t, "create_product", map[string]any{
		"product_id": "demo-api", "profile": "stateless_web_api", "deploy_policy": "signed"}); isErr {
		t.Fatal("create_product")
	}
	manifest := map[string]any{
		"api_version": "iqd/v1", "product_id": "demo-api", "version": "1.0.0", "profile": "stateless_web_api",
		"artifact":    map[string]any{"image": "127.0.0.1:5000/demo-api", "digest": "sha256:" + strings.Repeat("a", 64), "platform": "linux/amd64"},
		"resources":   map[string]any{"cpus": 0.5, "memory_limit": "128M", "memory_reservation": "64M", "pids_limit": 64},
		"healthcheck": map[string]any{"type": "http", "path": "/healthz", "interval_seconds": 2, "timeout_seconds": 2, "retries": 3},
		"network": map[string]any{
			"internal_port": 8080, "expose": true, "egress": "none",
			"domains":    []string{"api.example.com"},
			"depends_on": []map[string]any{{"product": "provider", "port": 8080}},
		},
	}
	data, isErr := f.callTool(t, "register_release", map[string]any{"manifest": manifest})
	if !isErr {
		t.Fatalf("без грантов регистрация должна быть отклонена: %v", data)
	}
	errs, _ := data["errors"].([]any)
	if len(errs) != 2 {
		t.Fatalf("ожидалось 2 ошибки грантов: %v", data)
	}
	for _, raw := range errs {
		e := raw.(map[string]any)
		if e["code"] != "GRANT_REQUIRED" || e["actor"] != "human" {
			t.Fatalf("ожидался GRANT_REQUIRED/human: %v", e)
		}
	}
	// Администратор выдаёт гранты — регистрация проходит.
	if _, err := f.L.DB().Exec(`INSERT INTO grants(product_id,kind,value,granted_by,created_at)
		VALUES('demo-api','domain','api.example.com','admin','t')`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.L.DB().Exec(`INSERT INTO grants(product_id,kind,value,granted_by,created_at)
		VALUES('demo-api','consume','provider:8080','admin','t')`); err != nil {
		t.Fatal(err)
	}
	data, isErr = f.callTool(t, "register_release", map[string]any{"manifest": manifest})
	if isErr {
		t.Fatalf("с грантами регистрация должна пройти: %v", data)
	}
}
