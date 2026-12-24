//go:build windows

package platform

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// daclSDDL возвращает SDDL DACL файла/каталога/объекта ядра (для проверки ACL в тестах).
func daclSDDL(t *testing.T, handle windows.Handle, objectType windows.SE_OBJECT_TYPE) string {
	t.Helper()
	sd, err := windows.GetSecurityInfo(handle, objectType, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("GetSecurityInfo: %v", err)
	}
	return sd.String()
}

func fileDACL(t *testing.T, path string) string {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.READ_CONTROL,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatalf("CreateFile %s: %v", path, err)
	}
	defer windows.CloseHandle(h)
	return daclSDDL(t, h, windows.SE_FILE_OBJECT)
}

// assertPrivateDACL проверяет: protected DACL (D:P), только user + SYSTEM + Administrators,
// без Everyone/Users/Authenticated Users.
func assertPrivateDACL(t *testing.T, what, sddl, userSID string) {
	t.Helper()
	if !strings.HasPrefix(sddl, "D:P") {
		t.Fatalf("%s: DACL не protected: %s", what, sddl)
	}
	for _, want := range []string{";;;" + userSID + ")", ";;;SY)", ";;;BA)"} {
		if !strings.Contains(sddl, want) {
			t.Fatalf("%s: в DACL нет %q: %s", what, want, sddl)
		}
	}
	for _, bad := range []string{";;;WD)", ";;;BU)", ";;;AU)", ";;;DU)"} {
		if strings.Contains(sddl, bad) {
			t.Fatalf("%s: в DACL лишний субъект %q: %s", what, bad, sddl)
		}
	}
}

// IQD-WIN-005: секреты и приватные каталоги — protected DACL (эквивалент 0400/0700).
func TestWindowsSecretACL(t *testing.T) {
	sid, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sec := filepath.Join(dir, "secrets", "pepper")
	if err := WriteSecretFile(sec, []byte("abc\n")); err != nil {
		t.Fatal(err)
	}
	assertPrivateDACL(t, "secret", fileDACL(t, sec), sid)
	assertPrivateDACL(t, "secrets dir", fileDACL(t, filepath.Dir(sec)), sid)
	cfg := filepath.Join(dir, "config.json")
	if err := WritePrivateFile(cfg, []byte("{}\n")); err != nil {
		t.Fatal(err)
	}
	assertPrivateDACL(t, "config.json", fileDACL(t, cfg), sid)
	data := filepath.Join(dir, "data")
	if err := EnsurePrivateDir(data); err != nil {
		t.Fatal(err)
	}
	assertPrivateDACL(t, "data dir", fileDACL(t, data), sid)
	// Перезапись секрета сохраняет ACL.
	if err := WriteSecretFile(sec, []byte("def\n")); err != nil {
		t.Fatal(err)
	}
	assertPrivateDACL(t, "secret rewrite", fileDACL(t, sec), sid)
	if raw, err := os.ReadFile(sec); err != nil || string(raw) != "def\n" {
		t.Fatalf("перезапись секрета: %q %v", raw, err)
	}
}

// IQD-WIN-004: named pipe исполнителя с protected DACL, dial/alive работают.
func TestWindowsEndpointRoundTrip(t *testing.T) {
	sid, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	ep := ExecutorEndpoint(dataDir)
	if !strings.HasPrefix(ep, `\\.\pipe\iqd-executor-`) {
		t.Fatalf("endpoint: %q", ep)
	}
	ln, err := ListenEndpoint(ep)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// DACL pipe: protected, только пользователь/SYSTEM/Администраторы.
	p, _ := windows.UTF16PtrFromString(ep)
	h, err := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil,
		windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("CreateFile pipe: %v", err)
	}
	assertPrivateDACL(t, "executor pipe", daclSDDL(t, h, windows.SE_KERNEL_OBJECT), sid)
	_ = windows.CloseHandle(h)

	if !EndpointAlive(ep) {
		t.Fatal("EndpointAlive=false для живого pipe")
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
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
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
}

// IQD-WIN-003/006/011/012/013: платформенные дефолты Windows.
func TestWindowsPlatformDefaults(t *testing.T) {
	t.Setenv("IQD_DATA_DIR", "")
	t.Setenv("IQD_DOCKER_SOCK", "")
	if got := DockerEndpoint(); got != `\\.\pipe\docker_engine` {
		t.Fatalf("DockerEndpoint=%q", got)
	}
	if got := DefaultDataDir(); !strings.Contains(got, "IQDeployMCP") {
		t.Fatalf("DefaultDataDir=%q", got)
	}
	if got := DefaultServeAddr(); got != "127.0.0.1:18880" {
		t.Fatalf("DefaultServeAddr=%q", got)
	}
	if EdgeNetworkDefault() != "bridge" || EdgeServeAddrDefault() != "http://host.docker.internal:18880" {
		t.Fatalf("edge defaults: %q %q", EdgeNetworkDefault(), EdgeServeAddrDefault())
	}
	if SupportsHostNetwork() {
		t.Fatal("network.host на Windows должен быть за-gated (IQD-WIN-011)")
	}
	if ContainerIPReachable() {
		t.Fatal("IP контейнеров WSL2 VM не достижим с Windows-хоста (IQD-WIN-013)")
	}
	if !WaitForDockerOnStart() {
		t.Fatal("на Windows executor должен ждать Docker при автозапуске (IQD-WIN-007)")
	}
	if got := ExecutorTransport(); got != "named pipe" {
		t.Fatalf("ExecutorTransport=%q", got)
	}
	dsn := SQLiteDSN(`C:\data\ledger.sqlite`)
	if !strings.HasPrefix(dsn, "file:///C:/data/ledger.sqlite?") {
		t.Fatalf("SQLiteDSN=%q", dsn)
	}
	t.Setenv("IQD_DOCKER_SOCK", `\\.\pipe\custom`)
	if got := DockerEndpoint(); got != `\\.\pipe\custom` {
		t.Fatalf("IQD_DOCKER_SOCK не учтён: %q", got)
	}
}

// IQD-RES: DiskUsage через GetDiskFreeSpaceEx.
func TestWindowsDiskUsage(t *testing.T) {
	pct, free := DiskUsage(t.TempDir())
	if pct < 0 || pct > 100 || free == 0 {
		t.Fatalf("disk usage: pct=%d free=%d", pct, free)
	}
}

// IQD-WIN-016 / ADR-112: реестр читается, tier согласован с build и не rejected на Win10/11.
func TestWindowsSupportInfo(t *testing.T) {
	build := WindowsBuild()
	if build == 0 {
		t.Fatal("WindowsBuild()=0: не прочитан CurrentBuildNumber из реестра")
	}
	tier := HostSupportTier()
	if tier == SupportRejected {
		t.Fatalf("текущий хост (build %d) получил tier=rejected; проверьте WindowsSupportTier", build)
	}
	if build < 19041 && tier != SupportRejected {
		t.Fatalf("build %d < 19041 должен быть rejected, получено %q", build, tier)
	}
}
