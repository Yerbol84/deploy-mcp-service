package mcp

import "encoding/json"

// Коды ошибок — стабильные в major-версии (IQD-ERR-002). Реестр из 06_MCP_TOOLS_AND_AGENT_PROTOCOL
// + добавленные ворком 001 (помечены).
const (
	CodeManifestInvalid           = "MANIFEST_INVALID"
	CodeImageNotPinned            = "IMAGE_NOT_PINNED"
	CodeSignatureInvalid          = "SIGNATURE_INVALID"
	CodeArtifactMissing           = "ARTIFACT_MISSING"
	CodeArchMismatch              = "ARCH_MISMATCH"
	CodeSecretMissing             = "SECRET_MISSING"
	CodeForbiddenOption           = "FORBIDDEN_OPTION"
	CodeGrantRequired             = "GRANT_REQUIRED"
	CodeDomainConflict            = "DOMAIN_CONFLICT"
	CodeNodeCapacityExceeded      = "NODE_CAPACITY_EXCEEDED"
	CodeGateFailed                = "GATE_FAILED"
	CodeGateUnavailable           = "GATE_UNAVAILABLE"
	CodeSchemaMismatch            = "SCHEMA_MISMATCH"
	CodeMigrationChecksumMismatch = "MIGRATION_CHECKSUM_MISMATCH"
	CodeBackupFailed              = "BACKUP_FAILED"
	CodeRecoveryNotReady          = "RECOVERY_NOT_READY"
	CodeWritersActive             = "WRITERS_ACTIVE"
	CodeMigrationFailed           = "MIGRATION_FAILED"
	CodeHealthcheckTimeout        = "HEALTHCHECK_TIMEOUT"
	CodeProfileChangeDenied       = "PROFILE_CHANGE_DENIED"
	CodePlanStale                 = "PLAN_STALE"
	CodeOperationInProgress       = "OPERATION_IN_PROGRESS"
	CodeIdempotencyConflict       = "IDEMPOTENCY_CONFLICT"
	CodeRollbackIncompatible      = "ROLLBACK_INCOMPATIBLE"
	CodeApprovalRequired          = "APPROVAL_REQUIRED"
	CodeFrozen                    = "FROZEN"
	CodeForbidden                 = "FORBIDDEN"
	CodeNotFound                  = "NOT_FOUND"
	CodeRateLimited               = "RATE_LIMITED"
	CodeNodeDrift                 = "NODE_DRIFT"
	CodeNeedsHuman                = "NEEDS_HUMAN"
	CodeInternal                  = "INTERNAL"
	CodeMigrationNoRollback       = "MIGRATION_NO_ROLLBACK" // work/001 ADR-106
	CodeEnvVarSetMismatch         = "ENV_VAR_SET_MISMATCH"  // work/001 ADR-102
	CodeUnsupportedLifecycle      = "UNSUPPORTED_LIFECYCLE" // work/001 ADR-106
)

// Reg — конверт ошибки инструмента (IQD-ERR-001): все поля обязательны.
type Reg struct {
	Code           string `json:"code"`
	Stage          string `json:"stage"`
	Severity       string `json:"severity"` // blocker | warning | info
	Reason         string `json:"reason"`
	RequiredAction string `json:"required_action"`
	DocRef         string `json:"doc_ref"`
	Retryable      bool   `json:"retryable"`
	Actor          string `json:"actor"` // agent | human | none
}

// ErrPayload — тело результата, когда инструмент завершился ошибкой (isError=true).
type ErrPayload struct {
	OK      bool   `json:"ok"`
	Errors  []Reg  `json:"errors"`
	TraceID string `json:"trace_id"`
}

// StepErr — ошибка шага, которую инструмент превращает в Reg.
type StepErr struct {
	Code           string
	Stage          string
	Severity       string
	Reason         string
	RequiredAction string
	DocRef         string
	Retryable      bool
	Actor          string
}

// ToReg конвертирует StepErr в Reg.
func (s StepErr) ToReg() Reg {
	sev := s.Severity
	if sev == "" {
		sev = "blocker"
	}
	act := s.Actor
	if act == "" {
		act = "agent"
	}
	return Reg{Code: s.Code, Stage: s.Stage, Severity: sev, Reason: s.Reason,
		RequiredAction: s.RequiredAction, DocRef: s.DocRef, Retryable: s.Retryable, Actor: act}
}

// Success — конверт успеха: {"ok":true,"data":{…},"next_action":{…},"trace_id":"…"}.
type Success struct {
	OK         bool   `json:"ok"`
	Data       any    `json:"data"`
	NextAction *Next  `json:"next_action,omitempty"`
	TraceID    string `json:"trace_id"`
}

// Next — подсказка агенту, что вызвать дальше и почему (IQD-AGT-002).
type Next struct {
	Tool string         `json:"tool"`
	Args map[string]any `json:"args"`
	Why  string         `json:"why"`
}

// OK собирает успешный ToolResult.
func OK(trace string, data any, next *Next) *ToolResult {
	s := Success{OK: true, Data: data, NextAction: next, TraceID: trace}
	return &ToolResult{Structured: s, Text: summaryOf(s)}
}

// Fail собирает ошибочный ToolResult (isError=true, structuredContent — ErrPayload).
func Fail(trace string, errs ...StepErr) *ToolResult {
	p := ErrPayload{OK: false, Errors: make([]Reg, 0, len(errs)), TraceID: trace}
	for _, e := range errs {
		p.Errors = append(p.Errors, e.ToReg())
	}
	return &ToolResult{Structured: p, IsError: true, Text: summaryOf(p)}
}

func summaryOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
