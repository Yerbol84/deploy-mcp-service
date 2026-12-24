package runtime

import (
	"strings"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// IQD-WIN-011: network.host гейтится на платформах без host-network; на Linux (IQD-NET-006) разрешён.
func TestCheckPlatformHostNetwork(t *testing.T) {
	m := manifest.Manifest{ProductID: "demo", Network: manifest.Network{Host: true, Egress: "internet"}}
	if err := checkPlatform(m, true); err != nil {
		t.Fatalf("host-network должен быть разрешён: %v", err)
	}
	err := checkPlatform(m, false)
	if err == nil {
		t.Fatal("ожидался отказ UNSUPPORTED_ON_PLATFORM")
	}
	if !strings.Contains(err.Error(), CodeUnsupportedOnPlatform) || !strings.Contains(err.Error(), "IQD-WIN-011") {
		t.Fatalf("текст ошибки: %v", err)
	}
	if status, step := classify(err); status != "FAILED_SAFE" || step != "authorize" {
		t.Fatalf("classify=%s/%s", status, step)
	}
	plain := manifest.Manifest{ProductID: "demo", Network: manifest.Network{Egress: "internet"}}
	if err := checkPlatform(plain, false); err != nil {
		t.Fatalf("bridge-манифест не должен гейтиться: %v", err)
	}
	if got := platform.SupportsHostNetwork(); got != (platform.Name() != "windows") {
		t.Fatalf("platform.SupportsHostNetwork=%v на %s", got, platform.Name())
	}
}
