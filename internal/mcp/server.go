package mcp

import (
	"context"
	"encoding/json"
	"fmt"
)

// Tool — типизированный инструмент. Ни один инструмент не принимает путей, shell или SQL (IQD-SCOPE-004).
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema json.RawMessage
	// Cap — capability scope, требующаяся для вызова ("" — без ограничения).
	Cap string
	// Handler выполняется только ПОСЛЕ проверки ключа и scope.
	Handler func(ctx context.Context, in json.RawMessage) (*ToolResult, *Error)
}

// ToolResult — ответ инструмента: structuredContent + текстовый summary (AQ-MCP-008).
type ToolResult struct {
	Structured any    `json:"structuredContent"`
	Text       string `json:"-"`
	IsError    bool   `json:"isError,omitempty"`
}

// Server держит каталог инструментов и сервисы, которым они делегируют.
type Server struct {
	Version string
	Tools   []Tool
	Docs    map[string]string // slug -> markdown (встроенные документы, AQ-MCP-011)
}

// Find — поиск инструмента по имени. Результат детерминирован.
func (s *Server) Find(name string) (Tool, bool) {
	for i := range s.Tools {
		if s.Tools[i].Name == name {
			return s.Tools[i], true
		}
	}
	return Tool{}, false
}

// Initialize — ответ на initialize. Транспорт stateless: capabilities объявляет tools и resources.
func (s *Server) Initialize(params json.RawMessage) any {
	return map[string]any{
		"protocolVersion": ResolveVersion(params),
		"capabilities": map[string]any{
			"tools":     map[string]any{"listChanged": false},
			"resources": map[string]any{"subscribe": false, "listChanged": false},
			"logging":   map[string]any{}, // protocol logging: только как optional, данные — в инструментах
		},
		"serverInfo": map[string]any{"name": "iqdeploymcp", "title": "IQDeployMCP", "version": s.Version},
		"instructions": "IQDeployMCP — безопасная выкладка. Начните с get_deploy_checklist → get_node_health → " +
			"get_stack_status → validate_release → plan_release → deploy_release. При APPROVAL_REQUIRED или " +
			"NEEDS_HUMAN остановитесь и передайте человеку ссылку из ответа.",
	}
}

// ResolveVersion выбирает ревизию: клиентскую, если поддерживаем; иначе закреплённую.
func ResolveVersion(params json.RawMessage) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	switch p.ProtocolVersion {
	case "2025-11-25", "2026-07-28":
		return p.ProtocolVersion
	default:
		return "2025-11-25"
	}
}

// ToolsList — детерминированный список с ttlMs и cacheScope: private (IQD-MCP-003).
func (s *Server) ToolsList() any {
	out := make([]map[string]any, 0, len(s.Tools))
	for _, t := range s.Tools {
		out = append(out, map[string]any{
			"name":        t.Name,
			"title":       t.Title,
			"description": t.Description,
			"inputSchema": t.InputSchema,
			"annotations": annotationsFor(t),
		})
	}
	return map[string]any{"tools": out, "ttlMs": 300000, "cacheScope": "private"}
}

// annotationsFor — честные подсказки (IQD-MCP-008): read-only там, где действительно только чтение.
func annotationsFor(t Tool) map[string]any {
	readOnly := !isMutating(t.Name)
	a := map[string]any{
		"readOnlyHint":    readOnly,
		"destructiveHint": false,
		"idempotentHint":  false,
		"openWorldHint":   false,
	}
	if readOnly {
		a["idempotentHint"] = true
	}
	return a
}

var mutating = map[string]bool{
	"create_upload": true, "register_release": true, "deploy_release": true,
	"run_migrations": true, "backup_db": true, "verify_backup": true,
	"set_maintenance_mode": true, "rollback_release": true, "restore_db": true,
	"run_action": true, "cancel_operation": true, "plan_release": true,
}

func isMutating(name string) bool { return mutating[name] }

// Call — выполняет инструмент. Возвращает результат с JSON-представлением structuredContent.
func (s *Server) Call(ctx context.Context, t Tool, in json.RawMessage) (result map[string]any, errObj *Error) {
	defer func() {
		if r := recover(); r != nil {
			// IQD-ERR-004: внутренние детали не раскрываются.
			errObj = &Error{Code: CodeRPCInternal, Message: "INTERNAL: внутренняя ошибка"}
			result = nil
		}
	}()
	res, e := t.Handler(ctx, in)
	if e != nil {
		return nil, e
	}
	b, err := json.Marshal(res.Structured)
	if err != nil {
		return nil, &Error{Code: CodeRPCInternal, Message: "INTERNAL: сериализация"}
	}
	text := res.Text
	if text == "" {
		text = fmt.Sprintf("%s: %s", t.Name, string(b))
	}
	out := map[string]any{
		"content":           []map[string]any{{"type": "text", "text": text}},
		"structuredContent": json.RawMessage(b),
	}
	if res.IsError {
		out["isError"] = true
	}
	return out, nil
}
