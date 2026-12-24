package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"

	"github.com/aqplatform/iqdeploymcp/internal/edge"
	"github.com/aqplatform/iqdeploymcp/internal/grants"
	"github.com/aqplatform/iqdeploymcp/internal/ingress"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
	rt "github.com/aqplatform/iqdeploymcp/internal/runtime"
	"github.com/aqplatform/iqdeploymcp/internal/tools"
)

// dashboardRoutes — admin-API дашборда (ADR-116, IQD-DASH-001…012). Регистрируется только
// в исполнителе (RT != nil): у serve нет docker.sock, он проксирует /api/* исполнителю.
func (s *Server) dashboardRoutes(mux *http.ServeMux) {
	if s.RT == nil {
		return
	}
	mux.HandleFunc("GET /api/overview", s.wrapAdmin(s.apiOverview))
	mux.HandleFunc("GET /api/products", s.wrapAdmin(s.apiProducts))
	mux.HandleFunc("GET /api/products/{id}", s.wrapAdmin(s.apiProductDetail))
	mux.HandleFunc("POST /api/products/{id}/disable", s.wrapAdminMut(s.apiProductDisable))
	mux.HandleFunc("POST /api/products/{id}/enable", s.wrapAdminMut(s.apiProductEnable))
	mux.HandleFunc("POST /api/products/{id}/freeze", s.wrapAdminMut(s.apiProductFreeze))
	mux.HandleFunc("PUT /api/products/{id}/maintenance-page", s.wrapAdminMut(s.apiProductMaintenancePage))
	mux.HandleFunc("GET /api/operations", s.wrapAdmin(s.apiOperations))
	mux.HandleFunc("GET /api/operations/{id}", s.wrapAdmin(s.apiOperationDetail))
	mux.HandleFunc("POST /api/operations/{id}/resolve", s.wrapAdminMut(s.apiOperationResolve))
	mux.HandleFunc("GET /api/releases", s.wrapAdmin(s.apiReleases))
	mux.HandleFunc("POST /api/releases/validate", s.wrapAdminMut(s.apiReleasesValidate))
	mux.HandleFunc("POST /api/releases/register", s.wrapAdminMut(s.apiReleasesRegister))
	mux.HandleFunc("POST /api/images/resolve", s.wrapAdminMut(s.apiImagesResolve))
	mux.HandleFunc("POST /api/deploy", s.wrapAdminMut(s.apiDeploy))
	mux.HandleFunc("POST /api/rollback", s.wrapAdminMut(s.apiRollback))
	mux.HandleFunc("GET /api/logs", s.wrapAdmin(s.apiLogs))
	mux.HandleFunc("GET /api/secrets", s.wrapAdmin(s.apiSecretsList))
	mux.HandleFunc("POST /api/secrets", s.wrapAdminMut(s.apiSecretsSet))
	mux.HandleFunc("POST /api/secrets/revoke", s.wrapAdminMut(s.apiSecretsRevoke))
	mux.HandleFunc("GET /api/grants", s.wrapAdmin(s.apiGrantsList))
	mux.HandleFunc("POST /api/grants", s.wrapAdminMut(s.apiGrantsAdd))
	mux.HandleFunc("GET /api/edge", s.wrapAdmin(s.apiEdge))
	mux.HandleFunc("GET /api/system", s.wrapAdmin(s.apiSystem))
	mux.HandleFunc("GET /api/docs", s.wrapAdmin(s.apiDocsList))
	mux.HandleFunc("GET /api/docs/{slug}", s.wrapAdmin(s.apiDocsGet))
}

// wrapAdminMut — мутации дашборда: сессия + проверка Origin + JSON-тело (IQD-SEC-005, IQD-DASH-010).
func (s *Server) wrapAdminMut(next http.HandlerFunc) http.HandlerFunc {
	return s.wrapAdmin(func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" && !s.sameOrigin(r, o) {
			writeAPIError(w, http.StatusForbidden, "CROSS_ORIGIN", "cross-origin запрос запрещён")
			return
		}
		if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(strings.ToLower(ct), "application/json") {
			writeAPIError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "нужен Content-Type: application/json")
			return
		}
		next(w, r)
	})
}

