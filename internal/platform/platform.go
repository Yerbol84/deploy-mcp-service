// Package platform — единственное место, где IQD знает о различиях ОС (IQD-WIN-010).
// Linux/macOS-реализация (platform_unix.go) сохраняет прежнее поведение;
// Windows-реализация (platform_windows.go) использует named pipes, NTFS DACL и
// нативные пути. Общие чистые функции вынесены сюда и тестируются на всех платформах.
package platform

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Name возвращает имя ОС (GOOS).
func Name() string { return runtime.GOOS }

// IsWindows сообщает, что процесс исполняется на Windows.
func IsWindows() bool { return runtime.GOOS == "windows" }

// executorPipeName — имя named pipe исполнителя, привязанное к каталогу данных
// (разные установки/пользователи не пересекаются). Только для Windows (IQD-WIN-004).
func executorPipeName(dataDir string) string {
	// Приводим разделители к '/' до Clean, чтобы функция была детерминирована
	// и одинакова для путей Windows на любой ОС (тестируется и на Linux/macOS).
	norm := filepath.ToSlash(filepath.Clean(strings.ReplaceAll(dataDir, `\`, "/")))
	sum := sha256.Sum256([]byte(strings.ToLower(norm)))
	return `\\.\pipe\iqd-executor-` + hex.EncodeToString(sum[:])[:12]
}

// sqliteDSN собирает DSN modernc.org/sqlite.
// На Linux строка байт-в-байт прежняя; на Windows путь вида C:\... превращается
// в корректный SQLite URI file:///C:/... (IQD-WIN-006).
func sqliteDSN(path string, windows bool) string {
	const pragmas = "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
	if windows {
		p := strings.TrimPrefix(strings.ReplaceAll(path, `\`, "/"), "/")
		return "file:///" + p + pragmas
	}
	return "file:" + path + pragmas
}

// privateSDDL — SDDL защищённого DACL (D:P — наследование отключено): только текущий
// пользователь, SYSTEM и Администраторы. dir=true добавляет OICI (наследование потомками).
// Эквивалент 0400/0700 для Windows (IQD-WIN-005).
func privateSDDL(userSID string, dir bool) string {
	flags := ""
	if dir {
		flags = "OICI"
	}
	return "D:P(A;" + flags + ";GA;;;" + userSID + ")(A;" + flags + ";GA;;;SY)(A;" + flags + ";GA;;;BA)"
}

// envOr возвращает значение переменной окружения или значение по умолчанию.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
