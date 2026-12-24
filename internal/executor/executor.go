// Package executor — привилегированный процесс: docker.sock (или named pipe Docker Desktop
// на Windows), ledger-записи, секреты. Слушает только локальный endpoint внутри каталога
// данных (IQD-ARCH-002, IQD-WIN-004) и ПОВТОРНО проверяет ключ на каждом вызове:
// serve — не доверенная граница, а лишь транспорт (IQD-ARCH-003).
package executor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/api"
	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
	"github.com/aqplatform/iqdeploymcp/internal/runtime"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
)

// Endpoint — локальный endpoint исполнителя (unix-socket на Linux, named pipe на Windows).
func Endpoint(dataDir string) string { return platform.ExecutorEndpoint(dataDir) }

// Run запускает исполнитель до отмены контекста.
func Run(ctx context.Context, dataDir, dockerSock string, log *slog.Logger) error {
	cfg, err := config.Load(dataDir)
	if err != nil {
		return err
	}
	cfg.DataDir = dataDir
	l, err := ledger.Open(ctx, filepath.Join(dataDir, "ledger.sqlite"))
	if err != nil {
		return err
	}
	defer l.Close()

	pepper, err := config.ResolvePepper()
	if err != nil {
		return fmt.Errorf("executor: без pepper нельзя проверять ключи: %w", err)
	}
	store, err := secrets.Open(l, filepath.Join(dataDir, "secrets", "master.key"))
	if err != nil {
		return err
	}
	dc := docker.NewEndpoint(dockerSock)
	if err := waitDocker(ctx, dc, dockerSock); err != nil {
		return err
	}
	eng := runtime.New(dc, l, store, dataDir)

	// Сверка ingress на старте: Caddyfile перегенерируется из ledger (IQD-MNT-001).
	if err := eng.SyncIngress(ctx); err != nil {
		log.Warn("ingress: сверка на старте не удалась", "err", err)
	}

	// Восстановление после падения: незавершённые операции не «додумываются» (IQD-DEP-005).
	if n, err := recoverOperations(ctx, l, log); err != nil {
		return err
	} else if n > 0 {
		log.Warn("незавершённые операции помечены NEEDS_HUMAN", "count", n)
	}

	var sqliteVersion string
	_ = l.DB().QueryRowContext(ctx, "select sqlite_version()").Scan(&sqliteVersion)
	cfg.SQLite = sqliteVersion

	deps := tools.Deps{
		L:      l,
		Cfg:    cfg,
		Docs:   tools.Docs(),
		RT:     eng,
		Sec:    store,
		ExecOK: func() bool { return dc.Ping(context.Background()) == nil },
	}
	srv := &api.Server{
		L: l, Cfg: cfg, Verifier: &auth.Verifier{L: l, Pepper: pepper},
		MCP:    &mcp.Server{Version: cfg.Version, Tools: tools.Build(deps)},
		ExecOK: deps.ExecOK, Log: log,
		Pepper: pepper, AdminToken: config.AdminToken(dataDir),
		RT: eng, Sec: store, Docs: tools.Docs(),
	}
	ln, err := platform.ListenEndpoint(platform.ExecutorEndpoint(dataDir))
	if err != nil {
		return err
	}
	defer platform.CleanupEndpoint(platform.ExecutorEndpoint(dataDir))
	log.Info("executor", "endpoint", platform.ExecutorEndpoint(dataDir), "transport", platform.ExecutorTransport(),
		"version", cfg.Version, "docker", dockerSock)
	return srv.ServeListener(ctx, ln)
}

// waitDocker ждёт готовности Docker при старте (IQD-WIN-007).
// На Linux поведение прежнее — fail-fast после одной проверки; на Windows (автозапуск
// после входа в систему) или при IQD_WAIT_DOCKER=1 — ограниченный retry.
func waitDocker(ctx context.Context, dc *docker.Client, dockerSock string) error {
	err := pingOnce(ctx, dc)
	if err == nil {
		return nil
	}
	if !platform.WaitForDockerOnStart() && os.Getenv("IQD_WAIT_DOCKER") != "1" {
		return fmt.Errorf("executor: docker недоступен (%s): %w", dockerSock, err)
	}
	timeout := 120 * time.Second
	if v, e := strconv.Atoi(envOr("IQD_WAIT_DOCKER_SECONDS", "120")); e == nil && v > 0 {
		timeout = time.Duration(v) * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		if ctx.Err() != nil {
			return fmt.Errorf("executor: docker недоступен (%s): %w", dockerSock, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("executor: docker недоступен за %s (%s): %w", timeout, dockerSock, err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("executor: docker недоступен (%s): %w", dockerSock, err)
		case <-time.After(2 * time.Second):
		}
		if perr := pingOnce(ctx, dc); perr == nil {
			return nil
		} else {
			err = perr
		}
	}
}

func pingOnce(ctx context.Context, dc *docker.Client) error {
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return dc.Ping(pingCtx)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// recoverOperations помечает операции, висевшие в работе на момент остановки.
func recoverOperations(ctx context.Context, l *ledger.Ledger, log *slog.Logger) (int, error) {
	res, err := l.DB().ExecContext(ctx, `UPDATE operations SET status='NEEDS_HUMAN',
		error_json='{"code":"NEEDS_HUMAN","reason":"исполнитель был остановлен во время операции"}',
		updated_at=? WHERE status IN ('QUEUED','RUNNING')`,
		time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		// Таблицы может не быть на самом первом старте — это не фатально.
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, nil
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		log.Warn("операции восстановлены как NEEDS_HUMAN", "count", n)
	}
	return int(n), nil
}
