package api

import (
	"crypto/hmac"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// admin — HTTP API дашборда (ворк 004/007). Mounted только за прокси serve→executor и
// только после проверки сессии/токена; отдаёт JSON, не HTML (туннель не должен видеть страницы).
//
//	GET    /api/session            — кто я (проверка сессии)
//	POST   /api/sso/check          — проверка входа (сессия/пароль), выдаёт cookie
//	GET    /api/scopes             — список scopes (агрегаты, без секретов)
//	POST   /api/scopes             — создать scope (роль, продукты, окружения, caps)
//	GET    /api/keys               — список ключей (только prefix, без секрета)
//	POST   /api/keys               — создать ключ; секрет показывается ОДИН раз (IQD-KEY-002)
//	POST   /api/keys/{id}/revoke   — отозвать
//	GET    /api/audit              — последние записи аудита (без секретов)
//	GET    /api/products           — продукты и состояние (через executor)
func (s *Server) adminRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/login", s.apiLogin)
	mux.HandleFunc("POST /api/logout", s.wrapAdminMut(s.apiLogout))
	mux.HandleFunc("GET /api/session", s.wrapAdmin(s.apiSession))
	mux.HandleFunc("GET /api/scopes", s.wrapAdmin(s.apiScopes))
	mux.HandleFunc("POST /api/scopes", s.wrapAdminMut(s.apiCreateScope))
	mux.HandleFunc("GET /api/keys", s.wrapAdmin(s.apiKeys))
	mux.HandleFunc("POST /api/keys", s.wrapAdminMut(s.apiCreateKey))
	mux.HandleFunc("POST /api/keys/{id}/revoke", s.wrapAdminMut(s.apiRevokeKey))
	mux.HandleFunc("GET /api/audit", s.wrapAdmin(s.apiAudit))
}

// adminSessionKey — cookie сессии дашборда (ворк 007 добавит реальный вход/WebAuthn).
const adminSessionKey = "iqd_admin"

// wrapAdmin требует сессию. Пока ворк 007 не сделан, используется серверный токен
// IQD_ADMIN_TOKEN (переменная окружения без значения по умолчанию: без неё админка закрыта).
func (s *Server) wrapAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.isAdmin(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="iqd-admin"`)
			writeJSONError(w, http.StatusUnauthorized, "нужна сессия администратора")
			return
		}
		next(w, r)
	}
}

// apiLogin — вход владельца: токен IQD_ADMIN_TOKEN → подписанная HttpOnly cookie.
// До WebAuthn (ворк 007) это единственный способ получить сессию; токен без значения
// по умолчанию → вход закрыт. Ответ всегда JSON, никогда redirect (ADR-101).
func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	if s.AdminToken == "" {
		writeJSONError(w, http.StatusUnauthorized, "вход не настроен: задайте IQD_ADMIN_TOKEN")
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<12)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "некорректное тело")
		return
	}
	if !hmac.Equal([]byte(in.Token), []byte(s.AdminToken)) {
		time.Sleep(250 * time.Millisecond) // замедление перебора
		writeJSONError(w, http.StatusUnauthorized, "неверный токен")
		return
	}
	if len(s.Pepper) > 0 {
		http.SetCookie(w, newAdminCookie(s.Pepper, requestIsHTTPS(r)))
	}
	s.auditAdmin(r, "login", "owner", "ok")
	writeJSON(w, map[string]any{"ok": true, "admin": true})
}

// apiLogout — выход владельца: очищает cookie сессии (idempotent, без требования сессии).
func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: adminSessionKey, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: requestIsHTTPS(r), SameSite: http.SameSiteStrictMode})
	s.auditAdmin(r, "logout", "owner", "ok")
	writeJSON(w, map[string]any{"ok": true})
}

func (s *Server) isAdmin(r *http.Request) bool {
	if s.AdminToken != "" {
		h := r.Header.Get("Authorization")
		if strings.HasPrefix(h, "Bearer ") && h[7:] == s.AdminToken {
			return true
		}
	}
	// Cookie-сессия: подписанная HMAC (ворк 007).
	if c, err := r.Cookie(adminSessionKey); err == nil && s.verifyAdminCookie(c.Value) {
		return true
	}
	return false
}

func (s *Server) apiSession(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"ok": true, "mode": "admin", "admin": true,
		"version": s.Cfg.Version, "edge": s.Cfg.Edge.Mode, "edge_url": s.Cfg.Edge.URL})
}

func (s *Server) apiScopes(w http.ResponseWriter, r *http.Request) {
	rows, err := s.L.DB().QueryContext(r.Context(), `SELECT scope_id,name,role,products_json,environments_json,
		capabilities_json,created_by,created_at FROM scopes ORDER BY name`)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "ledger")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, role, products, envs, caps, by, at string
		if err := rows.Scan(&id, &name, &role, &products, &envs, &caps, &by, &at); err != nil {
			continue
		}
		var p, e, c []string
		_ = json.Unmarshal([]byte(products), &p)
		_ = json.Unmarshal([]byte(envs), &e)
		_ = json.Unmarshal([]byte(caps), &c)
		out = append(out, map[string]any{"scope_id": id, "name": name, "role": role, "products": p,
			"environments": e, "capabilities": c, "created_by": by, "created_at": at})
	}
	writeJSON(w, map[string]any{"ok": true, "scopes": out, "capabilities": auth.Capabilities})
}

func (s *Server) apiCreateScope(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name         string   `json:"name"`
		Role         string   `json:"role"`
		Products     []string `json:"products"`
		Environments []string `json:"environments"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "некорректное тело")
		return
	}
	if in.Role == "" {
		in.Role = auth.RoleMonitor
	}
	if len(in.Environments) == 0 {
		in.Environments = []string{"*"}
	}
	if in.Products == nil {
		in.Products = []string{}
	}
	if in.Capabilities == nil {
		in.Capabilities = []string{}
	}
	pj, _ := json.Marshal(in.Products)
	ej, _ := json.Marshal(in.Environments)
	cj, _ := json.Marshal(in.Capabilities)
	id, err := auth.CreateScope(r.Context(), s.L, in.Name, in.Role, pj, ej, cj, "dashboard")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.auditAdmin(r, "create_scope", in.Name, "ok")
	writeJSON(w, map[string]any{"ok": true, "scope_id": id, "name": in.Name, "role": in.Role})
}

