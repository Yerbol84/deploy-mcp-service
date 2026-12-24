package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/aqplatform/iqdeploymcp/internal/config"
)

// adminToken: env приоритетнее файла; файл secrets/admin.token (0400) от `iqd install`; пусто → закрыто.
func TestAdminToken(t *testing.T) {
	dir := t.TempDir()
	if got := config.AdminToken(dir); got != "" {
		t.Fatalf("без файла и env: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(dir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "admin.token"), []byte("from-file\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	if got := config.AdminToken(dir); got != "from-file" {
		t.Fatalf("из файла: %q", got)
	}
	t.Setenv("IQD_ADMIN_TOKEN", "from-env")
	if got := config.AdminToken(dir); got != "from-env" {
		t.Fatalf("env должен перекрывать: %q", got)
	}
}
