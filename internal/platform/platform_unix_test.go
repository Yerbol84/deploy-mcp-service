//go:build !windows

package platform

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := st.Mode().Perm(); got != want {
		t.Fatalf("%s: mode %o, ждали %o", path, got, want)
	}
}

// IQD-SEC-009 / IQD-WIN-005/010: на Linux права прежние — 0400, 0600, 0700.
func TestUnixSecretPermissions(t *testing.T) {
	dir := t.TempDir()
	sec := filepath.Join(dir, "secrets", "pepper")
	if err := WriteSecretFile(sec, []byte("abc\n")); err != nil {
		t.Fatal(err)
	}
	assertMode(t, sec, 0o400)
	assertMode(t, filepath.Dir(sec), 0o700)
	cfg := filepath.Join(dir, "config.json")
	if err := WritePrivateFile(cfg, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	assertMode(t, cfg, 0o600)
	data := filepath.Join(dir, "data")
	if err := EnsurePrivateDir(data); err != nil {
		t.Fatal(err)
	}
	assertMode(t, data, 0o700)
}

// IQD-ARCH-002 / IQD-WIN-004: unix-socket исполнителя 0600, dial/alive работают.
func TestUnixEndpointRoundTrip(t *testing.T) {
	// Короткий путь: sun_path ограничен ~104 байтами, t.TempDir() на macOS длиннее.
	dataDir, err := os.MkdirTemp("/tmp", "iqd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	ep := ExecutorEndpoint(dataDir)
	if ep != filepath.Join(dataDir, "run", "executor.sock") {
		t.Fatalf("endpoint: %q", ep)
	}
	ln, err := ListenEndpoint(ep)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	assertMode(t, ep, 0o600)
	if !EndpointAlive(ep) {
		t.Fatal("EndpointAlive=false для живого сокета")
	}
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		_, err = c.Write([]byte("ok"))
		_ = c.Close()
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := DialEndpoint(ctx, ep)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(c)
	_ = c.Close()
	if string(b) != "ok" {
		t.Fatalf("прочитано %q", b)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	CleanupEndpoint(ep)
	if EndpointAlive(ep) {
		t.Fatal("EndpointAlive=true после CleanupEndpoint")
	}
}

// IQD-WIN-003/006/010/011: платформенные дефолты Linux не изменились.
func TestUnixPlatformDefaults(t *testing.T) {
	t.Setenv("IQD_DATA_DIR", "")
	t.Setenv("IQD_DOCKER_SOCK", "")
	if got := DefaultDataDir(); got != "./var/lib/iqd" {
		t.Fatalf("DefaultDataDir=%q", got)
	}
	if got := DockerEndpoint(); got != "/var/run/docker.sock" {
		t.Fatalf("DockerEndpoint=%q", got)
	}
	if got := DefaultServeAddr(); got != "127.0.0.1:8080" {
		t.Fatalf("DefaultServeAddr=%q", got)
	}
	if EdgeNetworkDefault() != "host" || EdgeServeAddrDefault() != "http://iqd-serve:8080" {
		t.Fatalf("edge defaults: %q %q", EdgeNetworkDefault(), EdgeServeAddrDefault())
	}
	if !SupportsHostNetwork() || !ContainerIPReachable() {
		t.Fatal("на Linux host-network и IP контейнеров должны быть поддержаны")
	}
	if WaitForDockerOnStart() {
		t.Fatal("на Linux ожидание Docker при старте по умолчанию выключено")
	}
	if got := ExecutorTransport(); got != "unix socket" {
		t.Fatalf("ExecutorTransport=%q", got)
	}
	if SQLiteDSN("/var/lib/iqd/ledger.sqlite") != sqliteDSN("/var/lib/iqd/ledger.sqlite", false) {
		t.Fatal("SQLiteDSN должен использовать unix-форму")
	}
	t.Setenv("IQD_DATA_DIR", "/x/iqd")
	if got := DefaultDataDir(); got != "/x/iqd" {
		t.Fatalf("IQD_DATA_DIR не учтён: %q", got)
	}
	t.Setenv("IQD_DOCKER_SOCK", "/tmp/d.sock")
	if got := DockerEndpoint(); got != "/tmp/d.sock" {
		t.Fatalf("IQD_DOCKER_SOCK не учтён: %q", got)
	}
	// IQD-WIN-016: на Linux/macOS поддержка полная, Windows-build отсутствует.
	if got := HostSupportTier(); got != SupportSupported {
		t.Fatalf("SupportTier=%q", got)
	}
	if got := WindowsBuild(); got != 0 {
		t.Fatalf("WindowsBuild=%d, ждали 0", got)
	}
}

// IQD-RES: DiskUsage читает статистику каталога.
func TestUnixDiskUsage(t *testing.T) {
	pct, free := DiskUsage(t.TempDir())
	if pct < 0 || pct > 100 || free == 0 {
		t.Fatalf("disk usage: pct=%d free=%d", pct, free)
	}
}
