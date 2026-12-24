//go:build !windows

package platform

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// DefaultDataDir — каталог данных по умолчанию (Linux/macOS): прежний ./var/lib/iqd.
func DefaultDataDir() string { return envOr("IQD_DATA_DIR", "./var/lib/iqd") }

// DockerEndpoint — unix-socket Docker Engine API.
func DockerEndpoint() string { return envOr("IQD_DOCKER_SOCK", "/var/run/docker.sock") }

// ExecutorEndpoint — unix-socket исполнителя внутри каталога данных.
func ExecutorEndpoint(dataDir string) string { return filepath.Join(dataDir, "run", "executor.sock") }

// ListenEndpoint поднимает unix-socket с правами 0600 (IQD-ARCH-002).
func ListenEndpoint(endpoint string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(endpoint), 0o750); err != nil {
		return nil, err
	}
	_ = os.Remove(endpoint) // осиротевший сокет от прошлого запуска
	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(endpoint, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// CleanupEndpoint удаляет файл сокета при выходе.
func CleanupEndpoint(endpoint string) { _ = os.Remove(endpoint) }

// DialEndpoint подключается к unix-socket.
func DialEndpoint(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", endpoint)
}

// EndpointAlive — быстрая проверка наличия сокета (без запроса).
func EndpointAlive(endpoint string) bool {
	st, err := os.Stat(endpoint)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

// EnsurePrivateDir создаёт каталог с правами 0700.
func EnsurePrivateDir(dir string) error { return os.MkdirAll(dir, 0o700) }

// WritePrivateFile пишет файл 0600 атомарно (config.json).
func WritePrivateFile(path string, data []byte) error { return writeFileAtomic(path, data, 0o600) }

// WriteSecretFile пишет секрет в файл 0400 атомарно (IQD-SEC-009).
func WriteSecretFile(path string, data []byte) error { return writeFileAtomic(path, data, 0o400) }

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// DiskUsage возвращает процент занятого места и свободные байты.
func DiskUsage(path string) (int, uint64) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0
	}
	used := st.Blocks - st.Bavail
	if st.Blocks == 0 {
		return 0, 0
	}
	return int(used * 100 / st.Blocks), st.Bavail * uint64(st.Bsize)
}

// IsContainer — процесс исполняется внутри контейнера (/.dockerenv).
func IsContainer() bool { _, err := os.Stat("/.dockerenv"); return err == nil }

// ContainerIPReachable — IP контейнеров из bridge-сетей достижим исполнителем.
func ContainerIPReachable() bool { return true }

// SupportsHostNetwork — network.host поддержан (IQD-NET-006).
func SupportsHostNetwork() bool { return true }

// DefaultServeAddr — адрес HTTP serve по умолчанию.
func DefaultServeAddr() string { return "127.0.0.1:8080" }

// EdgeNetworkDefault — сеть контейнера cloudflared по умолчанию.
func EdgeNetworkDefault() string { return "host" }

// EdgeServeAddrDefault — адрес serve, по которому ходит cloudflared.
func EdgeServeAddrDefault() string { return "http://iqd-serve:8080" }

// WaitForDockerOnStart — ждать ли готовности Docker при старте исполнителя.
func WaitForDockerOnStart() bool { return false }

// ExecutorTransport — транспорт serve↔executor (для документации/диагностики).
func ExecutorTransport() string { return "unix socket" }

// SecretProtection — как защищены файлы секретов (для сообщений CLI).
func SecretProtection() string { return "0400" }

// SQLiteDSN — DSN ledger для текущей платформы (на Linux — прежняя строка).
func SQLiteDSN(path string) string { return sqliteDSN(path, false) }

// HostSupportTier — Linux/macOS-хост полностью поддержан (IQD-WIN-016).
func HostSupportTier() SupportTier { return SupportSupported }

// WindowsBuild — номер сборки Windows-хоста; вне Windows — 0.
func WindowsBuild() int { return 0 }
