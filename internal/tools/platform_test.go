package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

func testCallCtx() context.Context {
	return WithCall(context.Background(), Call{Trace: "t1", Via: "mcp", Key: auth.Key{
		KeyID: "k1", Name: "k", Role: "operator", Products: []string{"*"}, Caps: []string{"logs:read"},
		ExpiresAt: time.Now().Add(time.Hour),
	}})
}

// IQD-WIN-011/014: get_capabilities сообщает платформу хоста и гейт host_network.
func TestCapabilitiesPlatform(t *testing.T) {
	d := Deps{Cfg: config.Config{Version: "test", Edge: config.Edge{Mode: "disabled"}}}
	res := capabilities(testCallCtx(), d)
	if res == nil || res.IsError {
		t.Fatalf("capabilities: %+v", res)
	}
	raw, err := json.Marshal(res.Structured)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Data struct {
			Platform map[string]any `json:"platform"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Platform["os"] != runtime.GOOS {
		t.Fatalf("platform.os=%v, ждали %s", out.Data.Platform["os"], runtime.GOOS)
	}
	if out.Data.Platform["host_network"] != platform.SupportsHostNetwork() {
		t.Fatalf("platform.host_network=%v", out.Data.Platform["host_network"])
	}
	if out.Data.Platform["executor_transport"] != platform.ExecutorTransport() {
		t.Fatalf("platform.executor_transport=%v", out.Data.Platform["executor_transport"])
	}
	// IQD-WIN-016 / ADR-112: support и windows_build отражаются в capabilities.
	if out.Data.Platform["support"] != string(platform.HostSupportTier()) {
		t.Fatalf("platform.support=%v, ждали %q", out.Data.Platform["support"], platform.HostSupportTier())
	}
	if wb, ok := out.Data.Platform["windows_build"]; !ok {
		t.Fatal("platform.windows_build отсутствует")
	} else if int(wb.(float64)) != platform.WindowsBuild() {
		t.Fatalf("platform.windows_build=%v, ждали %d", wb, platform.WindowsBuild())
	}
}

// IQD-WIN-010/014: integration_check сообщает транспорт исполнителя текущей платформы.
func TestIntegrationCheckTransport(t *testing.T) {
	l, err := ledger.Open(context.Background(), filepath.Join(t.TempDir(), "ledger.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d := Deps{L: l, Cfg: config.Config{DataDir: t.TempDir(), Edge: config.Edge{Mode: "disabled"}},
		ExecOK: func() bool { return true }}
	res := integrationCheck(testCallCtx(), d)
	if res == nil || res.IsError {
		t.Fatalf("integration_check: %+v", res)
	}
	raw, _ := json.Marshal(res.Structured)
	want := platform.ExecutorTransport() + " исполнителя"
	if !strings.Contains(string(raw), want) {
		t.Fatalf("integration_check без %q: %s", want, raw)
	}
}
