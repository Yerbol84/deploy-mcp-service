//go:build windows

package platform

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// defaultDockerPipe — штатный named pipe Docker Desktop (WSL2-бэкенд).
const defaultDockerPipe = `\\.\pipe\docker_engine`

// DefaultDataDir — каталог данных по умолчанию: %LOCALAPPDATA%\IQDeployMCP.
func DefaultDataDir() string {
	if v := os.Getenv("IQD_DATA_DIR"); v != "" {
		return v
	}
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		return filepath.Join(v, "IQDeployMCP")
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, "AppData", "Local", "IQDeployMCP")
	}
	return filepath.Join(".", "var", "iqd")
}

// DockerEndpoint — named pipe Docker Desktop; переопределяется IQD_DOCKER_SOCK (IQD-WIN-003).
func DockerEndpoint() string { return envOr("IQD_DOCKER_SOCK", defaultDockerPipe) }

// ExecutorEndpoint — named pipe исполнителя, привязанный к каталогу данных (IQD-WIN-004).
func ExecutorEndpoint(dataDir string) string { return executorPipeName(dataDir) }

// ListenEndpoint поднимает named pipe с protected DACL: пользователь, SYSTEM, Администраторы.
func ListenEndpoint(endpoint string) (net.Listener, error) {
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(endpoint, &winio.PipeConfig{
		SecurityDescriptor: privateSDDL(sid, false),
		InputBufferSize:    65536,
		OutputBufferSize:   65536,
	})
}

// CleanupEndpoint — named pipe удаляется при закрытии listener; действий не требуется.
func CleanupEndpoint(string) {}

// DialEndpoint подключается к named pipe.
func DialEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, endpoint)
}

// EndpointAlive — пробует подключиться к pipe с коротким таймаутом.
func EndpointAlive(endpoint string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	c, err := winio.DialPipeContext(ctx, endpoint)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// EnsurePrivateDir создаёт каталог и ставит protected DACL (эквивалент 0700).
func EnsurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return applyPrivateDACL(dir, true)
}

// WritePrivateFile пишет файл 0600-эквивалента: protected DACL без read-only атрибута.
func WritePrivateFile(path string, data []byte) error { return writeFileAtomic(path, data, false) }

// WriteSecretFile пишет секрет с protected DACL (эквивалент 0400, IQD-WIN-005).
func WriteSecretFile(path string, data []byte) error { return writeFileAtomic(path, data, true) }

func writeFileAtomic(path string, data []byte, secret bool) error {
	_ = secret // на Windows оба режима защищаются одинаковым protected DACL
	dir := filepath.Dir(path)
	if err := EnsurePrivateDir(dir); err != nil {
		return err
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := applyPrivateDACL(tmp, false); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(path)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// DiskUsage возвращает процент занятого места и свободные байты (GetDiskFreeSpaceEx).
func DiskUsage(path string) (int, uint64) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0
	}
	var freeAvail, total, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(p, &freeAvail, &total, &totalFree); err != nil || total == 0 {
		return 0, 0
	}
	return int((total - freeAvail) * 100 / total), freeAvail
}

// IsContainer — нативные процессы Windows в контейнере не работают.
func IsContainer() bool { return false }

// ContainerIPReachable — IP контейнеров WSL2 VM недостижим с Windows-хоста (IQD-WIN-013).
func ContainerIPReachable() bool { return false }

// SupportsHostNetwork — network.host на Windows гейтится (IQD-WIN-011).
func SupportsHostNetwork() bool { return false }

// DefaultServeAddr — локальный HTTP serve по умолчанию.
func DefaultServeAddr() string { return "127.0.0.1:18880" }

// EdgeNetworkDefault — cloudflared в bridge-сети: host.docker.internal резолвится (IQD-WIN-012).
func EdgeNetworkDefault() string { return "bridge" }

// EdgeServeAddrDefault — serve для cloudflared через хост-шлюз Docker Desktop.
func EdgeServeAddrDefault() string { return "http://host.docker.internal:18880" }

// WaitForDockerOnStart — при автозапуске executor ждёт готовности Docker (IQD-WIN-007).
func WaitForDockerOnStart() bool { return true }

// ExecutorTransport — транспорт serve↔executor.
func ExecutorTransport() string { return "named pipe" }

// SecretProtection — описание защиты секретов.
func SecretProtection() string { return "ACL: owner/SYSTEM/Administrators" }

// SQLiteDSN — DSN ledger с Windows-путём в формате file:///C:/...
func SQLiteDSN(path string) string { return sqliteDSN(path, true) }

// currentUserSID — SID текущего пользователя в строковом виде (S-1-5-...).
func currentUserSID() (string, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return tu.User.Sid.String(), nil
}

// privateACL собирает DACL: текущий пользователь, SYSTEM, Администраторы — Full.
// dir=true включает наследование потомками (OICI).
func privateACL(dir bool) (*windows.ACL, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	systemSID, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return nil, err
	}
	adminsSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return nil, err
	}
	sids := []*windows.SID{tu.User.Sid, systemSID, adminsSID}
	inherit := uint32(windows.NO_INHERITANCE)
	if dir {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	var pinner runtime.Pinner
	defer pinner.Unpin()
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(sids))
	for _, sid := range sids {
		pinner.Pin(sid)
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       inherit,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_USER,
				TrusteeValue: windows.TrusteeValueFromSID(sid),
			},
		})
	}
	return windows.ACLFromEntries(entries, nil)
}

// applyPrivateDACL ставит protected DACL на файл или каталог.
func applyPrivateDACL(path string, dir bool) error {
	dacl, err := privateACL(dir)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil)
}
