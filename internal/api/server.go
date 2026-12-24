// Package api — HTTP-процесс serve: дашборд, /mcp, /healthz, /readyz.
// serve не имеет docker.sock и ledger-записи мутаций: только чтение через RPC исполнителя (IQD-ARCH-002).
package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/mcp"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
	"github.com/aqplatform/iqdeploymcp/internal/runtime"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
	"github.com/aqplatform/iqdeploymcp/internal/web"
)

const (
	maxBodyBytes = 1 << 20 // 1 МБ на MCP-запрос (IQD-SEC-005)
	tokenBucket  = 600     // 600 запросов/мин на ключ
)

// Server — обработчик HTTP.
type Server struct {
	L        *ledger.Ledger
	Cfg      config.Config
	Verifier *auth.Verifier
	MCP      *mcp.Server
	ExecOK   func() bool
	Log      *slog.Logger
	// Upstream — локальный endpoint исполнителя (unix-socket на Linux, named pipe на Windows).
	// Если задан, serve не обслуживает /mcp сам, а проксирует его целиком (заголовки и тело)
	// исполнителю (IQD-ARCH-002).
	Upstream string
	// Pepper — нужен для создания ключей из дашборда (HMAC вне БД).
	Pepper []byte
	// AdminToken — серверный токен админки до появления входа через WebAuthn (ворк 007).
	AdminToken string
	// RT — исполнитель (Docker + ledger). Маршруты дашборда из dashboardRoutes
	// регистрируются только при RT != nil: в serve их проксирует adminProxy (IQD-ARCH-002).
	RT *runtime.Engine
	// Sec — хранилище секретов (только исполнитель).
	Sec *secrets.Store
	// Docs — встроенные документы для экрана «Документация» (nil → tools.Docs()).
	Docs map[string]string

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	n     int
	start time.Time
}

// Handler собирает маршруты.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("POST /mcp", s.withSecurity(s.mcpHandler))
	mux.HandleFunc("GET /mcp", s.mcpGetRejected)
	mux.HandleFunc("DELETE /mcp", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Allow", "POST")
		writeJSONError(w, http.StatusMethodNotAllowed, "stateless: DELETE не поддерживается")
	})
	s.adminRoutes(mux)
	s.dashboardRoutes(mux)
	s.adminProxy(mux)
	mux.HandleFunc("/", s.rootHandler)
	return s.commonHeaders(s.logRequests(s.edgeHostCheck(mux)))
}

// rootHandler отдаёт карточку только на точный "/", остальное — 404 JSON.
func (s *Server) rootHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if o := r.Header.Get("Origin"); o != "" && !s.sameOrigin(r, o) {
			writeJSONError(w, http.StatusForbidden, "cross-origin запрос запрещён")
			return
		}
		if s.AdminToken != "" || s.Pepper != nil {
			web.App().ServeHTTP(w, r)
		} else {
			web.Card(s.Cfg.Version, s.Cfg.Edge.Mode, s.Cfg.Edge.URL).ServeHTTP(w, r)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/assets/") && r.Method == http.MethodGet {
		web.Asset().ServeHTTP(w, r)
		return
	}
	writeJSONError(w, http.StatusNotFound, "not found")
}

// edgeHostCheck: если edge настроен (edge.host в config.json), чужой Host → 421 (AQ-DOMAIN-005).
// Исключения: healthz/readyz и локальные обращения (127.0.0.1, localhost, имя контейнера) —
// мониторинг и docker healthcheck не должны зависеть от DNS.
func (s *Server) edgeHostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := strings.ToLower(s.Cfg.Edge.Host)
		if want == "" || r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		host := strings.ToLower(r.Host)
		if i := strings.LastIndex(host, ":"); i >= 0 {
			host = host[:i]
		}
		if host == want || host == "127.0.0.1" || host == "localhost" || host == "iqd-serve" || host == "iqd-executor" {
			next.ServeHTTP(w, r)
			return
		}
		writeJSONError(w, http.StatusMisdirectedRequest, "неизвестный Host")
	})
}

func (s *Server) commonHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

