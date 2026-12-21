package grants

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

func testLedger(t *testing.T) *ledger.Ledger {
	t.Helper()
	l, err := ledger.Open(context.Background(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	for _, p := range []string{"consumer", "provider"} {
		if _, err := l.DB().Exec(`INSERT INTO products(product_id,profile,deploy_policy,created_at)
			VALUES(?,'stateless_web_api','signed','t')`, p); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// IQD-NET-007: разбор network value и грант домена (уникальность на узле).
func TestGrantsAddAndMissing(t *testing.T) {
	ctx := context.Background()
	l := testLedger(t)
	consumer, provider, port, err := ParseNetworkValue("consumer>>provider:8080")
	if err != nil || consumer != "consumer" || provider != "provider" || port != 8080 {
		t.Fatalf("ParseNetworkValue: %s %s %d %v", consumer, provider, port, err)
	}
	m := manifest.Manifest{ProductID: "consumer"}
	m.Network.Domains = []string{"api.example.com"}
	m.Network.DependsOn = []manifest.Dependency{{Product: "provider", Port: 8080}}
	missing, err := Missing(ctx, l, m)
	if err != nil || len(missing) != 2 {
		t.Fatalf("без грантов ожидалось 2 missing: %v %v", missing, err)
	}
	if err := Add(ctx, l, "consumer", "domain", "api.example.com", "admin"); err != nil {
		t.Fatal(err)
	}
	if err := Add(ctx, l, "provider", "domain", "api.example.com", "admin"); err == nil {
		t.Fatal("домен не должен выдаваться второму продукту (unique_public_resource)")
	}
	if err := Add(ctx, l, "consumer", "network", NetworkValue(provider, port), "admin"); err != nil {
		t.Fatal(err)
	}
	missing, err = Missing(ctx, l, m)
	if err != nil || len(missing) != 0 {
		t.Fatalf("гранты должны закрывать требования: %v %v", missing, err)
	}
	list, err := List(ctx, l, "consumer", "network")
	if err != nil || len(list) != 1 || list[0].Kind != KindConsume || list[0].Value != "provider:8080" {
		t.Fatalf("List: %+v %v", list, err)
	}
}
