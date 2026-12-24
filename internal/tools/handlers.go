package tools

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"sort"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

func toolCapabilities(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:  "get_capabilities",
		Title: "Возможности узла",
		Description: "Версия IQD, профили, драйверы, лимиты, режим публикации (edge) и стабильность, " +
			"а также права текущего ключа. Вызывайте, если не знаете, что умеет узел.",
		InputSchema: emptyObject,
		Handler: func(ctx context.Context, _ json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			return capabilities(ctx, d), nil
		},
	}
}

func capabilities(ctx context.Context, d Deps) *mcp.ToolResult {
	c := callOf(ctx)
	data := map[string]any{
		"product_version": d.Cfg.Version,
		"mcp": map[string]any{
			"transport":          "streamable_http",
			"stateless":          true,
			"spec_pinned":        d.mcpSpec(),
			"spec_versions":      []string{"2025-11-25", "2026-07-28"},
			"auth_scheme":        "bearer",
			"auth_header":        "Authorization",
			"endpoint":           endpoint(d),
			"key_prefix_mcp":     "iqd_mcp_",
			"key_prefix_runtime": "iqd_sk_",
		},
		"profiles":   []string{"stateless_web_api", "stateless_with_external_db", "stateful_with_bundled_db", "static_frontend", "worker_service"},
		"lifecycles": []string{"runner", "app"},
		"db_modes":   []string{"bundled", "external"},
		"db_engines": []string{"postgres", "sqlite"},
		"database": map[string]any{
			"bundled_postgres": map[string]any{
				"profile": "stateful_with_bundled_db", "db_mode": "bundled", "engine": "postgres",
				"container": "iqd-<product>-<env>-db", "image_default": "postgres:16-alpine",
				"volume":  "iqd_<product>_<env>_db -> /var/lib/postgresql/data",
				"roles":   []string{"app (DML)", "migrator (owner)"},
				"secrets": []string{"<product>/db_app_password", "<product>/db_migrator_password"},
				"env":     map[string]string{"app": "db.url_env", "migrator": "db.migrator_url_env"},
			},
			"external": map[string]any{
				"db_mode": "external", "secret_ref": "<product>/db_url", "env": "db.url_env",
			},
			"migrations": "выполняются при наличии db.migrate_command (bundled stateful и external); lifecycle runner|app",
		},
		"grants": map[string]any{
			"domain":  "network.domains требует гранта domain на продукт",
			"network": "network.depends_on требует гранта network (<consumer>>><provider>:<port>)",
			"cli":     "iqd cli grant-add --kind domain|network --value … ; iqd cli grant-list",
			"error":   "GRANT_REQUIRED (actor=human)",
		},
		"drivers": map[string][]string{
			"data": {"postgres", "sqlite"}, "ingress": {"caddy"}, "runtime": {"docker_compose"},
			"edge": {"disabled", "direct", "cloudflare", "quick-tunnel"},
		},
		"ingress": map[string]any{
			"manager": "caddy", "container": "iqd-edge", "image": "caddy:2.8-alpine",
			"listen": "127.0.0.1:18080", "cli": "iqd cli edge caddy on|off|status",
			"upstream": "iqd-<product>-production-<active_slot>:<internal_port>",
			"tls":      "terminated-by-cloudflare-tunnel", "maintenance": "503 + Retry-After + Cache-Control: no-store",
		},
		"limits": map[string]any{
			"read_logs_max_lines": 500, "max_upload_bytes": int64(4) << 30,
			"plan_ttl_seconds": 900, "observe_seconds": 120,
		},
		"edge": map[string]any{
			"mode": d.Cfg.Edge.Mode, "host": d.Cfg.Edge.Host, "url": d.Cfg.Edge.URL,
			"stability": edgeStability(d.Cfg.Edge.Mode),
		},
		// Платформа хоста: Linux (compose) или Windows (нативные iqd.exe + Docker Desktop,
		// IQD-WIN-001…014). network.host на Windows гейтится (IQD-WIN-011).
		"platform": map[string]any{
			"os":                 runtime.GOOS,
			"arch":               runtime.GOARCH,
			"host_network":       platform.SupportsHostNetwork(),
			"executor_transport": platform.ExecutorTransport(),
			// IQD-WIN-016 / ADR-112: уровень поддержки хоста и build Windows (0 вне Windows).
			"support":       string(platform.HostSupportTier()),
			"windows_build": platform.WindowsBuild(),
		},
		"scope": map[string]any{
			"name": c.Key.Name, "role": c.Key.Role, "products": c.Key.Products,
			"environments": c.Key.Environments, "capabilities": SortedCaps(c.Key.Caps),
			"expires_at": c.Key.ExpiresAt.UTC().Format(time.RFC3339),
		},
		// Work 013: host_network поддержан через network.host=true в операторском
		// манифесте (IQD-NET-006); агентские ключи деплоят только operator-каналом,
		// так что специальных агентских возможностей здесь не появляется.
		"not_supported": []string{"shell", "free_sql", "arbitrary_paths", "privileged_containers"},
		"trace_id":      c.Trace,
	}
	return mcp.OK(c.Trace, data, &mcp.Next{Tool: "get_node_health",
		Args: map[string]any{}, Why: "узнать состояние узла"})
}

func edgeStability(mode string) string {
	switch mode {
	case "direct", "cloudflare":
		return "stable"
	case "quick-tunnel":
		return "best-effort"
	default:
		return "unpublished"
	}
}

