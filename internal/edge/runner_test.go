package edge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// IQD-WIN-012: named tunnel на Windows — токен через env TUNNEL_TOKEN, без bind-mount;
// на Linux — bind-mount :ro и --token-file, host-сеть.
func TestNamedTunnelSpec(t *testing.T) {
	dir := t.TempDir()
	tok := filepath.Join(dir, "tunnel-token")
	if err := os.WriteFile(tok, []byte("secret-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	win := &Runner{Network: "bridge"}
	spec, err := win.namedTunnelSpec(tok, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Binds) != 0 {
		t.Fatalf("windows: bind-mount запрещён: %v", spec.Binds)
	}
	if len(spec.Env) != 1 || spec.Env[0] != "TUNNEL_TOKEN=secret-token" {
		t.Fatalf("windows env: %v", spec.Env)
	}
	if strings.Contains(strings.Join(spec.Cmd, " "), "--token-file") {
		t.Fatalf("windows cmd: %v", spec.Cmd)
	}
	if spec.HostNetwork || len(spec.Networks) != 1 || spec.Networks[0] != "bridge" {
		t.Fatalf("windows network: host=%v nets=%v", spec.HostNetwork, spec.Networks)
	}
	lin := &Runner{Network: "host"}
	spec, err = lin.namedTunnelSpec(tok, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.Binds) != 1 || !strings.HasSuffix(spec.Binds[0], ":/run/secrets/tunnel:ro") {
		t.Fatalf("linux binds: %v", spec.Binds)
	}
	if len(spec.Env) != 0 {
		t.Fatalf("linux env: %v", spec.Env)
	}
	if !strings.Contains(strings.Join(spec.Cmd, " "), "--token-file /run/secrets/tunnel") {
		t.Fatalf("linux cmd: %v", spec.Cmd)
	}
	if !spec.HostNetwork {
		t.Fatal("linux: ожидалась host-сеть")
	}
}

// IQD-WIN-010/012: дефолты edge берутся из платформенного слоя.
func TestRunnerDefaults(t *testing.T) {
	r := &Runner{}
	if got := r.network(); got != platform.EdgeNetworkDefault() {
		t.Fatalf("network default=%q, ждали %q", got, platform.EdgeNetworkDefault())
	}
	if got := r.serveAddr(); got != platform.EdgeServeAddrDefault() {
		t.Fatalf("serveAddr default=%q, ждали %q", got, platform.EdgeServeAddrDefault())
	}
}
