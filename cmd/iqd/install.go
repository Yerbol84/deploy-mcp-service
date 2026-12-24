package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/edge"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// install — мастер установки: «зашёл на сервер, запустил, получил адрес и ключ» (IQD-OPS-001).
// Идемпотентен: повторный запуск не перетирает существующие секреты и ключи.
// Вопросы — только про публикацию (домен/туннель); секреты не печатаются в лог, кроме bootstrap-ключа
// (он показывается ОДИН раз, как того требует IQD-KEY-002).
func install(ctx context.Context, dataDir string) error {
	if err := platform.EnsurePrivateDir(dataDir); err != nil {
		return err
	}
	out := os.Stdout

	// 1. Секреты узла: pepper, master.key, admin token (без значения по умолчанию).
	pepperFile := filepath.Join(dataDir, "secrets", "pepper")
	masterFile := filepath.Join(dataDir, "secrets", "master.key")
	if !exists(pepperFile) {
		if err := config.WriteSecretFile(pepperFile, []byte(config.RandomHex(32)+"\n")); err != nil {
			return err
		}
	}
	if !exists(masterFile) {
		if err := config.WriteSecretFile(masterFile, []byte(config.RandomHex(32)+"\n")); err != nil {
			return err
		}
	}
	adminFile := filepath.Join(dataDir, "secrets", "admin.token")
	if !exists(adminFile) {
		if err := config.WriteSecretFile(adminFile, []byte(config.RandomHex(24)+"\n")); err != nil {
			return err
		}
	}

	l, err := ledger.Open(ctx, filepath.Join(dataDir, "ledger.sqlite"))
	if err != nil {
		return err
	}
	defer l.Close()

	// 2. Базовые scopes: admin (operator, все права) и monitor-all (только чтение).
	allCaps := strings.Join(quoteAll(auth.Capabilities), ",")
	scopes := []struct {
		name, role, products, caps string
	}{
		{"admin", auth.RoleOperator, `["*"]`, "[" + allCaps + "]"},
		{"monitor-all", auth.RoleMonitor, `["*"]`, `["logs:read"]`},
	}
	for _, s := range scopes {
		if _, _, err := auth.ScopeByName(ctx, l, s.name); err == nil {
			continue
		}
		if _, err := auth.CreateScope(ctx, l, s.name, s.role, []byte(s.products), []byte(`["*"]`),
			[]byte(s.caps), "install"); err != nil {
			return err
		}
	}

	// 3. Bootstrap-ключ оператора — показывается один раз (он же путь к MCP «из коробки»).
	pepper, err := config.ResolvePepperFrom(pepperFile)
	if err != nil {
		return err
	}
	var nKeys int
	_ = l.DB().QueryRowContext(ctx, `SELECT count(*) FROM api_keys`).Scan(&nKeys)
	bootstrap := ""
	if nKeys == 0 {
		scopeID, _, err := auth.ScopeByName(ctx, l, "admin")
		if err != nil {
			return err
		}
		token, keyID, _, err := auth.NewKey(auth.RoleOperator)
		if err != nil {
			return err
		}
		if err := auth.InsertKey(ctx, l, pepper, keyID, token, scopeID, timeNowPlusDays(30), "install"); err != nil {
			return err
		}
		bootstrap = token
	}

	// 4. Публикация наружу: вопросы про домен/туннель (ADR-101 §1).
	driver, err := edge.WizardCloudflare(os.Stdin, out)
	if err != nil {
		return err
	}
	mode, host, url := "disabled", "", ""
	switch driver.Mode {
	case "cloudflare":
		dc := dockerClient()
		r := &edge.Runner{D: dc, L: l, DataDir: dataDir,
			ServeAddr: envOr("IQD_SERVE_URL", platform.EdgeServeAddrDefault()),
			Network:   envOr("IQD_EDGE_NETWORK", platform.EdgeNetworkDefault())}
		u, err := edge.SetupCloudflare(ctx, l, r, driver)
		if err != nil {
			return fmt.Errorf("edge cloudflare: %w", err)
		}
		mode, host, url = "cloudflare", driver.Hostname, u
	case "quick-tunnel":
		dc := dockerClient()
		r := &edge.Runner{D: dc, L: l, DataDir: dataDir,
			ServeAddr: envOr("IQD_SERVE_URL", platform.EdgeServeAddrDefault()),
			Network:   envOr("IQD_EDGE_NETWORK", platform.EdgeNetworkDefault())}
		res, err := edge.SetupQuick(ctx, l, r)
		if err != nil {
			return fmt.Errorf("edge quick-tunnel: %w", err)
		}
		if !res.Reachable {
			// ADR-113 / IQD-WIN-018: мастер не падает, но честно предупреждает.
			fmt.Fprintf(out, "ВНИМАНИЕ: адрес %s пока не отвечает снаружи (%s). Проверьте позже: iqd cli edge status; стабильный вариант: iqd cli edge cloudflare.\n", res.URL, res.Reason)
		}
		mode, host, url = "quick-tunnel", edge.HostFromURL(res.URL), res.URL
	}

	// 5. config.json — serve читает edge-параметры при старте.
	cfg, _ := config.Load(dataDir)
	cfg.Edge = config.Edge{Mode: mode, Host: host, URL: url}
	if err := writeConfig(dataDir, cfg); err != nil {
		return err
	}

	fmt.Fprintln(out)
	fmt.Fprintln(out, "—— Готово ——")
	if url != "" {
		fmt.Fprintf(out, "Внешний адрес: %s\n", url)
		fmt.Fprintf(out, "MCP endpoint:  %s/mcp\n", url)
	}
	fmt.Fprintln(out, "Дашборд:       http://"+platform.DefaultServeAddr()+"/ (локально) — вход токеном из secrets/admin.token")
	if bootstrap != "" {
		fmt.Fprintln(out)
		fmt.Fprintln(out, "Bootstrap-ключ (показывается ОДИН раз, сохраните):")
		fmt.Fprintln(out, "  "+bootstrap)
	}
	if platform.IsWindows() {
		fmt.Fprintln(out, `Команда запуска: .\run_local.ps1 up`)
	} else {
		fmt.Fprintln(out, "Команда запуска: docker compose up -d")
	}
	return nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		b, _ := json.Marshal(s)
		out[i] = string(b)
	}
	return out
}

func timeNowPlusDays(d int) time.Time { return time.Now().UTC().AddDate(0, 0, d) }

func dockerClient() *docker.Client {
	return docker.NewEndpoint(platform.DockerEndpoint())
}

func writeConfig(dataDir string, cfg config.Config) error {
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return config.WritePrivateFile(filepath.Join(dataDir, "config.json"), append(raw, '\n'))
}
