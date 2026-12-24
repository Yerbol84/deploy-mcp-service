package tools

// Docs — встроенные документы, доступные агенту (AQ-MCP-011). Агент не читает файловую систему.
func Docs() map[string]string {
	return docs
}

var docs = map[string]string{
	"agent-protocol": `# Протокол агента

1. ` + "`get_capabilities`" + ` — что умеет узел и что разрешаешь *ты* (scope ключа).
2. ` + "`get_node_health`" + `, ` + "`integration_check`" + ` — состояние узла.
3. ` + "`get_deploy_checklist`" + ` (ворк 004) — порядок шагов для продукта.
4. ` + "`validate_release`" + ` → ` + "`plan_release`" + ` → ` + "`deploy_release`" + ` → опрос ` + "`get_operation`" + `.
5. На ` + "`APPROVAL_REQUIRED`" + ` или ` + "`NEEDS_HUMAN`" + ` — остановиться и передать человеку ссылку.

Агент никогда не подписывает за человека и не обходит отказы. Ошибки машиночитаемы (code/stage/severity).
`,
	"deploy":     "# Выкладка\n\nПрофили: stateless_web_api, stateless_with_external_db, stateful_with_bundled_db, static_frontend, worker_service.\nБД: bundled PostgreSQL (контейнер iqd-<product>-<env>-db, роли app/migrator, URL в db.url_env) или external PostgreSQL (секрет <product>/db_url).\nДомены и depends_on требуют гранта admin (GRANT_REQUIRED). См. canon/03, 05.\nПлатформы хоста: Linux (compose) и Windows (нативные iqd.exe + Docker Desktop, IQD-WIN); на Windows network.host не поддерживается (UNSUPPORTED_ON_PLATFORM).\n",
	"keys":       "# Ключи\n\nФормат `iqd_mcp_<role>_<prefix>_<secret>`; показ один раз; scope ограничивает продукты и capabilities.\n",
	"migrations": "# Миграции\n\nlifecycle runner|app; stateful_with_bundled_db и external с db.migrate_command. Мигратор получает migrator URL (роль migrator для bundled, секрет db_url для external); без migrate_command миграции пропускаются.\n",
	"edge":       "# Публикация\n\nРежимы disabled | direct | cloudflare | quick-tunnel. Вход продуктов по доменам — Caddy-контейнер iqd-edge на 127.0.0.1:18080 (HTTP; TLS терминирует cloudflared), конфиг генерируется из ledger; заглушка 503 с Retry-After и no-store.\n",
}
