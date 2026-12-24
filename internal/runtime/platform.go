package runtime

import (
	"fmt"

	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// CodeUnsupportedOnPlatform — машиночитаемый код отказа по платформенным ограничениям (IQD-WIN-011).
const CodeUnsupportedOnPlatform = "UNSUPPORTED_ON_PLATFORM"

// CheckPlatform проверяет платформенные ограничения манифеста для текущей ОС.
// На Windows network.host не поддерживается в 0.3.0 (Docker Desktop host-сеть = WSL2 VM);
// на Linux правило IQD-NET-006 действует без изменений.
func CheckPlatform(m manifest.Manifest) error {
	return checkPlatform(m, platform.SupportsHostNetwork())
}

func checkPlatform(m manifest.Manifest, hostNetworkSupported bool) error {
	if m.Network.Host && !hostNetworkSupported {
		return fmt.Errorf("%s: network.host не поддерживается на платформе %s (IQD-WIN-011)",
			CodeUnsupportedOnPlatform, platform.Name())
	}
	return nil
}