// writeAPIError — ошибка admin-API: {ok:false, code, error}.
func writeAPIError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": code, "error": msg})
}

// decodeJSONBody читает JSON-тело ограниченного размера; пустое тело допустимо при allowEmpty.
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any, allowEmpty bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	err := json.NewDecoder(r.Body).Decode(v)
	if err == nil {
		return true
	}
	if allowEmpty && errors.Is(err, io.EOF) {
		return true
	}
	writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "некорректное тело запроса")
	return false
}

// --- Обзор и продукты ---

func (s *Server) apiOverview(w http.ResponseWriter, r *http.Request) {
	ov, err := s.RT.Overview(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось собрать обзор: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "counts": ov.Counts, "products": ov.Products,
		"active_operations": ov.ActiveOperations, "recent_audit": ov.RecentAudit, "node": s.nodeInfo(r.Context())})
}

func (s *Server) apiProducts(w http.ResponseWriter, r *http.Request) {
	items, err := s.RT.Products(r.Context())
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить продукты: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "products": items})
}

func (s *Server) apiProductDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d, err := s.RT.ProductDetail(r.Context(), id)
	if err != nil {
		if errors.Is(err, rt.ErrProductNotFound) {
			writeAPIError(w, http.StatusNotFound, "NOT_FOUND", "продукт не найден")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить продукт: "+err.Error())
		return
	}
	maintenance := map[string]any{"flag": d.Maintenance.Flag, "custom": d.Maintenance.Custom,
		"page": d.Maintenance.Page, "editable": len(d.Domains) > 0}
	writeJSON(w, map[string]any{"ok": true, "product": d.Product, "containers": d.Containers,
		"db": d.DB, "releases": d.Releases, "operations": d.Operations,
		"maintenance": maintenance, "domains": d.Domains})
}

func (s *Server) apiProductDisable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	at, err := s.RT.DisableProduct(r.Context(), id)
	if err != nil {
		s.writeRuntimeError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "state": rt.StateDisabled, "changed_at": at})
}

func (s *Server) apiProductEnable(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	healthy, err := s.RT.EnableProduct(r.Context(), id)
	if err != nil {
		// Ошибки предусловий — HTTP-ошибка; сбой запуска/health — честный ответ healthy:false.
		if errors.Is(err, rt.ErrProductNotFound) || errors.Is(err, rt.ErrOperationInProgress) {
			s.writeRuntimeError(w, err)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "state": "enabled", "healthy": false, "error": err.Error()})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "state": "enabled", "healthy": healthy})
}

