package runtime

import (
	"strings"
	"testing"
)

// IQD-WIN-013: команда probe-контейнера для http 200 / не-200 / tcp.
func TestProbeCommand(t *testing.T) {
	ep, cmd := probeCommand("http", "iqd-demo-production-a", 8080, "/healthz", 200)
	if len(ep) != 2 || ep[0] != "sh" || ep[1] != "-c" {
		t.Fatalf("entrypoint=%v", ep)
	}
	if len(cmd) != 3 || cmd[1] != "_" || cmd[2] != "http://iqd-demo-production-a:8080/healthz" {
		t.Fatalf("cmd=%v", cmd)
	}
	if !strings.Contains(cmd[0], "wget -q") {
		t.Fatalf("script=%q", cmd[0])
	}
	_, cmd = probeCommand("http", "svc", 8080, "/ready", 204)
	if !strings.Contains(cmd[0], "HTTP/1") || !strings.Contains(cmd[0], "204") {
		t.Fatalf("script=%q", cmd[0])
	}
	_, cmd = probeCommand("tcp", "svc", 5432, "", 200)
	if !strings.Contains(cmd[0], "nc -z") || !strings.Contains(cmd[0], "svc 5432") {
		t.Fatalf("script=%q", cmd[0])
	}
	if DefaultProbeImage != "caddy:2.8-alpine" {
		t.Fatalf("probe image=%q", DefaultProbeImage)
	}
}
