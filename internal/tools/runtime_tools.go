package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/runtime"
)

// runtimeTools — инструменты выкладки (ворк 003). Мутации требуют capability и пишутся в аудит
// обёрткой api; здесь — только бизнес-проверки.
func runtimeTools(d Deps) []mcp.Tool {
	return []mcp.Tool{
		toolChecklist(d),
		toolCreateProduct(d),
		toolValidateRelease(d),
		toolRegisterRelease(d),
		toolDeploy(d),
		toolRollback(d),
		toolOperation(d),
		toolStackStatus(d),
		toolLogs(d),
	}
}

func toolChecklist(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "get_deploy_checklist",
		Title:       "Порядок выкладки",
		Description: "Правила и шаги для продукта: что проверить, что вызвать дальше. Работает без знания сервера агентом.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"product_id":{"type":"string"}},"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			var in struct {
				ProductID string `json:"product_id"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &in); err != nil {
					return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректный product_id"}
				}
			}
			steps := []map[string]any{
				{"step": 1, "tool": "get_node_health", "why": "убедиться, что узел жив"},
				{"step": 2, "tool": "get_stack_status", "why": "посмотреть активные релизы и контейнеры"},
				{"step": 3, "tool": "validate_release", "why": "проверить манифест до регистрации"},
				{"step": 4, "tool": "register_release", "why": "зафиксировать неизменяемый релиз"},
				{"step": 5, "tool": "deploy_release", "why": "выложить с idempotency_key"},
				{"step": 6, "tool": "get_operation", "why": "дождаться SUCCEEDED/FAILED_SAFE"},
			}
			next := &mcp.Next{Tool: "get_stack_status", Args: map[string]any{}, Why: "текущее состояние"}
			if in.ProductID != "" {
				var active string
				_ = d.L.DB().QueryRowContext(ctx, `SELECT coalesce(active_release_id,'') FROM products WHERE product_id=?`, in.ProductID).Scan(&active)
				if active == "" {
					next = &mcp.Next{Tool: "validate_release", Args: map[string]any{"manifest": map[string]any{}},
						Why: "продукт ещё не выкладывался: начните с манифеста"}
				}
			}
			return mcp.OK(c.Trace, map[string]any{
				"steps": steps, "policy": "swap для stateless; stateful требует плана и бэкапа (ворк 005)",
				"stop_conditions": []string{"APPROVAL_REQUIRED", "NEEDS_HUMAN"},
				"trace_id":        c.Trace,
			}, next), nil
		},
	}
}

func toolCreateProduct(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "create_product",
		Title:       "Создать продукт",
		Description: "Создаёт продукт, окружение production и scope для него. Только для operator-ключа с deploy:execute.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
			"product_id":{"type":"string"},
			"profile":{"type":"string","enum":["stateless_web_api","stateless_with_external_db","static_frontend","worker_service","stateful_with_bundled_db"]},
			"deploy_policy":{"type":"string","enum":["open","signed","approved"]},
			"domain":{"type":"string"}
		},"required":["product_id","profile"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if e := NeedCap(c, "deploy:execute"); e != nil {
				return mcp.Fail(c.Trace, *e), nil
			}
			var in struct {
				ProductID    string `json:"product_id"`
				Profile      string `json:"profile"`
				DeployPolicy string `json:"deploy_policy"`
				Domain       string `json:"domain"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
			}
			if in.DeployPolicy == "" {
				in.DeployPolicy = "signed"
			}
			policy := in.DeployPolicy
			if in.Profile == "stateful_with_bundled_db" && policy == "open" {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeApprovalRequired, Stage: "create",
					Reason: "stateful-продукт не может иметь политику open", RequiredAction: "выберите signed/approved",
					DocRef: "IQD-007"}), nil
			}
			ts := time.Now().UTC().Format(time.RFC3339Nano)
			_, err := d.L.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
				VALUES(?,?,?,?)`, in.ProductID, in.Profile, policy, ts)
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return mcp.Fail(c.Trace, mcp.StepErr{Code: "ALREADY_EXISTS", Stage: "create",
						Reason: "продукт уже существует", RequiredAction: "используйте существующий продукт",
						DocRef: "IQD-DEP-001"}), nil
				}
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			_, _ = d.L.DB().ExecContext(ctx, `INSERT INTO environments(product_id,environment,domain,created_at)
				VALUES(?,?,?,?)`, in.ProductID, "production", nullable(in.Domain), ts)
			// Скоуп создаётся вместе с продуктом (ADR-102): ключ «только этот продукт».
			scopeID, err := auth.CreateScope(ctx, d.L, "product:"+in.ProductID, auth.RoleOperator,
				[]byte(fmt.Sprintf(`[%q]`, in.ProductID)), []byte(`["production"]`),
				[]byte(`["deploy:execute","logs:read","deploy:rollback"]`), "system")
			if err != nil {
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL: scope"}
			}
			_ = d.L.Audit(ctx, ledger.AuditEntry{ActorID: c.Key.KeyID, ActorType: "agent_key", KeyRole: c.Key.Role,
				Via: c.Via, ToolName: "create_product", Target: in.ProductID, Result: "ok", TraceID: c.Trace})
			return mcp.OK(c.Trace, map[string]any{"product_id": in.ProductID, "profile": in.Profile,
				"environment": "production", "scope": "product:" + in.ProductID, "scope_id": scopeID,
				"next": "validate_release", "trace_id": c.Trace},
				&mcp.Next{Tool: "validate_release", Args: map[string]any{"manifest": map[string]any{}},
					Why: "проверить манифест"}), nil
		},
	}
}

func toolValidateRelease(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "validate_release",
		Title:       "Проверить манифест",
		Description: "Проверяет манифест без записи. Возвращает все нарушения сразу.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"manifest":{"type":"object"}},"required":["manifest"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			var in struct {
				Manifest json.RawMessage `json:"manifest"`
			}
			if err := json.Unmarshal(raw, &in); err != nil || len(in.Manifest) == 0 {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "нужен объект manifest"}
			}
			m, errs := manifest.Parse(in.Manifest)
			if len(errs) > 0 {
				steps := make([]mcp.StepErr, 0, len(errs))
				for _, e := range errs {
					steps = append(steps, mcp.StepErr{Code: e.Code, Stage: "validate", Reason: e.Field + ": " + e.Reason,
						RequiredAction: "исправить манифест", DocRef: e.DocRef})
				}
				return mcp.Fail(c.Trace, steps...), nil
			}
			if perr := runtime.CheckPlatform(m); perr != nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: runtime.CodeUnsupportedOnPlatform, Stage: "validate",
					Reason: perr.Error(), RequiredAction: "использовать bridge-сеть (network.host не поддерживается на Windows)",
					DocRef: "IQD-WIN-011"}), nil
			}
			h, _ := manifest.Hash(m)
			return mcp.OK(c.Trace, map[string]any{"ok": true, "manifest_hash": h,
				"profile": m.Profile, "version": m.Version, "trace_id": c.Trace},
				&mcp.Next{Tool: "register_release", Args: map[string]any{"manifest": m},
					Why: "зафиксировать релиз"}), nil
		},
	}
}

func toolRegisterRelease(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "register_release",
		Title:       "Зарегистрировать релиз",
		Description: "Регистрирует неизменяемый релиз (манифест + digest). Регистрация один раз.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"manifest":{"type":"object"}},"required":["manifest"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if e := NeedCap(c, "release:register"); e != nil {
				return mcp.Fail(c.Trace, *e), nil
			}
			var in struct {
				Manifest json.RawMessage `json:"manifest"`
			}
			if err := json.Unmarshal(raw, &in); err != nil || len(in.Manifest) == 0 {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "нужен объект manifest"}
			}
			m, errs := manifest.Parse(in.Manifest)
			if len(errs) > 0 {
				steps := make([]mcp.StepErr, 0, len(errs))
				for _, e := range errs {
					steps = append(steps, mcp.StepErr{Code: e.Code, Stage: "validate", Reason: e.Field + ": " + e.Reason,
						RequiredAction: "исправить манифест", DocRef: e.DocRef})
				}
				return mcp.Fail(c.Trace, steps...), nil
			}
			if perr := runtime.CheckPlatform(m); perr != nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: runtime.CodeUnsupportedOnPlatform, Stage: "register",
					Reason: perr.Error(), RequiredAction: "использовать bridge-сеть (network.host не поддерживается на Windows)",
					DocRef: "IQD-WIN-011"}), nil
			}
			if !c.Key.AllowsProduct(m.ProductID) {
				return mcp.Fail(c.Trace, notFound("продукт")), nil
			}
			var exists int
			_ = d.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id=?`, m.ProductID).Scan(&exists)
			if exists == 0 {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeNotFound, Stage: "register",
					Reason: "продукт не создан", RequiredAction: "вызвать create_product", DocRef: "IQD-DEP-001"}), nil
			}
			// Домены и сетевые зависимости требуют гранта admin (IQD-MAN-007, IQD-NET-007).
			missing, gerr := runtime.MissingGrants(ctx, d.L, m)
			if gerr != nil {
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			if len(missing) > 0 {
				steps := make([]mcp.StepErr, 0, len(missing))
				for _, x := range missing {
					steps = append(steps, mcp.StepErr{Code: mcp.CodeGrantRequired, Stage: "register",
						Reason: "нет гранта: " + x, RequiredAction: "администратор должен выдать грант (iqd cli grant-add)",
						DocRef: "IQD-NET-007", Actor: "human"})
				}
				return mcp.Fail(c.Trace, steps...), nil
			}
			h, _ := manifest.Hash(m)
			relID := "rel_" + h[:16]
			// Идемпотентно по содержимому: тот же продукт+версия+digest → тот же релиз (200-семантика),
			// тот же release_id с другим содержимым — конфликт.
			var existingHash, existingDigest string
			err := d.L.DB().QueryRowContext(ctx, `SELECT manifest_hash,image_digest FROM releases WHERE release_id=?`, relID).
				Scan(&existingHash, &existingDigest)
			if err == nil {
				if existingHash == h && existingDigest == m.Artifact.Digest {
					return mcp.OK(c.Trace, map[string]any{"release_id": relID, "manifest_hash": h, "already_registered": true,
						"product_id": m.ProductID, "version": m.Version, "trace_id": c.Trace},
						&mcp.Next{Tool: "deploy_release", Args: map[string]any{"product_id": m.ProductID,
							"release_id": relID, "idempotency_key": "<uuid>"}, Why: "выложить релиз"}), nil
				}
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeIdempotencyConflict, Stage: "register",
					Reason: "release_id занят другим содержимым", RequiredAction: "изменить версию или digest",
					DocRef: "IQD-DEP-001"}), nil
			}
			rawManifest, _ := json.Marshal(m)
			_, err = d.L.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,
				manifest_hash,manifest_json,created_at) VALUES(?,?,?,?,?,?,?)`,
				relID, m.ProductID, m.Version, m.Artifact.Digest, h, string(rawManifest),
				time.Now().UTC().Format(time.RFC3339Nano))
			if err != nil {
				if strings.Contains(err.Error(), "UNIQUE") {
					return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeIdempotencyConflict, Stage: "register",
						Reason: "релиз уже зарегистрирован", RequiredAction: "использовать существующий release_id",
						DocRef: "IQD-DEP-001"}), nil
				}
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			_ = d.L.Audit(ctx, ledger.AuditEntry{ActorID: c.Key.KeyID, ActorType: "agent_key", KeyRole: c.Key.Role,
				Via: c.Via, ToolName: "register_release", Target: m.ProductID, ReleaseVersion: m.Version,
				ManifestHash: h, Result: "ok", TraceID: c.Trace})
			return mcp.OK(c.Trace, map[string]any{"release_id": relID, "manifest_hash": h,
				"product_id": m.ProductID, "version": m.Version, "trace_id": c.Trace},
				&mcp.Next{Tool: "deploy_release", Args: map[string]any{"product_id": m.ProductID,
					"release_id": relID, "idempotency_key": "<uuid>"}, Why: "выложить релиз"}), nil
		},
	}
}

func toolDeploy(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "deploy_release",
		Title:       "Выложить релиз",
		Description: "Запускает выкладку и сразу возвращает operation_id. Опрашивайте get_operation.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
			"product_id":{"type":"string"},"release_id":{"type":"string"},
			"environment":{"type":"string"},"idempotency_key":{"type":"string"}
		},"required":["product_id","release_id","idempotency_key"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if e := NeedCap(c, "deploy:execute"); e != nil {
				return mcp.Fail(c.Trace, *e), nil
			}
			var in runtime.DeployRequest
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
			}
			if in.Environment == "" {
				in.Environment = "production"
			}
			if !c.Key.AllowsProduct(in.ProductID) || !c.Key.AllowsEnv(in.Environment) {
				return mcp.Fail(c.Trace, notFound("продукт или окружение")), nil
			}
			if d.RT == nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: "EXECUTOR_UNAVAILABLE", Stage: "deploy",
					Reason: "исполнитель не подключён", RequiredAction: "проверить executor", DocRef: "IQD-ARCH-002"}), nil
			}
			in.ActorID = c.Key.KeyID
			op, dup, err := registerDeploy(d, ctx, in)
			if errors.Is(err, runtime.ErrProductNotFound) {
				return mcp.Fail(c.Trace, notFound("продукт")), nil
			}
			if errors.Is(err, runtime.ErrFrozen) {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeFrozen, Stage: "deploy",
					Reason: "продукт заморожен", RequiredAction: "снять заморозку в дашборде",
					DocRef: "IQD-DEP-010"}), nil
			}
			if errors.Is(err, runtime.ErrGrantRequired) {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeGrantRequired, Stage: "authorize",
					Reason: err.Error(), RequiredAction: "администратор должен выдать грант (iqd cli grant-add)",
					DocRef: "IQD-NET-007", Actor: "human"}), nil
			}
			if err != nil && !errors.Is(err, runtime.ErrOperationInProgress) &&
				!errors.Is(err, runtime.ErrIdempotencyConflict) && op.OperationID == "" {
				code, step := runtime.Classify(err)
				return mcp.Fail(c.Trace, mcp.StepErr{Code: code, Stage: step, Reason: err.Error(),
					RequiredAction: "исправить и повторить с новым idempotency_key", DocRef: "IQD-DEP-003"}), nil
			}
			if errors.Is(err, runtime.ErrOperationInProgress) {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeOperationInProgress, Stage: "deploy",
					Reason: "на продукт уже идёт операция", RequiredAction: "дождаться завершения или отменить",
					DocRef: "IQD-DEP-004", Retryable: true}), nil
			}
			if errors.Is(err, runtime.ErrIdempotencyConflict) {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeIdempotencyConflict, Stage: "deploy",
					Reason: "ключ идемпотентности уже использован с другим телом", RequiredAction: "новый ключ",
					DocRef: "IQD-DEP-004"}), nil
			}
			if err != nil {
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			_ = d.L.Audit(ctx, ledger.AuditEntry{ActorID: c.Key.KeyID, ActorType: "agent_key", KeyRole: c.Key.Role,
				Via: c.Via, ToolName: "deploy_release", Target: in.ProductID, Result: "accepted", TraceID: c.Trace})
			// Синхронный вызов выше уже прошёл все проверки и начал операцию (при первом вызове
			// он создаёт её со статусом QUEUED). Фоновое исполнение шагов стартует здесь же.
			if !dup {
				bgReq := runtime.DeployRequest{ProductID: in.ProductID, Environment: in.Environment,
					ReleaseID: in.ReleaseID, ActorID: in.ActorID, IdempotencyKey: in.IdempotencyKey}
				go func() {
					bg, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
					defer cancel()
					defer func() {
						if r := recover(); r != nil {
							slog.Error("deploy: паника в фоновой задаче", "panic", r, "op", bgReq.IdempotencyKey)
							_ = d.RT.SetOperation(context.Background(), bgReq.IdempotencyKey, "FAILED_SAFE", "runtime",
								map[string]string{"error": fmt.Sprint(r)})
						}
					}()
					slog.Info("deploy: задача запущена", "op", bgReq.IdempotencyKey, "release", bgReq.ReleaseID)
					res, err := d.RT.Execute(bg, bgReq)
					slog.Info("deploy: результат", "op", res.OperationID, "status", res.Status, "err", err)
				}()
			}
			return mcp.OK(c.Trace, map[string]any{"operation_id": op.OperationID, "status": op.Status,
				"product_id": in.ProductID, "release_id": in.ReleaseID, "trace_id": c.Trace},
				&mcp.Next{Tool: "get_operation", Args: map[string]any{"operation_id": op.OperationID},
					Why: "дождаться завершения"}), nil
		},
	}
}

func toolRollback(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "rollback_release",
		Title:       "Откатить релиз",
		Description: "Возвращает предыдущий успешный релиз. Требует deploy:rollback.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
			"product_id":{"type":"string"},"environment":{"type":"string"},"idempotency_key":{"type":"string"}
		},"required":["product_id","idempotency_key"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if e := NeedCap(c, "deploy:rollback"); e != nil {
				return mcp.Fail(c.Trace, *e), nil
			}
			var in struct {
				ProductID      string `json:"product_id"`
				Environment    string `json:"environment"`
				IdempotencyKey string `json:"idempotency_key"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
			}
			if in.Environment == "" {
				in.Environment = "production"
			}
			if !c.Key.AllowsProduct(in.ProductID) {
				return mcp.Fail(c.Trace, notFound("продукт")), nil
			}
			if d.RT == nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: "EXECUTOR_UNAVAILABLE", Stage: "rollback",
					Reason: "исполнитель не подключён", RequiredAction: "проверить executor", DocRef: "IQD-ARCH-002"}), nil
			}
			target, err := d.RT.PreviousRelease(ctx, in.ProductID)
			if errors.Is(err, runtime.ErrProductNotFound) {
				return mcp.Fail(c.Trace, notFound("продукт")), nil
			}
			if err != nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeRollbackIncompatible, Stage: "rollback",
					Reason: err.Error(), RequiredAction: "выложить релиз вручную", DocRef: "IQD-DEP-009"}), nil
			}
			res, err := d.RT.Deploy(ctx, runtime.DeployRequest{ProductID: in.ProductID, Environment: in.Environment,
				ReleaseID: target, ActorID: c.Key.KeyID, IdempotencyKey: in.IdempotencyKey})
			if err != nil {
				code := mcp.CodeRollbackIncompatible
				if errors.Is(err, runtime.ErrOperationInProgress) {
					code = mcp.CodeOperationInProgress
				}
				if errors.Is(err, runtime.ErrGrantRequired) {
					code = mcp.CodeGrantRequired
				}
				return mcp.Fail(c.Trace, mcp.StepErr{Code: code, Stage: "rollback", Reason: err.Error(),
					RequiredAction: "проверить состояние и повторить", DocRef: "IQD-DEP-009"}), nil
			}
			bgReq := runtime.DeployRequest{ProductID: in.ProductID, Environment: in.Environment, ReleaseID: target,
				ActorID: c.Key.KeyID, IdempotencyKey: in.IdempotencyKey}
			go func() {
				bg, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
				defer cancel()
				defer func() {
					if r := recover(); r != nil {
						slog.Error("rollback: паника", "panic", r, "op", bgReq.IdempotencyKey)
						_ = d.RT.SetOperation(context.Background(), bgReq.IdempotencyKey, "FAILED_SAFE", "runtime",
							map[string]string{"error": fmt.Sprint(r)})
					}
				}()
				if _, err := d.RT.Execute(bg, bgReq); err != nil {
					slog.Info("rollback: результат", "op", res.OperationID, "err", err)
				}
			}()
			return mcp.OK(c.Trace, map[string]any{"operation_id": res.OperationID, "status": res.Status,
				"target_release_id": target, "trace_id": c.Trace},
				&mcp.Next{Tool: "get_operation", Args: map[string]any{"operation_id": res.OperationID},
					Why: "дождаться завершения"}), nil
		},
	}
}