// withSecurity: браузерные Origin на состояние-меняющих маршрутах отклоняются (AQ-DOMAIN-003, IQD-SEC-005).
func (s *Server) withSecurity(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && !s.sameOrigin(r, o) {
			writeJSONError(w, http.StatusForbidden, "cross-origin запрос запрещён")
			return
		}
		next(w, r)
	}
}

// sameOrigin проверяет Origin запроса. За прокси serve→executor исходный Host приходит
// в X-Forwarded-Host (executor видит Host: executor), поэтому учитываем его. Допускаем
// и точное совпадение с edge URL (если владелец открыл дашборд через туннель/домен).
func (s *Server) sameOrigin(r *http.Request, origin string) bool {
	origin = strings.TrimSuffix(origin, "/")
	if s.Cfg.Edge.URL != "" && origin == strings.TrimSuffix(s.Cfg.Edge.URL, "/") {
		return true
	}
	host := r.Host
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
		host = fh
	}
	return origin == "http://"+host || origin == "https://"+host
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	type health struct {
		Status          string `json:"status"`
		Version         string `json:"version"`
		Edge            string `json:"edge_mode"`
		Ledger          bool   `json:"ledger"`
		PlatformSupport string `json:"platform_support"`
	}
	h := health{Status: "ok", Version: s.Cfg.Version, Edge: s.Cfg.Edge.Mode, Ledger: s.L.Ping(r.Context()) == nil,
		PlatformSupport: string(platform.HostSupportTier())}
	if !h.Ledger {
		h.Status = "degraded"
	}
	if s.Upstream != "" {
		if err := executorPing(r.Context(), s.Upstream); err != nil {
			h.Status = "degraded"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(h)
}

func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if err := s.L.Ping(r.Context()); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "ledger недоступен")
		return
	}
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, "ready\n")
}

// mcpGetRejected — GET /mcp без потока: 401 JSON, не HTML (стабильный туннель, ADR-101).
func (s *Server) mcpGetRejected(w http.ResponseWriter, r *http.Request) {
	s.unauthorized(w, "нужен POST с Authorization: Bearer")
}

func (s *Server) mcpHandler(w http.ResponseWriter, r *http.Request) {
	if s.Upstream != "" {
		s.proxyMCP(w, r)
		return
	}
	ctx := r.Context()
	// 1. Ключ только из заголовка (AQ-MCP-004, IQD-KEY-002).
	token := bearer(r)
	if token == "" {
		if r.URL.Query().Get("api_key") != "" || r.URL.Query().Get("key") != "" {
			s.unauthorized(w, "ключ в query не принимается")
			return
		}
		s.unauthorized(w, "нет Authorization: Bearer")
		return
	}
	key, err := s.Verifier.Verify(ctx, token)
	switch {
	case errors.Is(err, auth.ErrRevoked):
		s.unauthorized(w, "ключ отозван")
		return
	case errors.Is(err, auth.ErrExpired):
		s.unauthorized(w, "ключ истёк")
		return
	case err != nil:
		s.unauthorized(w, "ключ не принят")
		return
	}
	if !s.allow(key.KeyID) {
		writeMCPError(w, mcp.NewErrorResponse(nil, &mcp.Error{Code: -32000, Message: mcp.CodeRateLimited}))
		return
	}
	// 2. Тело.
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil || len(body) > maxBodyBytes {
		writeMCPError(w, mcp.NewErrorResponse(nil, &mcp.Error{Code: mcp.CodeInvalidRequest, Message: "тело слишком велико"}))
		return
	}
	req, jerr := mcp.DecodeReq(body)
	if jerr != nil {
		writeMCPError(w, mcp.NewErrorResponse(nil, jerr))
		return
	}
	// 3. Заголовки Mcp-* обязаны совпадать с телом (IQD-MCP-004).
	if jerr := mcp.HeaderCheck(r.Header.Get("Mcp-Method"), r.Header.Get("Mcp-Name"), req); jerr != nil {
		writeMCPError(w, mcp.NewErrorResponse(req.ID, jerr))
		return
	}
	trace := ledger.NewTraceID()
	call := tools.Call{Trace: trace, Via: "mcp", Key: key}
	ctx = tools.WithCall(ctx, call)
	catalog := s.MCP
	var result any
	var isErr bool
	switch req.Method {
	case "initialize":
		result = catalog.Initialize(req.Params)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = catalog.ToolsList()
	case "resources/list":
		result = s.resourcesList()
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || p.Name == "" {
			writeMCPError(w, mcp.NewErrorResponse(req.ID, &mcp.Error{Code: mcp.CodeInvalidParams, Message: "нет name"}))
			return
		}
		name := p.Name
		tool, ok := catalog.Find(name)
		if !ok {
			writeMCPError(w, mcp.NewErrorResponse(req.ID, &mcp.Error{Code: mcp.CodeMethodNotFound, Message: "неизвестный инструмент " + name}))
			return
		}
		out, e := catalog.Call(ctx, tool, p.Arguments)
		if e != nil {
			_ = s.L.Audit(ctx, ledger.AuditEntry{ActorID: key.KeyID, ActorType: "agent_key", KeyRole: key.Role,
				Via: "mcp", ToolName: name, Result: "error:" + e.Message, TraceID: trace})
			writeMCPError(w, mcp.NewErrorResponse(req.ID, e))
			return
		}
		result, isErr = out, out["isError"] == true
		res := "ok"
		if isErr {
			res = "error"
		}
		// Аудит каждого вызова (IQD-AUD-001); секретов в записи нет.
		_ = s.L.Audit(ctx, ledger.AuditEntry{ActorID: key.KeyID, ActorType: "agent_key", KeyRole: key.Role,
			Via: "mcp", ToolName: name, Result: res, TraceID: trace})
	case "notifications/initialized", "notifications/cancelled":
		w.WriteHeader(http.StatusAccepted)
		return
	default:
		writeMCPError(w, mcp.NewErrorResponse(req.ID, &mcp.Error{Code: mcp.CodeMethodNotFound, Message: "метод не поддерживается"}))
		return
	}
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(mcp.Response{JSONRPC: "2.0", ID: req.ID, Result: result})
}

