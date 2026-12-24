package runtime

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// DefaultProbeImage — образ разового probe-контейнера (IQD-WIN-013): busybox wget/nc.
const DefaultProbeImage = "caddy:2.8-alpine"

// probeCommand собирает команду разового probe-контейнера: busybox wget/nc (IQD-WIN-013).
func probeCommand(kind, target string, port int, path string, expect int) ([]string, []string) {
	addr := "http://" + net.JoinHostPort(target, fmt.Sprint(port)) + path
	var script string
	switch kind {
	case "tcp":
		script = fmt.Sprintf("nc -z -w 3 %s %d", target, port)
	default:
		if expect == 200 {
			script = `wget -q -T 3 -O /dev/null "$1"`
		} else {
			script = fmt.Sprintf(`wget -S -T 3 -O /dev/null "$1" 2>&1 | grep -q "HTTP/1\.[01] %d"`, expect)
		}
	}
	return []string{"sh", "-c"}, []string{script, "_", addr}
}

// probeViaContainer проверяет здоровье кандидата разовым контейнером в edge-сети продукта.
// Используется на Windows-native executor, когда у продукта нет published-порта
// (IP контейнера из WSL2 VM с Windows-хоста недостижим). Контейнер эфемерный, с метками IQD.
func (e *Engine) probeViaContainer(ctx context.Context, m manifest.Manifest, target string, port int, path string, expect int) error {
	image := envOr("IQD_PROBE_IMAGE", DefaultProbeImage)
	if err := e.ensureImageRef(ctx, image); err != nil {
		return err
	}
	name := "iqd-probe-" + m.ProductID + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	entrypoint, cmd := probeCommand(m.Health.Type, target, port, path, expect)
	spec := docker.ContainerSpec{
		Name:       name,
		Image:      image,
		Entrypoint: entrypoint,
		Cmd:        cmd,
		Networks:   []string{edgeNet(m.ProductID)},
		CPUs:       0.25,
		Memory:     32 << 20,
		PidsLimit:  32,
		ReadOnly:   true,
		OneShot:    true,
		Labels:     map[string]string{"iqd.managed": "true", "iqd.product": m.ProductID, "iqd.role": "probe"},
	}
	e.RemoveContainerSoft(ctx, name)
	if _, err := e.D.CreateContainer(ctx, spec); err != nil {
		return err
	}
	defer e.RemoveContainerSoft(ctx, name)
	if err := e.D.Start(ctx, name); err != nil {
		return err
	}
	deadline := time.Now().Add(8 * time.Second)
	for {
		ct, err := e.D.Inspect(ctx, name)
		if err != nil {
			return err
		}
		if !ct.State.Running {
			if ct.State.ExitCode == 0 {
				return nil
			}
			return fmt.Errorf("probe-контейнер: exit %d", ct.State.ExitCode)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("probe-контейнер: таймаут")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
