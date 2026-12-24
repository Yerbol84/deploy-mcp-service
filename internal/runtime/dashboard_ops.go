package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// Операции дашборда поверх MCP-ядра: деплой образа из реестра, валидация/регистрация
// релиза, выкладка и откат от имени владельца (ADR-116/117, IQD-DASH-009/010).

// ImageInfo — результат проверки образа в реестре (pull + inspect).
type ImageInfo struct {
	Ref        string `json:"ref"`
	Image      string `json:"image"` // имя образа без тега/digest
	Digest     string `json:"digest"`
	SizeBytes  int64  `json:"size_bytes"`
	Arch       string `json:"architecture"`
	OS         string `json:"os"`
	Platform   string `json:"platform"`
	PulledFrom string `json:"pulled_from,omitempty"`
}

// ManifestIssue — нарушение манифеста/предусловий для дашборда (единый формат с mcp.StepErr).
type ManifestIssue struct {
	Code           string `json:"code"`
	Stage          string `json:"stage"`
	Reason         string `json:"reason"`
	RequiredAction string `json:"required_action"`
	DocRef         string `json:"doc_ref"`
}

// RegisterResult — итог регистрации релиза из дашборда.
type RegisterResult struct {
	ReleaseID         string `json:"release_id"`
	Version           string `json:"version"`
	ProductID         string `json:"product_id"`
	ManifestHash      string `json:"manifest_hash"`
	AlreadyRegistered bool   `json:"already_registered,omitempty"`
	ProductCreated    bool   `json:"product_created,omitempty"`
}

// splitImageRef разбирает ссылку на образ на имя, тег и digest.
func splitImageRef(ref string) (repo, tag, digest string) {
	ref = strings.TrimSpace(ref)
	if i := strings.Index(ref, "@"); i >= 0 {
		digest = ref[i+1:]
		ref = ref[:i]
	}
	// Тег — только после последнего «/» (чтобы не принять порт реестра за тег).
	slash := strings.LastIndex(ref, "/")
	if c := strings.LastIndex(ref, ":"); c > slash {
		tag = ref[c+1:]
		ref = ref[:c]
	}
	return ref, tag, digest
}