// adminProxy проксирует /api/* исполнителю, когда serve работает без собственной БД-мутации
// (в контейнерной раскладке у serve нет прав на ledger). Путь и метод сохраняются.
func (s *Server) adminProxy(mux *http.ServeMux) {
	if s.Upstream == "" {
		return
	}
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && !s.sameOrigin(r, o) {
			writeJSONError(w, http.StatusForbidden, "cross-origin запрос запрещён")
			return
		}
		body := http.MaxBytesReader(w, r.Body, 256<<10)
		req, err := http.NewRequestWithContext(r.Context(), r.Method, "http://executor"+r.URL.RequestURI(), body)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "executor недоступен")
			return
		}
		for _, h := range []string{"Authorization", "Cookie", "Content-Type", "Origin"} {
			if v := r.Header.Get(h); v != "" {
				req.Header.Set(h, v)
			}
		}
		// Исполнитель видит Host: executor; исходный Host передаём для проверки Origin.
		req.Header.Set("X-Forwarded-Host", r.Host)
		if requestIsHTTPS(r) {
			req.Header.Set("X-Forwarded-Proto", "https")
		} else {
			req.Header.Set("X-Forwarded-Proto", "http")
		}
		resp, err := endpointClient(s.Upstream).Do(req)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "executor недоступен")
			return
		}
		defer resp.Body.Close()
		for k, vs := range resp.Header {
			if k == "Set-Cookie" {
				w.Header()["Set-Cookie"] = append(w.Header()["Set-Cookie"], vs...)
				continue
			}
			w.Header()[k] = vs
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(resp.Body, 4<<20))
	})
}

// verifyAdminCookie — подписанная cookie сессии администратора (ворк 007 заменит на WebAuthn).
func (s *Server) verifyAdminCookie(v string) bool {
	if len(s.Pepper) == 0 {
		return false
	}
	ts, mac, ok := strings.Cut(v, ".")
	if !ok {
		return false
	}
	want := signSession(s.Pepper, ts)
	return hmac.Equal([]byte(mac), []byte(want))
}

