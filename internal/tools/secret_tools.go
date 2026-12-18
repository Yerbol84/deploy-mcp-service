package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
)

// secretTools — управление секретами (ворк 006, ранняя часть: запись/список/отзыв).
// Значение никогда не возвращается: только версии и факт наличия (IQD-SEC-009).
func secretTools(d Deps) []mcp.Tool {
	return []mcp.Tool{
		{
			Name:        "set_secret",
			Title:       "Записать секрет",
			Description: "Добавляет новую версию секрета продукта. Значение не возвращается и не попадает в аудит. Прочитать секрет через MCP нельзя никогда.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{
				"ref":{"type":"string","description":"product/name, например demo-api/db-password"},
				"value":{"type":"string","minLength":1,"maxLength":65536}
			},"required":["ref","value"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
				c := callOf(ctx)
				if e := NeedCap(c, "secret:write"); e != nil {
					return mcp.Fail(c.Trace, *e), nil
				}
				var in struct {
					Ref   string `json:"ref"`
					Value string `json:"value"`
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
				}
				product, _, ok := strings.Cut(in.Ref, "/")
				if !ok || !c.Key.AllowsProduct(product) {
					return mcp.Fail(c.Trace, notFound("секрет")), nil
				}
				if d.Sec == nil {
					return mcp.Fail(c.Trace, mcp.StepErr{Code: "EXECUTOR_UNAVAILABLE", Stage: "secret",
						Reason: "исполнитель не подключён", RequiredAction: "проверить executor", DocRef: "IQD-ARCH-002"}), nil
				}
				ver, err := d.Sec.Set(ctx, in.Ref, in.Value)
				if err != nil {
					return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeManifestInvalid, Stage: "secret",
						Reason: err.Error(), RequiredAction: "проверить ref", DocRef: "IQD-SEC-009"}), nil
				}
				// В аудит — только факт и номер версии, без значения.
				_ = d.L.Audit(ctx, ledger.AuditEntry{ActorID: c.Key.KeyID, ActorType: "agent_key", KeyRole: c.Key.Role,
					Via: c.Via, ToolName: "set_secret", Target: in.Ref, Result: "ok", TraceID: c.Trace})
				return mcp.OK(c.Trace, map[string]any{"ref": in.Ref, "version": ver, "value_returned": false,
					"next": "повторите deploy_release с новым idempotency_key", "trace_id": c.Trace}, nil), nil
			},
		},
		{
			Name:        "list_secrets",
			Title:       "Секреты продукта",
			Description: "Версии секретов продукта без значений.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"product_id":{"type":"string"}},"required":["product_id"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
				c := callOf(ctx)
				if e := NeedCap(c, "secret:write"); e != nil {
					return mcp.Fail(c.Trace, *e), nil
				}
				var in struct {
					ProductID string `json:"product_id"`
				}
				if err := json.Unmarshal(raw, &in); err != nil || in.ProductID == "" {
					return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "нужен product_id"}
				}
				if !c.Key.AllowsProduct(in.ProductID) {
					return mcp.Fail(c.Trace, notFound("продукт")), nil
				}
				if d.Sec == nil {
					return mcp.OK(c.Trace, map[string]any{"secrets": []any{}, "trace_id": c.Trace}, nil), nil
				}
				list, err := d.Sec.List(ctx, in.ProductID+"/")
				if err != nil {
					return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
				}
				return mcp.OK(c.Trace, map[string]any{"secrets": list, "values_returned": false,
					"trace_id": c.Trace}, nil), nil
			},
		},
		{
			Name:        "revoke_secret_version",
			Title:       "Отозвать версию секрета",
			Description: "Отзывает версию секрета: откат на неё станет невозможен.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{
				"ref":{"type":"string"},"version":{"type":"integer","minimum":1}
			},"required":["ref","version"],"additionalProperties":false}`),
			Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
				c := callOf(ctx)
				if e := NeedCap(c, "secret:write"); e != nil {
					return mcp.Fail(c.Trace, *e), nil
				}
				var in struct {
					Ref     string `json:"ref"`
					Version int    `json:"version"`
				}
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
				}
				product, _, ok := strings.Cut(in.Ref, "/")
				if !ok || !c.Key.AllowsProduct(product) || d.Sec == nil {
					return mcp.Fail(c.Trace, notFound("секрет")), nil
				}
				if err := d.Sec.Revoke(ctx, in.Ref, in.Version); err != nil {
					if errors.Is(err, ledger.ErrNotFound) {
						return mcp.Fail(c.Trace, notFound("версия секрета")), nil
					}
					return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
				}
				_ = d.L.Audit(ctx, ledger.AuditEntry{ActorID: c.Key.KeyID, ActorType: "agent_key", KeyRole: c.Key.Role,
					Via: c.Via, ToolName: "revoke_secret_version", Target: in.Ref, Result: "ok", TraceID: c.Trace})
				return mcp.OK(c.Trace, map[string]any{"ref": in.Ref, "version": in.Version, "revoked": true,
					"trace_id": c.Trace}, nil), nil
			},
		},
	}
}