// ResolveImage тянет образ из реестра и возвращает закреплённый digest (ADR-117).
func (e *Engine) ResolveImage(ctx context.Context, ref string) (ImageInfo, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.ContainsAny(ref, " \t\r\n") {
		return ImageInfo{}, fmt.Errorf("некорректная ссылка на образ")
	}
	if e.D == nil {
		return ImageInfo{}, fmt.Errorf("docker недоступен")
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := e.D.Pull(pctx, ref); err != nil {
		return ImageInfo{}, err
	}
	img, err := e.D.InspectImage(ctx, ref)
	if err != nil {
		return ImageInfo{}, err
	}
	repo, _, digest := splitImageRef(ref)
	if digest == "" {
		// Тег не закреплён: берём RepoDigest из inspect (имя может быть с префиксом реестра).
		for _, rd := range img.RepoDigests {
			if i := strings.LastIndex(rd, "@"); i > 0 {
				if rd[:i] == repo || strings.HasSuffix(rd[:i], "/"+repo) {
					digest = rd[i+1:]
					break
				}
			}
		}
		if digest == "" && len(img.RepoDigests) > 0 {
			if i := strings.LastIndex(img.RepoDigests[0], "@"); i > 0 {
				digest = img.RepoDigests[0][i+1:]
			}
		}
	}
	if !strings.HasPrefix(digest, "sha256:") || len(digest) != len("sha256:")+64 {
		return ImageInfo{}, fmt.Errorf("не удалось закрепить digest для %s: нет RepoDigest (образ собран локально?)", ref)
	}
	platform := ""
	if img.Os != "" && img.Architecture != "" {
		platform = img.Os + "/" + img.Architecture
	}
	return ImageInfo{Ref: ref, Image: repo, Digest: digest, SizeBytes: img.Size,
		Arch: img.Architecture, OS: img.Os, Platform: platform}, nil
}

// ValidateManifest проверяет манифест из дашборда: форма, платформа, гранты (IQD-ERR-003).
func (e *Engine) ValidateManifest(ctx context.Context, raw []byte) (manifest.Manifest, []ManifestIssue) {
	m, errs := manifest.Parse(raw)
	if len(errs) > 0 {
		out := make([]ManifestIssue, 0, len(errs))
		for _, x := range errs {
			out = append(out, ManifestIssue{Code: x.Code, Stage: "validate",
				Reason: x.Field + ": " + x.Reason, RequiredAction: "исправить манифест", DocRef: x.DocRef})
		}
		return m, out
	}
	if perr := CheckPlatform(m); perr != nil {
		return m, []ManifestIssue{{Code: CodeUnsupportedOnPlatform, Stage: "validate",
			Reason: perr.Error(), RequiredAction: "использовать bridge-сеть (network.host не поддерживается на Windows)",
			DocRef: "IQD-WIN-011"}}
	}
	missing, gerr := MissingGrants(ctx, e.L, m)
	if gerr != nil {
		return m, []ManifestIssue{{Code: "INTERNAL", Stage: "validate", Reason: "не удалось проверить гранты",
			RequiredAction: "повторить", DocRef: "IQD-NET-007"}}
	}
	if len(missing) > 0 {
		out := make([]ManifestIssue, 0, len(missing))
		for _, x := range missing {
			out = append(out, ManifestIssue{Code: "GRANT_REQUIRED", Stage: "validate",
				Reason: "нет гранта: " + x, RequiredAction: "выдать грант в разделе «Доступ → Гранты»",
				DocRef: "IQD-NET-007"})
		}
		return m, out
	}
	return m, nil
}

// RegisterRelease регистрирует неизменяемый релиз из дашборда. Продукт создаётся
// автоматически (политика signed), если его ещё нет (ADR-117).
func (e *Engine) RegisterRelease(ctx context.Context, raw []byte, actor string) (RegisterResult, []ManifestIssue, error) {
	m, issues := e.ValidateManifest(ctx, raw)
	if len(issues) > 0 {
		return RegisterResult{}, issues, nil
	}
	if actor == "" {
		actor = "dashboard"
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	var exists int
	if err := e.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id=?`, m.ProductID).Scan(&exists); err != nil {
		return RegisterResult{}, nil, err
	}
	created := false
	if exists == 0 {
		if _, err := e.L.DB().ExecContext(ctx, `INSERT INTO products(product_id,profile,deploy_policy,created_at)
			VALUES(?,?,?,?)`, m.ProductID, m.Profile, "signed", ts); err != nil {
			if !strings.Contains(err.Error(), "UNIQUE") {
				return RegisterResult{}, nil, err
			}
		} else {
			created = true
			var domain any
			if len(m.Network.Domains) > 0 {
				domain = m.Network.Domains[0]
			}
			if _, err := e.L.DB().ExecContext(ctx, `INSERT INTO environments(product_id,environment,domain,created_at)
				VALUES(?,?,?,?)`, m.ProductID, "production", domain, ts); err != nil && !strings.Contains(err.Error(), "UNIQUE") {
				return RegisterResult{}, nil, err
			}
			// Scope продукта (ADR-102): ключ «только этот продукт».
			_, _ = auth.CreateScope(ctx, e.L, "product:"+m.ProductID, auth.RoleOperator,
				[]byte(fmt.Sprintf(`[%q]`, m.ProductID)), []byte(`["production"]`),
				[]byte(`["deploy:execute","logs:read","deploy:rollback"]`), "dashboard")
		}
	}
	h, _ := manifest.Hash(m)
	relID := "rel_" + h[:16]
	var existingHash, existingDigest string
	err := e.L.DB().QueryRowContext(ctx, `SELECT manifest_hash,image_digest FROM releases WHERE release_id=?`, relID).
		Scan(&existingHash, &existingDigest)
	if err == nil {
		if existingHash == h && existingDigest == m.Artifact.Digest {
			return RegisterResult{ReleaseID: relID, Version: m.Version, ProductID: m.ProductID,
				ManifestHash: h, AlreadyRegistered: true, ProductCreated: created}, nil, nil
		}
		return RegisterResult{}, []ManifestIssue{{Code: "IDEMPOTENCY_CONFLICT", Stage: "register",
			Reason: "release_id занят другим содержимым", RequiredAction: "изменить версию или digest",
			DocRef: "IQD-DEP-001"}}, nil
	}
	rawManifest, _ := json.Marshal(m)
	if _, err := e.L.DB().ExecContext(ctx, `INSERT INTO releases(release_id,product_id,version,image_digest,
		manifest_hash,manifest_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		relID, m.ProductID, m.Version, m.Artifact.Digest, h, string(rawManifest), ts); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return RegisterResult{}, []ManifestIssue{{Code: "IDEMPOTENCY_CONFLICT", Stage: "register",
				Reason:         "релиз с этой версией уже зарегистрирован (другое содержимое)",
				RequiredAction: "изменить версию", DocRef: "IQD-DEP-001"}}, nil
		}
		return RegisterResult{}, nil, err
	}
	_ = e.L.Audit(ctx, ledger.AuditEntry{ActorID: actor, ActorType: "operator", KeyRole: "admin",
		Via: "dashboard", ToolName: "register_release", Target: m.ProductID, ReleaseVersion: m.Version,
		ManifestHash: h, Result: "ok", TraceID: ledger.NewTraceID()})
	return RegisterResult{ReleaseID: relID, Version: m.Version, ProductID: m.ProductID,
		ManifestHash: h, ProductCreated: created}, nil, nil
}

