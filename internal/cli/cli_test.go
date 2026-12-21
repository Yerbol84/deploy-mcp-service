package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// Ворк 013: grant-add/grant-list для domain и network (таблица grants).
func TestGrantCLI(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	l, err := ledger.Open(ctx, filepath.Join(dir, "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"consumer", "provider"} {
		if _, err := l.DB().Exec(`INSERT INTO products(product_id,profile,deploy_policy,created_at)
			VALUES(?,'stateless_web_api','signed','t')`, p); err != nil {
			t.Fatal(err)
		}
	}
	l.Close()

	var out bytes.Buffer
	if err := Run(ctx, dir, []string{"grant-add", "--kind", "domain", "--product", "consumer",
		"--value", "api.example.com", "--by", "admin"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(ctx, dir, []string{"grant-add", "--kind", "network",
		"--value", "consumer>>provider:8080", "--by", "admin"}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(ctx, dir, []string{"grant-list"}, &out); err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal(out.Bytes(), &list); err != nil {
		t.Fatalf("grant-list JSON: %v\n%s", err, out.String())
	}
	if len(list) != 2 {
		t.Fatalf("ожидалось 2 гранта: %s", out.String())
	}
	if !strings.Contains(out.String(), "provider:8080") {
		t.Fatalf("нет сетевого гранта: %s", out.String())
	}
	// Домен без --product невозможен (product_id NOT NULL в ledger).
	if err := Run(ctx, dir, []string{"grant-add", "--kind", "domain", "--value", "x.example.com"}, &out); err == nil {
		t.Fatal("domain без --product должен быть ошибкой")
	}
}
