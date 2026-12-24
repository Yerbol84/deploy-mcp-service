package config

import (
	"os"
	"path/filepath"
	"testing"
)

// IQD-WIN-017: config.Load берёт version/data_dir/socket_dir/address из бинарника и
// аргументов, а из файла — только Edge; устаревший config.json не «замораживает» версию и пути.
func TestLoadIgnoresVersionAndPathsFromFile(t *testing.T) {
	dir := t.TempDir()
	raw := `{"version":"0.1.0","data_dir":"C:\\old","socket_dir":"C:\\old\\run","address":"9.9.9.9:1",` +
		`"edge":{"mode":"cloudflare","host":"deploy.example.com"}}`
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != DefaultVersion {
		t.Fatalf("version=%q, ждали %q (из файла читаться не должна)", c.Version, DefaultVersion)
	}
	if c.DataDir != dir {
		t.Fatalf("data_dir=%q, ждали %q", c.DataDir, dir)
	}
	if c.SocketDir != filepath.Join(dir, "run") {
		t.Fatalf("socket_dir=%q, ждали %q", c.SocketDir, filepath.Join(dir, "run"))
	}
	if c.Address != "0.0.0.0:8080" {
		t.Fatalf("address=%q: из файла читаться не должен", c.Address)
	}
	if c.Edge.Mode != "cloudflare" || c.Edge.Host != "deploy.example.com" || c.Edge.URL != "https://deploy.example.com" {
		t.Fatalf("edge из файла потерян: %+v", c.Edge)
	}
}

// Без файла — значения по умолчанию; битый JSON — ошибка, а не тихий откат.
func TestLoadDefaultsAndBadJSON(t *testing.T) {
	dir := t.TempDir()
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != DefaultVersion || c.Edge.Mode != "disabled" || c.DataDir != dir {
		t.Fatalf("defaults: %+v", c)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil {
		t.Fatal("битый config.json должен возвращать ошибку")
	}
}