// NewIdempotencyKey — ключ идемпотентности для операций из дашборда.
func NewIdempotencyKey() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "op_" + hex.EncodeToString(b)
}

func validIdempotencyKey(k string) bool {
	if len(k) == 0 || len(k) > 128 {
		return false
	}
	for _, r := range k {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// DashboardDeploy запускает выкладку релиза из дашборда: операция создаётся синхронно,
// шаги выполняются в фоне (как deploy_release у MCP-агента). Возвращает операцию.
func (e *Engine) DashboardDeploy(ctx context.Context, product, releaseID, idemKey string) (DeployResult, bool, error) {
	if product == "" || releaseID == "" {
		return DeployResult{}, false, fmt.Errorf("нужны product_id и release_id")
	}
	if idemKey == "" {
		idemKey = NewIdempotencyKey()
	}
	if !validIdempotencyKey(idemKey) {
		return DeployResult{}, false, fmt.Errorf("idempotency_key: допустимы латиница, цифры, «_» и «-» (до 128 символов)")
	}
	req := DeployRequest{ProductID: product, Environment: productEnv, ReleaseID: releaseID,
		ActorID: "dashboard", IdempotencyKey: idemKey}
	res, err := e.Deploy(ctx, req)
	if err != nil {
		return res, false, err
	}
	// Новая операция — в QUEUED; повтор с тем же ключом возвращает существующую.
	fresh := res.Status == "QUEUED"
	if fresh {
		e.runDeployBackground(req)
		e.auditOp(ctx, "deploy_release", product, "accepted")
	}
	return res, fresh, nil
}

// DashboardRollback откатывает продукт на предыдущий успешный релиз (или на указанный).
func (e *Engine) DashboardRollback(ctx context.Context, product, releaseID, idemKey string) (DeployResult, string, error) {
	if product == "" {
		return DeployResult{}, "", fmt.Errorf("нужен product_id")
	}
	if err := e.requireProduct(ctx, product); err != nil {
		return DeployResult{}, "", err
	}
	target := releaseID
	if target == "" {
		prev, err := e.PreviousRelease(ctx, product)
		if err != nil {
			return DeployResult{}, "", err
		}
		target = prev
	} else {
		rel, err := e.LoadRelease(ctx, target)
		if err != nil || rel.Product != product {
			return DeployResult{}, "", fmt.Errorf("релиз %s не найден у продукта %s", target, product)
		}
	}
	if idemKey == "" {
		idemKey = NewIdempotencyKey()
	}
	if !validIdempotencyKey(idemKey) {
		return DeployResult{}, "", fmt.Errorf("idempotency_key: допустимы латиница, цифры, «_» и «-» (до 128 символов)")
	}
	req := DeployRequest{ProductID: product, Environment: productEnv, ReleaseID: target,
		ActorID: "dashboard", IdempotencyKey: idemKey}
	res, err := e.Deploy(ctx, req)
	if err != nil {
		return res, target, err
	}
	if res.Status == "QUEUED" {
		e.runDeployBackground(req)
		e.auditOp(ctx, "rollback_release", product, "accepted")
	}
	return res, target, nil
}

// runDeployBackground исполняет шаги операции в фоне с собственным таймаутом и защитой от паники.
func (e *Engine) runDeployBackground(req DeployRequest) {
	go func() {
		bg, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		defer func() {
			if r := recover(); r != nil {
				_ = e.SetOperation(context.Background(), req.IdempotencyKey, "FAILED_SAFE", "runtime",
					map[string]string{"error": fmt.Sprint(r)})
			}
		}()
		_, _ = e.Execute(bg, req)
	}()
}

// DeployErrorCode переводит ошибку выкладки в машиночитаемый код для admin-API.
func DeployErrorCode(err error) (code string, status int) {
	switch {
	case errors.Is(err, ErrOperationInProgress):
		return "OPERATION_IN_PROGRESS", 409
	case errors.Is(err, ErrIdempotencyConflict):
		return "IDEMPOTENCY_CONFLICT", 409
	case errors.Is(err, ErrProductNotFound):
		return "NOT_FOUND", 404
	case errors.Is(err, ErrFrozen):
		return "FROZEN", 409
	case errors.Is(err, ErrGrantRequired):
		return "GRANT_REQUIRED", 409
	case errors.Is(err, ledger.ErrNotFound):
		return "NOT_FOUND", 404
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "NOT_FOUND"):
		return "NOT_FOUND", 404
	case strings.Contains(msg, CodeUnsupportedOnPlatform):
		return CodeUnsupportedOnPlatform, 400
	case strings.Contains(msg, "GRANT_REQUIRED"):
		return "GRANT_REQUIRED", 409
	case strings.Contains(msg, "FROZEN"):
		return "FROZEN", 409
	case strings.Contains(msg, "HEALTHCHECK_TIMEOUT"):
		return "HEALTHCHECK_TIMEOUT", 400
	}
	return "DEPLOY_FAILED", 400
}