func (s *Server) apiProductFreeze(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Frozen bool `json:"frozen"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if err := s.RT.SetFreeze(r.Context(), id, in.Frozen); err != nil {
		s.writeRuntimeError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "frozen": in.Frozen})
}

func (s *Server) apiProductMaintenancePage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		HTML string `json:"html"`
	}
	if !decodeJSONBody(w, r, &in, true) {
		return
	}
	if len(in.HTML) > 64<<10 {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "PAGE_TOO_LARGE", "страница больше 64 КБ")
		return
	}
	clean, err := s.RT.SetMaintenancePage(r.Context(), id, in.HTML)
	if err != nil {
		s.writeRuntimeError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "html": clean, "custom": strings.TrimSpace(clean) != ""})
}

// --- Операции и релизы ---

func (s *Server) apiOperations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	ops, err := s.RT.Operations(r.Context(), q.Get("status"), q.Get("product"), limit)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить операции: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "operations": ops})
}

func (s *Server) apiOperationDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	op, err := s.RT.GetOperation(r.Context(), id)
	if err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "NOT_FOUND", "операция не найдена")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить операцию: "+err.Error())
		return
	}
	journal, _ := s.RT.JournalOf(r.Context(), id)
	if journal == nil {
		journal = []rt.JournalEntry{}
	}
	writeJSON(w, map[string]any{"ok": true, "operation": op, "journal": journal})
}

func (s *Server) apiOperationResolve(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Note string `json:"note"`
	}
	if !decodeJSONBody(w, r, &in, true) {
		return
	}
	if err := s.RT.ResolveOperation(r.Context(), id, strings.TrimSpace(in.Note)); err != nil {
		if strings.Contains(err.Error(), "не в статусе NEEDS_HUMAN") {
			writeAPIError(w, http.StatusConflict, "INVALID_STATE", err.Error())
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "operation_id": id, "status": "RESOLVED"})
}

func (s *Server) apiReleases(w http.ResponseWriter, r *http.Request) {
	items, err := s.RT.ListReleases(r.Context(), r.URL.Query().Get("product"))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить релизы: "+err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "releases": items})
}

func (s *Server) apiImagesResolve(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ref string `json:"ref"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	info, err := s.RT.ResolveImage(r.Context(), in.Ref)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "IMAGE_RESOLVE_FAILED", err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "ref": info.Ref, "image": info.Image, "digest": info.Digest,
		"size_bytes": info.SizeBytes, "architecture": info.Arch, "os": info.OS, "platform": info.Platform})
}

func (s *Server) apiReleasesValidate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Manifest json.RawMessage `json:"manifest"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if len(in.Manifest) == 0 {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "нужен объект manifest")
		return
	}
	m, issues := s.RT.ValidateManifest(r.Context(), in.Manifest)
	if issues == nil {
		issues = []rt.ManifestIssue{}
	}
	valid := len(issues) == 0
	resp := map[string]any{"ok": true, "valid": valid, "errors": issues, "manifest": m}
	if valid {
		if h, herr := manifest.Hash(m); herr == nil {
			resp["manifest_hash"] = h
		}
	}
	writeJSON(w, resp)
}

func (s *Server) apiReleasesRegister(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Manifest json.RawMessage `json:"manifest"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if len(in.Manifest) == 0 {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "нужен объект manifest")
		return
	}
	res, issues, err := s.RT.RegisterRelease(r.Context(), in.Manifest, "dashboard")
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось зарегистрировать релиз: "+err.Error())
		return
	}
	if len(issues) > 0 {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusUnprocessableEntity)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "code": issues[0].Code,
			"error": issues[0].Reason, "errors": issues})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "release_id": res.ReleaseID, "version": res.Version,
		"manifest_hash": res.ManifestHash, "product_id": res.ProductID,
		"already_registered": res.AlreadyRegistered, "product_created": res.ProductCreated})
}

func (s *Server) apiDeploy(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID      string `json:"product_id"`
		ReleaseID      string `json:"release_id"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	res, _, err := s.RT.DashboardDeploy(r.Context(), in.ProductID, in.ReleaseID, in.IdempotencyKey)
	if err != nil {
		code, status := rt.DeployErrorCode(err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		body := map[string]any{"ok": false, "code": code, "error": err.Error()}
		if res.OperationID != "" {
			body["operation_id"] = res.OperationID
			body["status"] = res.Status
		}
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "operation_id": res.OperationID, "status": res.Status,
		"product_id": in.ProductID, "release_id": in.ReleaseID})
}

func (s *Server) apiRollback(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID      string `json:"product_id"`
		ReleaseID      string `json:"release_id"`
		IdempotencyKey string `json:"idempotency_key"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	res, target, err := s.RT.DashboardRollback(r.Context(), in.ProductID, in.ReleaseID, in.IdempotencyKey)
	if err != nil {
		code, status := rt.DeployErrorCode(err)
		if code == "INTERNAL" {
			code = "ROLLBACK_INCOMPATIBLE"
		}
		writeAPIError(w, status, code, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "operation_id": res.OperationID, "status": res.Status,
		"product_id": in.ProductID, "target_release_id": target})
}

