// Command iqd — один бинарник, роли serve, executor, cli (IQD-ARCH-001).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/aqplatform/iqdeploymcp/internal/api"
	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/cli"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/edge"
	"github.com/aqplatform/iqdeploymcp/internal/executor"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	role := os.Args[1]
	fs := flag.NewFlagSet(role, flag.ExitOnError)
	dataDir := fs.String("data", envOr("IQD_DATA_DIR", "./var/lib/iqd"), "каталог данных (ledger, конфиг)")
	addr := fs.String("addr", envOr("IQD_ADDR", "127.0.0.1:8080"), "адрес HTTP (по умолчанию loopback: наружу публикует edge)")
	logLevel := fs.String("log-level", envOr("IQD_LOG_LEVEL", "info"), "debug|info|warn|error")
	_ = fs.Parse(os.Args[2:])

	level := slog.LevelInfo
	_ = level.UnmarshalText([]byte(*logLevel))
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch role {
	case "serve":
		if err := serve(ctx, *dataDir, *addr, log); err != nil {
			log.Error("serve", "err", err)
			os.Exit(1)
		}
	case "executor":
		sock := envOr("IQD_DOCKER_SOCK", "/var/run/docker.sock")
		if err := executor.Run(ctx, *dataDir, sock, log); err != nil {
			log.Error("executor", "err", err)
			os.Exit(1)
		}
	case "cli":
		// Для cli берём позиционные аргументы после флагов (флаги разобраны выше).
		if err := cli.Run(ctx, *dataDir, fs.Args(), os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "iqd:", err)
			os.Exit(1)
		}
	case "install":
		if err := install(ctx, *dataDir); err != nil {
			fmt.Fprintln(os.Stderr, "iqd install:", err)
			os.Exit(1)
		}
	case "version":
		fmt.Println(config.DefaultVersion)
	default:
		usage()
		os.Exit(2)
	}
}

func serve(ctx context.Context, dataDir, addr string, log *slog.Logger) error {
	cfg, err := config.Load(dataDir)
	if err != nil {
		return err
	}
	cfg.DataDir = dataDir
	l, err := ledger.Open(ctx, dataDir+"/ledger.sqlite")
	if err != nil {
		return err
	}
	defer l.Close()

	pepper, err := config.ResolvePepper()
	if err != nil {
		// Без pepper ключи не проверяются: /mcp отвечает 401 на всё (fail-closed, IQD-KEY-002).
		log.Warn("pepper не задан: MCP-доступ закрыт, работает только /healthz и карточка", "err", err)
	}
	var sqliteVersion string
	_ = l.DB().QueryRowContext(ctx, "select sqlite_version()").Scan(&sqliteVersion)
	cfg.SQLite = sqliteVersion
	// Edge-драйвер: параметры живут в ledger (edge_state) — serve читает их при старте,
	// чтобы дашборд и healthz показывали актуальный URL (quick-tunnel меняет его).
	if st := edge.LoadStatus(ctx, l); st.Mode != "" {
		cfg.Edge.Mode = st.Mode
		cfg.Edge.Host = st.Host
		cfg.Edge.URL = st.URL
	}

	deps := tools.Deps{
		L:      l,
		Cfg:    cfg,
		Docs:   tools.Docs(),
		ExecOK: func() bool { return socketAlive(executor.SocketPath(dataDir)) },
	}
	srv := &api.Server{
		L:          l,
		Cfg:        cfg,
		Verifier:   &auth.Verifier{L: l, Pepper: pepper},
		MCP:        &mcp.Server{Version: cfg.Version, Tools: tools.Build(deps)},
		ExecOK:     deps.ExecOK,
		Log:        log,
		Upstream:   executor.SocketPath(dataDir),
		Pepper:     pepper,
		AdminToken: adminToken(dataDir),
	}
	log.Info("serve", "addr", addr, "version", cfg.Version, "sqlite", sqliteVersion,
		"edge", cfg.Edge.Mode, "executor", deps.ExecOK())
	return srv.Serve(ctx, addr)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: iqd <serve|executor|cli|install|version> [flags]")
}

// socketAlive — быстрая проверка наличия сокета исполнителя (без запроса).
func socketAlive(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode()&os.ModeSocket != 0
}

// adminToken — вход владельца в дашборд: env IQD_ADMIN_TOKEN, иначе файл secrets/admin.token
// (его создаёт `iqd install`, режим 0400). Пустое значение → дашборд закрыт.
func adminToken(dataDir string) string {
	if v := os.Getenv("IQD_ADMIN_TOKEN"); v != "" {
		return v
	}
	b, err := os.ReadFile(filepath.Join(dataDir, "secrets", "admin.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