func signSession(pepper []byte, ts string) string {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte("iqd-admin-session:"))
	m.Write([]byte(ts))
	return hex.EncodeToString(m.Sum(nil))
}

// newAdminCookie — cookie сессии дашборда: 12 часов, HttpOnly, SameSite=Strict.
// Secure выставляется по фактической схеме запроса (TLS или X-Forwarded-Proto: https):
// локальный вход по http://127.0.0.1 не должен требовать HTTPS, иначе браузер не сохранит
// cookie на loopback-стенде (ADR-114).
func newAdminCookie(pepper []byte, secure bool) *http.Cookie {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	return &http.Cookie{Name: adminSessionKey, Value: ts + "." + signSession(pepper, ts), Path: "/",
		HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 12 * 3600}
}

// requestIsHTTPS — запрос пришёл по HTTPS (напрямую или через доверенный прокси туннеля).
func requestIsHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

// proxyMCP передаёт запрос исполнителю без изменения заголовков: ключ проверяется там.
func (s *Server) proxyMCP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil || len(body) > maxBodyBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "тело слишком велико")
		return
	}
	client := endpointClient(s.Upstream)
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://executor/mcp", bytes.NewReader(body))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "executor недоступен")
		return
	}
	for _, h := range []string{"Authorization", "Mcp-Method", "Mcp-Name", "Mcp-Session-Id", "MCP-Protocol-Version", "Content-Type"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeJSONError(w, http.StatusBadGateway, "executor недоступен")
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, maxBodyBytes))
}

var (
	endpointMu    sync.Mutex
	endpointPools = map[string]*http.Client{}
)

// endpointClient — клиент к локальному endpoint исполнителя (unix-socket или named pipe)
// с общим пулом соединений.
func endpointClient(endpoint string) *http.Client {
	endpointMu.Lock()
	defer endpointMu.Unlock()
	if c, ok := endpointPools[endpoint]; ok {
		return c
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return platform.DialEndpoint(ctx, endpoint)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: 30 * time.Second,
	}
	c := &http.Client{Transport: tr, Timeout: 60 * time.Second}
	endpointPools[endpoint] = c
	return c
}

func (s *Server) resourcesList() any {
	return map[string]any{"resources": []map[string]any{
		{"uri": "iqd://docs/agent-protocol", "name": "agent-protocol", "mimeType": "text/markdown"},
		{"uri": "iqd://docs/deploy", "name": "deploy", "mimeType": "text/markdown"},
		{"uri": "iqd://docs/keys", "name": "keys", "mimeType": "text/markdown"},
		{"uri": "iqd://docs/migrations", "name": "migrations", "mimeType": "text/markdown"},
		{"uri": "iqd://docs/edge", "name": "edge", "mimeType": "text/markdown"},
	}}
}

func bearer(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(strings.ToLower(h), "bearer ") {
		return ""
	}
	return strings.TrimSpace(h[7:])
}

func (s *Server) unauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="iqd"`)
	writeJSONError(w, http.StatusUnauthorized, msg)
}

func (s *Server) allow(keyID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buckets == nil {
		s.buckets = map[string]*bucket{}
	}
	b, ok := s.buckets[keyID]
	if !ok || time.Since(b.start) > time.Minute {
		s.buckets[keyID] = &bucket{n: 1, start: time.Now()}
		return true
	}
	b.n++
	return b.n <= tokenBucket
}

func writeMCPError(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK) // JSON-RPC ошибки — 200; транспортные (401) — отдельно.
	w.Write(body)
}

func writeJSONError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	fmt.Fprintf(w, `{"ok":false,"error":%q}`+"\n", msg)
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		s.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "host", r.Host)
	})
}

// Serve запускает HTTP-сервер с graceful shutdown.
func (s *Server) Serve(ctx context.Context, addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return s.ServeListener(ctx, ln)
}

// ServeListener обслуживает готовый listener (unix-socket исполнителя или TCP).
func (s *Server) ServeListener(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// executorPing проверяет, что исполнитель отвечает (для /healthz).
func executorPing(ctx context.Context, endpoint string) error {
	reqCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://executor/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := endpointClient(endpoint).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("executor: статус %d", resp.StatusCode)
	}
	return nil
}
