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
	"deploy":     "# Выкладка\n\nСтратегии swap / expand / guarded. См. canon/05.\n",
	"keys":       "# Ключи\n\nФормат `iqd_mcp_<role>_<prefix>_<secret>`; показ один раз; scope ограничивает продукты и capabilities.\n",
	"migrations": "# Миграции\n\nlifecycle runner|app; guarded требует rollback-файл.\n",
	"edge":       "# Публикация\n\nРежимы disabled | direct | cloudflare | quick-tunnel.\n",
}