func toolOperation(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "get_operation",
		Title:       "Статус операции",
		Description: "Статус, шаг и журнал операции. Опрашивайте до SUCCEEDED/FAILED_SAFE/NEEDS_HUMAN.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"operation_id":{"type":"string"}},"required":["operation_id"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			var in struct {
				OperationID string `json:"operation_id"`
			}
			if err := json.Unmarshal(raw, &in); err != nil || in.OperationID == "" {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "нужен operation_id"}
			}
			if d.RT == nil {
				return mcp.Fail(c.Trace, notFound("операция")), nil
			}
			op, err := d.RT.GetOperation(ctx, in.OperationID)
			if errors.Is(err, ledger.ErrNotFound) {
				return mcp.Fail(c.Trace, notFound("операция")), nil
			}
			if err != nil {
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			if !c.Key.AllowsProduct(op.Product) {
				return mcp.Fail(c.Trace, notFound("операция")), nil
			}
			journal, _ := d.RT.JournalOf(ctx, op.ID)
			return mcp.OK(c.Trace, map[string]any{"operation": op, "journal": journal, "trace_id": c.Trace},
				&mcp.Next{Tool: "get_stack_status", Args: map[string]any{}, Why: "итоговое состояние"}), nil
		},
	}
}

func toolStackStatus(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "get_stack_status",
		Title:       "Состояние продуктов",
		Description: "Продукты, активные релизы, контейнеры и слоты.",
		InputSchema: emptyObject,
		Handler: func(ctx context.Context, _ json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if d.RT == nil {
				return mcp.OK(c.Trace, map[string]any{"products": []any{}, "trace_id": c.Trace}, nil), nil
			}
			items, err := d.RT.StackStatus(ctx)
			if err != nil {
				return nil, &mcp.Error{Code: mcp.CodeRPCInternal, Message: "INTERNAL"}
			}
			// Scope: чужие продукты не показываются (IQD-KEY-006).
			filtered := make([]map[string]any, 0, len(items))
			for _, it := range items {
				if pid, _ := it["product_id"].(string); c.Key.AllowsProduct(pid) {
					filtered = append(filtered, it)
				}
			}
			return mcp.OK(c.Trace, map[string]any{"products": filtered, "trace_id": c.Trace}, nil), nil
		},
	}
}

