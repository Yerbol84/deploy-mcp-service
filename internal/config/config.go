// Package config — базовая конфигурация процесса serve. Секреты (pepper, мастер-ключ) сюда не входят:
// они читаются из файлов с правами 0400 на Linux и protected DACL на Windows (IQD-SEC-009, IQD-WIN-005).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

const (
	// DefaultVersion — версия протокола/продукта, видна в get_capabilities (AQ-MCP-014).
	DefaultVersion = "0.5.0"
	// MCPSpecPinned — закреплённая ревизия транспортной спецификации MCP (IQD-MCP-001).
	MCPSpecPinned = "2025-11-25"
	// MCPSpecOverview — обзор спецификации (2026-07-28), поддерживается как клиентская ревизия.
	MCPSpecOverview = "2026-07-28"
)

// Edge — как IQD опубликован наружу (ADR-100).
type Edge struct {
	Mode string `json:"mode"` // direct | cloudflare | quick-tunnel | disabled
	Host string `json:"host"` // внешний hostname (без схемы)
	URL  string `json:"url,omitempty"`
}

// Config — то, что serve знает о себе и узле.
type Config struct {
	Version   string `json:"version"`
	DataDir   string `json:"data_dir"`
	SocketDir string `json:"socket_dir"`
	Address   string `json:"address"`
	SQLite    string `json:"sqlite_version"`
	Edge      Edge   `json:"edge"`
}

// Load читает `config.json` из dataDir и дополняет значения по умолчанию.
func Load(dataDir string) (Config, error) {
	c := Config{
		Version:   DefaultVersion,
		DataDir:   dataDir,
		SocketDir: filepath.Join(dataDir, "run"),
		Address:   "0.0.0.0:8080",
		Edge:      Edge{Mode: "disabled"},
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err == nil {
		// Из файла читается только Edge (IQD-WIN-017): version/data_dir/socket_dir/address
		// всегда берутся из бинарника и аргументов запуска, иначе config.json, записанный
		// прошлой версией, «замораживает» версию продукта и пути.
		var file struct {
			Edge Edge `json:"edge"`
		}
		if err := json.Unmarshal(raw, &file); err != nil {
			return c, fmt.Errorf("config: %w", err)
		}
		c.Edge = file.Edge
	} else if !os.IsNotExist(err) {
		return c, err
	}
	if c.Edge.URL == "" && c.Edge.Host != "" {
		c.Edge.URL = "https://" + strings.TrimSpace(c.Edge.Host)
	}
	return c, nil
}

// AdminToken — токен входа владельца в дашборд: env IQD_ADMIN_TOKEN, иначе файл
// <dataDir>/secrets/admin.token (его создаёт `iqd install`: 0400 на Linux, protected DACL
// на Windows). Пустое значение → вход в дашборд закрыт (ADR-114).
func AdminToken(dataDir string) string {
	if v := os.Getenv("IQD_ADMIN_TOKEN"); v != "" {
		return v
	}
	b, err := os.ReadFile(filepath.Join(dataDir, "secrets", "admin.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ResolvePepper читает pepper из переменной IQD_PEPPER_FILE (путь) или IQD_PEPPER (hex).
// Без pepper ключи агентов не проверяются: serve не запускает MCP (fail-closed, IQD-KEY-002).
func ResolvePepper() ([]byte, error) {
	if p := os.Getenv("IQD_PEPPER"); p != "" {
		return hex.DecodeString(strings.TrimSpace(p))
	}
	if p := os.Getenv("IQD_PEPPER_FILE"); p != "" {
		return ResolvePepperFrom(p)
	}
	return nil, fmt.Errorf("pepper не задан (IQD_PEPPER_FILE)")
}

// ResolvePepperFrom читает pepper из файла (hex, 0400).
func ResolvePepperFrom(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("pepper: %w", err)
	}
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil {
		return nil, fmt.Errorf("pepper %s: %w", path, err)
	}
	return b, nil
}

// WriteSecretFile пишет секрет атомарно: 0400 на Linux, protected DACL на Windows (IQD-WIN-005).
func WriteSecretFile(path string, data []byte) error {
	return platform.WriteSecretFile(path, data)
}

// WritePrivateFile пишет приватный файл (config.json): 0600 на Linux, protected DACL на Windows.
func WritePrivateFile(path string, data []byte) error {
	return platform.WritePrivateFile(path, data)
}

// RandomHex — n байт в hex, для генерации pepper/мастер-ключа.
func RandomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}