func (s *Server) apiKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := auth.ListKeys(r.Context(), s.L)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "ledger")
		return
	}
	writeJSON(w, map[string]any{"ok": true, "keys": keys})
}

func (s *Server) apiCreateKey(w http.ResponseWriter, r *http.Request) {
	if s.Pepper == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "pepper не настроен: ключи не создаются")
		return
	}
	var in struct {
		ScopeID string `json:"scope_id"`
		TTL     string `json:"ttl"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "некорректное тело")
		return
	}
	if in.ScopeID == "" {
		writeJSONError(w, http.StatusBadRequest, "нужен scope_id")
		return
	}
	role := auth.RoleMonitor
	if err := s.L.DB().QueryRowContext(r.Context(), `SELECT role FROM scopes WHERE scope_id=?`, in.ScopeID).Scan(&role); err != nil {
		writeJSONError(w, http.StatusNotFound, "scope не найден")
		return
	}
	var ttl time.Duration
	if in.TTL != "" {
		d, err := time.ParseDuration(in.TTL)
		if err != nil || d <= 0 {
			writeJSONError(w, http.StatusBadRequest, "ttl: некорректная длительность")
			return
		}
		ttl = d
	}
	ttl, err := auth.ClampTTL(role, ttl)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	token, keyID, _, err := auth.NewKey(role)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "ключ не создан")
		return
	}
	if err := auth.InsertKey(r.Context(), s.L, s.Pepper, keyID, token, in.ScopeID,
		time.Now().Add(ttl), "dashboard"); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.auditAdmin(r, "create_key", keyID, "ok")
	// Секрет показывается ОДИН раз и не пишется в аудит (IQD-KEY-002).
	writeJSON(w, map[string]any{"ok": true, "key_id": keyID, "role": role,
		"scope_id": in.ScopeID, "expires_in_seconds": int(ttl.Seconds()), "secret": token,
		"show_once": true, "warning": "сохраните ключ: повторно он не показывается"})
}

func (s *Server) apiRevokeKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := auth.RevokeKey(r.Context(), s.L, id); err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "ключ не найден или уже отозван")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "ledger")
		return
	}
	s.auditAdmin(r, "revoke_key", id, "ok")
	writeJSON(w, map[string]any{"ok": true, "key_id": id, "revoked": true})
}

func (s *Server) apiAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.L.DB().QueryContext(r.Context(), `SELECT seq,actor_id,actor_type,key_role,via,tool_name,
		coalesce(target,''),coalesce(release_version,''),coalesce(manifest_hash,''),result,timestamp,trace_id
		FROM audit_log ORDER BY seq DESC LIMIT 200`)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "ledger")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var seq int
		var actor, actorType, role, via, tool, target, rel, hash, result, ts, trace string
		if err := rows.Scan(&seq, &actor, &actorType, &role, &via, &tool, &target, &rel, &hash, &result, &ts, &trace); err != nil {
			continue
		}
		out = append(out, map[string]any{"seq": seq, "actor_id": actor, "actor_type": actorType,
			"key_role": role, "via": via, "tool_name": tool, "target": target, "release_version": rel,
			"manifest_hash": hash, "result": result, "timestamp": ts, "trace_id": trace})
	}
	writeJSON(w, map[string]any{"ok": true, "entries": out})
}

// auditAdmin — запись действий администратора в append-only журнал (IQD-AUD-001).
func (s *Server) auditAdmin(r *http.Request, tool, target, result string) {
	_ = s.L.Audit(r.Context(), ledger.AuditEntry{ActorID: "dashboard", ActorType: "operator",
		KeyRole: "admin", Via: "dashboard", ToolName: tool, Target: target, Result: result,
		TraceID: ledger.NewTraceID()})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