func toolLogs(d Deps) mcp.Tool {
	return mcp.Tool{
		Name:        "read_logs",
		Title:       "Логи продукта",
		Description: "До 500 строк логов активного контейнера. Секреты маскируются; текст помечен untrusted.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{
			"product_id":{"type":"string"},"environment":{"type":"string"},
			"lines":{"type":"integer","minimum":1,"maximum":500}
		},"required":["product_id"],"additionalProperties":false}`),
		Handler: func(ctx context.Context, raw json.RawMessage) (*mcp.ToolResult, *mcp.Error) {
			c := callOf(ctx)
			if e := NeedCap(c, "logs:read"); e != nil {
				return mcp.Fail(c.Trace, *e), nil
			}
			var in struct {
				ProductID   string `json:"product_id"`
				Environment string `json:"environment"`
				Lines       int    `json:"lines"`
			}
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "некорректное тело"}
			}
			if in.Environment == "" {
				in.Environment = "production"
			}
			if !c.Key.AllowsProduct(in.ProductID) {
				return mcp.Fail(c.Trace, notFound("продукт")), nil
			}
			if d.RT == nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: "EXECUTOR_UNAVAILABLE", Stage: "logs",
					Reason: "исполнитель не подключён", RequiredAction: "проверить executor", DocRef: "IQD-ARCH-002"}), nil
			}
			text, err := d.RT.Logs(ctx, in.ProductID, in.Environment, in.Lines)
			if err != nil {
				return mcp.Fail(c.Trace, mcp.StepErr{Code: mcp.CodeNotFound, Stage: "logs",
					Reason: err.Error(), RequiredAction: "проверить, что продукт выложен", DocRef: "IQD-SEC-012"}), nil
			}
			if len(text) > 200_000 {
				text = text[:200_000] + "\n…обрезано"
			}
			return mcp.OK(c.Trace, map[string]any{"product_id": in.ProductID, "environment": in.Environment,
				"text": text, "untrusted": true, "trace_id": c.Trace}, nil), nil
		},
	}
}

func notFound(what string) mcp.StepErr {
	return mcp.StepErr{Code: mcp.CodeNotFound, Stage: "authorize", Reason: what + " не найден",
		RequiredAction: "проверить идентификатор и scope ключа", DocRef: "IQD-KEY-006"}
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// registerDeploy — создание операции (sync) отдельно от исполнения (background).
func registerDeploy(d Deps, ctx context.Context, in runtime.DeployRequest) (runtime.DeployResult, bool, error) {
	_, statErr := d.RT.GetOperation(ctx, in.IdempotencyKey)
	res, derr := d.RT.Deploy(ctx, in)
	return res, statErr == nil && res.OperationID == in.IdempotencyKey, derr
}