// --- Логи, секреты, гранты ---

func (s *Server) apiLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	product := q.Get("product")
	if product == "" {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "нужен параметр product")
		return
	}
	env := q.Get("env")
	if env == "" {
		env = "production"
	}
	tail, _ := strconv.Atoi(q.Get("tail"))
	if tail <= 0 {
		tail = 200
	}
	if tail > 500 {
		tail = 500
	}
	text, err := s.RT.Logs(r.Context(), product, env, tail)
	if err != nil {
		writeAPIError(w, http.StatusNotFound, "LOGS_UNAVAILABLE", err.Error())
		return
	}
	text = strings.TrimRight(text, "\n")
	lines := []string{}
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	writeJSON(w, map[string]any{"ok": true, "untrusted": true, "lines": lines})
}

func (s *Server) apiSecretsList(w http.ResponseWriter, r *http.Request) {
	product := strings.TrimSpace(r.URL.Query().Get("product"))
	if s.Sec == nil {
		writeJSON(w, map[string]any{"ok": true, "secrets": []any{}, "values_returned": false})
		return
	}
	list, err := s.Sec.List(r.Context(), product)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить секреты")
		return
	}
	type secretGroup struct {
		Ref           string           `json:"ref"`
		LatestVersion int              `json:"latest_version"`
		Versions      []map[string]any `json:"versions"`
	}
	byRef := map[string]*secretGroup{}
	order := []string{}
	for _, v := range list {
		g, ok := byRef[v.Ref]
		if !ok {
			g = &secretGroup{Ref: v.Ref, Versions: []map[string]any{}}
			byRef[v.Ref] = g
			order = append(order, v.Ref)
		}
		g.Versions = append(g.Versions, map[string]any{"version": v.Version, "created_at": v.CreatedAt, "revoked": v.Revoked})
		if !v.Revoked && v.Version > g.LatestVersion {
			g.LatestVersion = v.Version
		}
	}
	sort.Strings(order)
	out := make([]*secretGroup, 0, len(order))
	for _, ref := range order {
		out = append(out, byRef[ref])
	}
	writeJSON(w, map[string]any{"ok": true, "secrets": out, "values_returned": false})
}

func (s *Server) apiSecretsSet(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ref   string `json:"ref"`
		Value string `json:"value"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if s.Sec == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SECRETS_UNAVAILABLE", "хранилище секретов не подключено")
		return
	}
	ref := strings.TrimSpace(in.Ref)
	product, _, ok := strings.Cut(ref, "/")
	if !ok || product == "" || in.Value == "" {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "нужны ref вида <product>/<name> и непустое value")
		return
	}
	ver, err := s.Sec.Set(r.Context(), ref, in.Value)
	if err != nil {
		writeAPIError(w, http.StatusBadRequest, "SECRET_INVALID", err.Error())
		return
	}
	s.auditAdmin(r, "set_secret", ref, "ok")
	writeJSON(w, map[string]any{"ok": true, "ref": ref, "version": ver, "value_returned": false})
}

func (s *Server) apiSecretsRevoke(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Ref     string `json:"ref"`
		Version int    `json:"version"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if s.Sec == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SECRETS_UNAVAILABLE", "хранилище секретов не подключено")
		return
	}
	if in.Ref == "" || in.Version < 1 {
		writeAPIError(w, http.StatusBadRequest, "BAD_REQUEST", "нужны ref и version")
		return
	}
	if err := s.Sec.Revoke(r.Context(), in.Ref, in.Version); err != nil {
		if errors.Is(err, ledger.ErrNotFound) {
			writeAPIError(w, http.StatusNotFound, "NOT_FOUND", "версия секрета не найдена")
			return
		}
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось отозвать версию")
		return
	}
	s.auditAdmin(r, "revoke_secret_version", in.Ref, "ok")
	writeJSON(w, map[string]any{"ok": true, "ref": in.Ref, "version": in.Version, "revoked": true})
}