func endpoint(d Deps) string {
	if d.Cfg.Edge.URL != "" {
		return d.Cfg.Edge.URL + "/mcp"
	}
	return ""
}

func (d Deps) mcpSpec() string { return "2025-11-25" }

func toolNodeHealth(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "get_node_health",
		Title:       "Состояние узла",
		Description: "Живость IQD, версия, режим edge, дисковое место, число продуктов и активных операций, память процесса.",
		InputSchema: emptyObject,
		Handler: func(ctx context.Context, _ json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			return nodeHealth(ctx, d), nil
		},
	}
}

func diskUsage(path string) (int, uint64) { return platform.DiskUsage(path) }

func nodeHealth(ctx context.Context, d Deps) *mcp.ToolResult {
	c := callOf(ctx)
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var products, open int64
	_ = d.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM products`).Scan(&products)
	_ = d.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM operations WHERE status IN ('QUEUED','RUNNING','NEEDS_HUMAN')`).Scan(&open)
	pct, free := diskUsage(d.Cfg.DataDir)
	ledgerOK := d.L.Ping(ctx) == nil
	status := "ok"
	if !ledgerOK || pct >= 90 {
		status = "degraded"
	}
	data := map[string]any{
		"status":          status,
		"version":         d.Cfg.Version,
		"time":            time.Now().UTC().Format(time.RFC3339),
		"ledger_ok":       ledgerOK,
		"edge":            map[string]any{"mode": d.Cfg.Edge.Mode, "url": d.Cfg.Edge.URL},
		"products":        products,
		"open_operations": open,
		"disk":            map[string]any{"used_percent": pct, "free_bytes": free},
		"process":         map[string]any{"rss_bytes": int64(m.Sys), "goroutines": runtime.NumGoroutine()},
		"trace_id":        c.Trace,
	}
	return mcp.OK(c.Trace, data, &mcp.Next{Tool: "list_docs", Args: map[string]any{}, Why: "что умеет узел"})
}

func toolIntegrationCheck(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:  "integration_check",
		Title: "Проверка связности",
		Description: "Проверяет ledger, каталог данных, исполнитель и режим edge. Не меняет состояние. " +
			"Обязательный инструмент стандарта AQ (AQ-MCP-007).",
		InputSchema: emptyObject,
		Handler: func(ctx context.Context, _ json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			return integrationCheck(ctx, d), nil
		},
	}
}

func integrationCheck(ctx context.Context, d Deps) *mcp.ToolResult {
	c := callOf(ctx)
	checks := []map[string]any{}
	add := func(name string, ok bool, detail string) {
		checks = append(checks, map[string]any{"check": name, "ok": ok, "detail": detail})
	}
	add("ledger", d.L.Ping(ctx) == nil, "SQLite WAL")
	st, err := os.Stat(d.Cfg.DataDir)
	add("data_dir", err == nil && st.IsDir(), d.Cfg.DataDir)
	execOK := d.ExecOK != nil && d.ExecOK()
	add("executor", execOK, platform.ExecutorTransport()+" исполнителя")
	add("edge", d.Cfg.Edge.Mode != "disabled", d.Cfg.Edge.Mode)
	allOK := true
	for _, ch := range checks {
		if !ch["ok"].(bool) {
			allOK = false
		}
	}
	return mcp.OK(c.Trace, map[string]any{"ok": allOK, "checks": checks, "trace_id": c.Trace}, nil)
}

func toolListDocs(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:  "list_docs",
		Title: "Документация",
		Description: "Список встроенных документов IQD (выкладка, ключи, миграции, edge, протокол агента). " +
			"Обязательный инструмент стандарта AQ (AQ-MCP-007).",
		InputSchema: emptyObject,
		Handler: func(ctx context.Context, _ json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			return listDocs(ctx, d), nil
		},
	}
}

func listDocs(ctx context.Context, d Deps) *mcp.ToolResult {
	c := callOf(ctx)
	slugs := make([]string, 0, len(d.Docs))
	for k := range d.Docs {
		slugs = append(slugs, k)
	}
	sort.Strings(slugs)
	docs := make([]map[string]any, 0, len(slugs))
	for _, s := range slugs {
		docs = append(docs, map[string]any{"slug": s, "uri": "iqd://docs/" + s, "bytes": len(d.Docs[s])})
	}
	return mcp.OK(c.Trace, map[string]any{"docs": docs, "trace_id": c.Trace},
		&mcp.Next{Tool: "read_doc", Args: map[string]any{"slug": "agent-protocol"}, Why: "порядок работы агента"})
}

func toolReadDoc(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "read_doc",
		Title:       "Читать документ",
		Description: "Возвращает встроенный документ по slug из list_docs.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"slug":{"type":"string","enum":["quickstart","products","deploy-ui","disable","deploy","migrations","edge","keys","agent-protocol","platforms","upgrade","errors"]}},"required":["slug"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			var in struct {
				Slug string `json:"slug"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректный аргумент slug"}
				}
			}
			text, ok := d.Docs[in.Slug]
			if !ok {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeNotFound, Stage: "read_doc",
					Reason: "нет документа с slug " + in.Slug, RequiredAction: "вызвать list_docs",
					DocRef: "AQ-MCP-011"}), nil
			}
			return mcp.OK(c.Trace, map[string]any{"slug": in.Slug, "uri": "iqd://docs/" + in.Slug,
				"markdown": text, "untrusted": false, "trace_id": c.Trace}, nil), nil
		},
	}
}