func (s *Server) apiGrantsList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	list, err := grants.List(r.Context(), s.L, q.Get("product"), q.Get("kind"))
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", "не удалось получить гранты: "+err.Error())
		return
	}
	if list == nil {
		list = []grants.Grant{}
	}
	writeJSON(w, map[string]any{"ok": true, "grants": list})
}

func (s *Server) apiGrantsAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ProductID string `json:"product_id"`
		Kind      string `json:"kind"`
		Value     string `json:"value"`
	}
	if !decodeJSONBody(w, r, &in, false) {
		return
	}
	if err := grants.Add(r.Context(), s.L, in.ProductID, in.Kind, in.Value, "dashboard"); err != nil {
		writeAPIError(w, http.StatusBadRequest, "GRANT_INVALID", err.Error())
		return
	}
	s.auditAdmin(r, "grant_add", in.ProductID, "ok")
	writeJSON(w, map[string]any{"ok": true, "product_id": in.ProductID, "kind": in.Kind, "value": in.Value})
}

// --- Edge, система, документация ---

func (s *Server) apiEdge(w http.ResponseWriter, r *http.Request) {
	st := edge.LoadStatus(r.Context(), s.L)
	mode := st.Mode
	if mode == "" {
		mode = s.Cfg.Edge.Mode
	}
	url := st.URL
	if url == "" {
		url = s.Cfg.Edge.URL
	}
	host := st.Host
	if host == "" {
		host = s.Cfg.Edge.Host
	}
	caddy := map[string]any{"enabled": false, "container": ingress.CaddyContainerName}
	if s.RT != nil && s.RT.D != nil {
		if cs, err := ingress.NewManager(s.RT.D, s.L, s.Cfg.DataDir).Status(r.Context()); err == nil {
			for _, k := range []string{"enabled", "running", "sites", "image", "listen"} {
				if v, ok := cs[k]; ok {
					caddy[k] = v
				}
			}
		}
	}
	writeJSON(w, map[string]any{"ok": true, "mode": mode, "url": url, "host": host,
		"reachable": st.Reachable, "checked_at": st.CheckedAt, "caddy": caddy})
}

func (s *Server) apiSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ledgerOK := s.L.Ping(ctx) == nil
	edgeInfo := s.edgeInfo(ctx)
	docker := map[string]any{"ok": false, "version": "", "containers": 0, "running": 0}
	if s.RT != nil && s.RT.D != nil {
		if info, err := s.RT.D.Info(ctx); err == nil {
			docker = map[string]any{"ok": true, "version": info.ServerVersion,
				"containers": info.Containers, "running": info.Running}
		} else if v, verr := s.RT.D.Version(ctx); verr == nil {
			docker = map[string]any{"ok": true, "version": v, "containers": 0, "running": 0}
		}
	}
	status := "ok"
	if !ledgerOK || docker["ok"] != true {
		status = "degraded"
	}
	var ledgerSize int64
	if fi, err := os.Stat(filepath.Join(s.Cfg.DataDir, "ledger.sqlite")); err == nil {
		ledgerSize = fi.Size()
	}
	pct, free := platform.DiskUsage(s.Cfg.DataDir)
	healthz := map[string]any{"status": status, "version": s.Cfg.Version, "edge_mode": edgeInfo["mode"],
		"ledger": ledgerOK, "platform_support": string(platform.HostSupportTier())}
	writeJSON(w, map[string]any{"ok": true, "healthz": healthz, "platform": s.platformInfo(),
		"data_dir": s.Cfg.DataDir, "ledger_size_bytes": ledgerSize,
		"disk":   map[string]any{"percent": pct, "free_bytes": free},
		"docker": docker, "edge": edgeInfo, "version": s.Cfg.Version})
}

func (s *Server) apiDocsList(w http.ResponseWriter, r *http.Request) {
	all := s.docs()
	metas := tools.DocList()
	out := make([]map[string]any, 0, len(metas))
	seen := map[string]bool{}
	for _, m := range metas {
		body, ok := all[m.Slug]
		if !ok {
			continue
		}
		seen[m.Slug] = true
		out = append(out, map[string]any{"slug": m.Slug, "title": m.Title, "group": m.Group, "bytes": len(body)})
	}
	// Документы без карточки метаданных не теряются.
	extra := make([]string, 0)
	for slug := range all {
		if !seen[slug] {
			extra = append(extra, slug)
		}
	}
	sort.Strings(extra)
	for _, slug := range extra {
		out = append(out, map[string]any{"slug": slug, "title": slug, "group": "Прочее", "bytes": len(all[slug])})
	}
	writeJSON(w, map[string]any{"ok": true, "docs": out})
}

func (s *Server) apiDocsGet(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	body, ok := s.docs()[slug]
	if !ok {
		writeAPIError(w, http.StatusNotFound, "NOT_FOUND", "документ не найден")
		return
	}
	title, group := slug, "Прочее"
	for _, m := range tools.DocList() {
		if m.Slug == slug {
			title, group = m.Title, m.Group
			break
		}
	}
	writeJSON(w, map[string]any{"ok": true, "slug": slug, "title": title, "group": group, "body": body})
}

// --- Общие помощники ---

func (s *Server) docs() map[string]string {
	if s.Docs != nil {
		return s.Docs
	}
	return tools.Docs()
}

func (s *Server) platformInfo() map[string]any {
	return map[string]any{
		"os":                 goruntime.GOOS,
		"arch":               goruntime.GOARCH,
		"support":            string(platform.HostSupportTier()),
		"windows_build":      platform.WindowsBuild(),
		"host_network":       platform.SupportsHostNetwork(),
		"executor_transport": platform.ExecutorTransport(),
	}
}

func (s *Server) edgeInfo(ctx context.Context) map[string]any {
	st := edge.LoadStatus(ctx, s.L)
	mode := st.Mode
	if mode == "" {
		mode = s.Cfg.Edge.Mode
	}
	url := st.URL
	if url == "" {
		url = s.Cfg.Edge.URL
	}
	host := st.Host
	if host == "" {
		host = s.Cfg.Edge.Host
	}
	return map[string]any{"mode": mode, "url": url, "host": host,
		"reachable": st.Reachable, "checked_at": st.CheckedAt}
}

// nodeInfo — полоса «Здоровье узла» для обзора (IQD-DASH-002).
func (s *Server) nodeInfo(ctx context.Context) map[string]any {
	node := map[string]any{"executor_ok": true, "version": s.Cfg.Version}
	dockerOK := false
	dver := ""
	if s.RT != nil && s.RT.D != nil {
		if info, err := s.RT.D.Info(ctx); err == nil {
			dockerOK = true
			dver = info.ServerVersion
		} else if v, verr := s.RT.D.Version(ctx); verr == nil {
			dockerOK = true
			dver = v
		}
	}
	node["docker_ok"] = dockerOK
	node["docker_version"] = dver
	node["edge"] = s.edgeInfo(ctx)
	pct, free := platform.DiskUsage(s.Cfg.DataDir)
	node["disk"] = map[string]any{"percent": pct, "free_bytes": free}
	node["platform"] = s.platformInfo()
	return node
}

// writeRuntimeError переводит ошибки runtime в HTTP-статус и код.
func (s *Server) writeRuntimeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rt.ErrProductNotFound):
		writeAPIError(w, http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, rt.ErrOperationInProgress):
		writeAPIError(w, http.StatusConflict, "OPERATION_IN_PROGRESS", err.Error())
	case errors.Is(err, rt.ErrFrozen):
		writeAPIError(w, http.StatusConflict, "FROZEN", err.Error())
	case errors.Is(err, rt.ErrGrantRequired):
		writeAPIError(w, http.StatusConflict, "GRANT_REQUIRED", err.Error())
	default:
		writeAPIError(w, http.StatusInternalServerError, "INTERNAL", err.Error())
	}
}
