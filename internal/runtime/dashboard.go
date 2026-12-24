package runtime

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ingress"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// Состояния продукта для дашборда (ADR-115/116, IQD-DASH-003/004/005).
const (
	StateActive   = "active"
	StateDisabled = "disabled"
	StateFrozen   = "frozen"
	StateDegraded = "degraded"
	StateFailed   = "failed"
)

const (
	productStateKind = "product_state" // edge_state.kind
	productEnv       = "production"
	statsTTL         = 2 * time.Second
)

// statsEntry — запись кэша статистики контейнера.
type statsEntry struct {
	st docker.Stats
	at time.Time
}

// ContainerInfo — контейнер продукта с метриками (для карточки продукта).
type ContainerInfo struct {
	Name          string  `json:"name"`
	Role          string  `json:"role"`
	Slot          string  `json:"slot"`
	Image         string  `json:"image"`
	Version       string  `json:"version,omitempty"`
	Status        string  `json:"status"`
	Running       bool    `json:"running"`
	Health        string  `json:"health"` // healthy | unhealthy | starting | none | ""
	Restarts      int     `json:"restarts"`
	StartedAt     string  `json:"started_at,omitempty"`
	UptimeSeconds int64   `json:"uptime_seconds"`
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryBytes   int64   `json:"memory_bytes"`
	MemoryLimit   int64   `json:"memory_limit"`
}

// ContainerCounts — сводка по контейнерам продукта.
type ContainerCounts struct {
	Total   int `json:"total"`
	Running int `json:"running"`
}

// ProductSummary — строка списка продуктов.
type ProductSummary struct {
	ProductID     string          `json:"product_id"`
	State         string          `json:"state"`
	Profile       string          `json:"profile"`
	DeployPolicy  string          `json:"deploy_policy"`
	Frozen        bool            `json:"frozen"`
	ActiveRelease string          `json:"active_release"`
	Version       string          `json:"version"`
	Slot          string          `json:"slot"`
	Domain        string          `json:"domain"`
	Containers    ContainerCounts `json:"containers"`
	CPUPercent    float64         `json:"cpu_percent"`
	MemoryBytes   int64           `json:"memory_bytes"`
	DisabledAt    string          `json:"disabled_at,omitempty"`
	UpdatedAt     string          `json:"updated_at,omitempty"`
	LastOperation *Operation      `json:"last_operation,omitempty"`
}

// ReleaseInfo — релиз продукта (для вкладки «Релизы»).
type ReleaseInfo struct {
	ReleaseID     string `json:"release_id"`
	Version       string `json:"version"`
	Digest        string `json:"image_digest"`
	CreatedAt     string `json:"created_at"`
	Active        bool   `json:"active"`
	SchemaVersion int    `json:"schema_version,omitempty"`
}

// MaintenanceInfo — состояние страницы-заглушки продукта.
type MaintenanceInfo struct {
	Flag   bool   `json:"flag"`   // флаг выключения/техработ стоит
	Custom bool   `json:"custom"` // задана владельческая страница
	Page   string `json:"page,omitempty"`
}

// ProductDetail — карточка продукта целиком.
type ProductDetail struct {
	Product     ProductSummary  `json:"product"`
	Containers  []ContainerInfo `json:"containers"`
	DB          map[string]any  `json:"db,omitempty"`
	Releases    []ReleaseInfo   `json:"releases"`
	Operations  []Operation     `json:"operations"`
	Maintenance MaintenanceInfo `json:"maintenance"`
	Domains     []string        `json:"domains"`
}

// Overview — сводка узла для главного экрана.
type Overview struct {
	Counts           map[string]int   `json:"counts"`
	Products         []ProductSummary `json:"products"`
	ActiveOperations []Operation      `json:"active_operations"`
	RecentAudit      []map[string]any `json:"recent_audit"`
}

// deriveState — чистая функция состояния продукта (приоритет фиксируется тестом):
// disabled → frozen → failed (нет активного релиза) → degraded (контейнеры/последняя
// операция) → active (ADR-115/116, IQD-DASH-003).
func deriveState(disabled, frozen bool, activeRelease string, containers []ContainerInfo, lastOpStatus string) string {
	if disabled {
		return StateDisabled
	}
	if frozen {
		return StateFrozen
	}
	if activeRelease == "" {
		return StateFailed
	}
	appTotal, appRunning, unhealthy := 0, 0, false
	for _, c := range containers {
		if c.Role == "db" || c.Role == "initvol" || c.Role == "page" {
			continue
		}
		appTotal++
		if c.Running {
			appRunning++
		}
		if c.Health == "unhealthy" {
			unhealthy = true
		}
	}
	if appTotal == 0 || appRunning < appTotal || unhealthy {
		return StateDegraded
	}
	if lastOpStatus == "FAILED_SAFE" || lastOpStatus == "NEEDS_HUMAN" {
		return StateDegraded
	}
	return StateActive
}

// requireProduct проверяет существование продукта.
func (e *Engine) requireProduct(ctx context.Context, product string) error {
	var n int
	if err := e.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id=?`, product).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrProductNotFound
	}
	return nil
}

// ensureNoActiveOperation запрещает ручные действия, пока идёт операция продукта.
func (e *Engine) ensureNoActiveOperation(ctx context.Context, product, env string) error {
	var active string
	err := e.L.DB().QueryRowContext(ctx, `SELECT operation_id FROM operations
		WHERE product_id=? AND environment=? AND status IN ('QUEUED','RUNNING','NEEDS_HUMAN') LIMIT 1`,
		product, env).Scan(&active)
	if err == nil {
		return fmt.Errorf("%w: %s", ErrOperationInProgress, active)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// productStateRow читает состояние продукта из edge_state (kind='product_state').
func (e *Engine) productStateRow(ctx context.Context, product, env string) (string, string, bool) {
	var v, at string
	err := e.L.DB().QueryRowContext(ctx, `SELECT value,updated_at FROM edge_state WHERE kind=? AND key=?`,
		productStateKind, slotKey(product, env)).Scan(&v, &at)
	if err != nil {
		return "", "", false
	}
	return v, at, true
}

// productDisabled — продукт выключен владельцем.
func (e *Engine) productDisabled(ctx context.Context, product, env string) bool {
	v, _, ok := e.productStateRow(ctx, product, env)
	return ok && v == StateDisabled
}

// setProductState пишет состояние продукта в edge_state (без изменения схемы ledger).
func (e *Engine) setProductState(ctx context.Context, product, env, value, at string) error {
	_, err := e.L.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES(?,?,?,?)
		ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		productStateKind, slotKey(product, env), value, at)
	return err
}

// cachedStats возвращает статистику контейнера с кэшем 2 с; ошибка Docker → нули («нет данных»).
func (e *Engine) cachedStats(ctx context.Context, id string) docker.Stats {
	e.statsMu.Lock()
	if e.statsCache == nil {
		e.statsCache = map[string]statsEntry{}
	}
	if en, ok := e.statsCache[id]; ok && time.Since(en.at) < statsTTL {
		e.statsMu.Unlock()
		return en.st
	}
	e.statsMu.Unlock()
	st, err := e.D.Stats(ctx, id)
	if err != nil {
		return docker.Stats{}
	}
	e.statsMu.Lock()
	e.statsCache[id] = statsEntry{st: st, at: time.Now()}
	e.statsMu.Unlock()
	return st
}

// containerInfos собирает подробности по контейнерам продукта (Inspect + Stats с кэшем).
func (e *Engine) containerInfos(ctx context.Context, product string) ([]ContainerInfo, error) {
	list, err := e.D.List(ctx, map[string]string{"iqd.product": product})
	if err != nil {
		return nil, err
	}
	out := make([]ContainerInfo, 0, len(list))
	for _, c := range list {
		ct, ierr := e.D.Inspect(ctx, c.ID)
		if ierr != nil {
			if docker.IsNotFound(ierr) {
				continue
			}
			return nil, ierr
		}
		info := ContainerInfo{
			Name:      strings.TrimPrefix(ct.Name, "/"),
			Role:      ct.Config.Labels["iqd.role"],
			Slot:      ct.Config.Labels["iqd.slot"],
			Version:   ct.Config.Labels["iqd.version"],
			Image:     ct.Config.Image,
			Status:    ct.State.Status,
			Running:   ct.State.Running,
			Health:    "none",
			Restarts:  ct.State.RestartCount,
			StartedAt: ct.State.StartedAt,
		}
		if ct.State.Health != nil && ct.State.Health.Status != "" {
			info.Health = ct.State.Health.Status
		}
		if ct.State.Running {
			if t, perr := time.Parse(time.RFC3339Nano, ct.State.StartedAt); perr == nil {
				info.UptimeSeconds = int64(time.Since(t).Seconds())
				if info.UptimeSeconds < 0 {
					info.UptimeSeconds = 0
				}
			}
			st := e.cachedStats(ctx, ct.ID)
			info.CPUPercent = round1(st.CPUPercent)
			info.MemoryBytes = st.MemoryUsage
			info.MemoryLimit = st.MemoryLimit
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

// latestOperation — последняя операция продукта (или nil).
func (e *Engine) latestOperation(ctx context.Context, product, env string) *Operation {
	op, err := e.scanOperation(e.L.DB().QueryRowContext(ctx, `SELECT operation_id,product_id,environment,kind,status,
		coalesce(step,''),error_json,started_at,updated_at FROM operations
		WHERE product_id=? AND environment=? ORDER BY updated_at DESC LIMIT 1`, product, env))
	if err != nil {
		return nil
	}
	return &op
}

func (e *Engine) scanOperation(row *sql.Row) (Operation, error) {
	var op Operation
	var errJSON []byte
	err := row.Scan(&op.ID, &op.Product, &op.Env, &op.Kind, &op.Status, &op.Step, &errJSON, &op.StartedAt, &op.UpdatedAt)
	if err != nil {
		return op, err
	}
	if len(errJSON) > 0 {
		op.Error = errJSON
	}
	return op, nil
}

// productSummaries собирает список продуктов с состоянием и метриками.
func (e *Engine) productSummaries(ctx context.Context) ([]ProductSummary, error) {
	rows, err := e.L.DB().QueryContext(ctx, `SELECT p.product_id,p.profile,p.deploy_policy,p.frozen,
		coalesce(p.active_release_id,''),coalesce(r.version,''),coalesce(env.domain,'')
		FROM products p
		LEFT JOIN releases r ON r.release_id=p.active_release_id
		LEFT JOIN environments env ON env.product_id=p.product_id AND env.environment='production'
		ORDER BY p.product_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		product, profile, policy, release, version, domain string
		frozen                                             int
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.product, &r.profile, &r.policy, &r.frozen, &r.release, &r.version, &r.domain); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]ProductSummary, 0, len(list))
	for _, r := range list {
		sum := ProductSummary{
			ProductID: r.product, Profile: r.profile, DeployPolicy: r.policy, Frozen: r.frozen == 1,
			ActiveRelease: r.release, Version: r.version, Domain: r.domain,
		}
		stateVal, stateAt, hasState := e.productStateRow(ctx, r.product, productEnv)
		disabled := hasState && stateVal == StateDisabled
		if disabled {
			sum.DisabledAt = stateAt
		}
		_ = e.L.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='active_slot' AND key=?`,
			slotKey(r.product, productEnv)).Scan(&sum.Slot)
		containers, cerr := e.containerInfos(ctx, r.product)
		lastOp := e.latestOperation(ctx, r.product, productEnv)
		lastStatus := ""
		if lastOp != nil {
			lastStatus = lastOp.Status
			sum.LastOperation = lastOp
			sum.UpdatedAt = lastOp.UpdatedAt
		}
		if hasState && stateAt > sum.UpdatedAt {
			sum.UpdatedAt = stateAt
		}
		sum.Containers = ContainerCounts{Total: len(containers)}
		for _, c := range containers {
			if c.Running {
				sum.Containers.Running++
			}
			sum.CPUPercent = round1(sum.CPUPercent + c.CPUPercent)
			sum.MemoryBytes += c.MemoryBytes
		}
		if cerr != nil {
			// Docker недоступен: состояние честно деградирует, если продукт должен работать.
			sum.State = deriveState(disabled, sum.Frozen, r.release, nil, lastStatus)
		} else {
			sum.State = deriveState(disabled, sum.Frozen, r.release, containers, lastStatus)
		}
		out = append(out, sum)
	}
	return out, nil
}

// Products — список продуктов для дашборда.
func (e *Engine) Products(ctx context.Context) ([]ProductSummary, error) {
	return e.productSummaries(ctx)
}

// Overview собирает сводку узла: счётчики, продукты, активные операции, последние события.
func (e *Engine) Overview(ctx context.Context) (Overview, error) {
	products, err := e.productSummaries(ctx)
	if err != nil {
		return Overview{}, err
	}
	counts := map[string]int{"total": len(products), "active": 0, "disabled": 0, "degraded": 0, "frozen": 0, "failed": 0}
	for _, p := range products {
		counts[p.State]++
	}
	ops, err := e.Operations(ctx, "", "", 0)
	if err != nil {
		return Overview{}, err
	}
	active := []Operation{}
	for _, op := range ops {
		if op.Status == "QUEUED" || op.Status == "RUNNING" || op.Status == "NEEDS_HUMAN" {
			active = append(active, op)
		}
	}
	audit, _ := e.RecentAudit(ctx, 10)
	return Overview{Counts: counts, Products: products, ActiveOperations: active, RecentAudit: audit}, nil
}

// RecentAudit — последние записи аудита (для обзора).
func (e *Engine) RecentAudit(ctx context.Context, limit int) ([]map[string]any, error) {
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	rows, err := e.L.DB().QueryContext(ctx, `SELECT seq,actor_id,actor_type,coalesce(key_role,''),via,tool_name,
		coalesce(target,''),coalesce(release_version,''),result,timestamp FROM audit_log ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var seq int
		var actor, actorType, role, via, tool, target, rel, result, ts string
		if err := rows.Scan(&seq, &actor, &actorType, &role, &via, &tool, &target, &rel, &result, &ts); err != nil {
			continue
		}
		out = append(out, map[string]any{"seq": seq, "actor_id": actor, "actor_type": actorType, "key_role": role,
			"via": via, "tool_name": tool, "target": target, "release_version": rel, "result": result, "timestamp": ts})
	}
	return out, rows.Err()
}

// ProductDetail — карточка продукта: контейнеры, БД, релизы, операции, заглушка, домены.
func (e *Engine) ProductDetail(ctx context.Context, product string) (ProductDetail, error) {
	if err := e.requireProduct(ctx, product); err != nil {
		return ProductDetail{}, err
	}
	products, err := e.productSummaries(ctx)
	if err != nil {
		return ProductDetail{}, err
	}
	var detail ProductDetail
	found := false
	for _, p := range products {
		if p.ProductID == product {
			detail.Product = p
			found = true
			break
		}
	}
	if !found {
		return ProductDetail{}, ErrProductNotFound
	}
	containers, cerr := e.containerInfos(ctx, product)
	if cerr != nil {
		containers = []ContainerInfo{}
	}
	if containers == nil {
		containers = []ContainerInfo{}
	}
	detail.Containers = containers
	detail.Releases, _ = e.ListReleases(ctx, product)
	ops, _ := e.Operations(ctx, "", product, 10)
	if ops == nil {
		ops = []Operation{}
	}
	detail.Operations = ops
	mgr := ingress.NewManager(e.D, e.L, e.DataDir)
	custom, hasCustom := mgr.CustomPage(product)
	detail.Maintenance = MaintenanceInfo{Flag: mgr.HasFlag(product), Custom: hasCustom, Page: custom}
	detail.Domains = []string{}
	// Детали активного релиза: домены, БД, версия схемы.
	if detail.Product.ActiveRelease != "" {
		if rel, rerr := e.LoadRelease(ctx, detail.Product.ActiveRelease); rerr == nil {
			detail.Domains = append(detail.Domains, rel.Manifest.Network.Domains...)
			if rel.Manifest.DB != nil {
				db := map[string]any{"mode": rel.Manifest.DB.Mode, "engine": rel.Manifest.DB.Engine}
				var sv int
				_ = e.L.DB().QueryRowContext(ctx, `SELECT coalesce(schema_version,0) FROM releases WHERE release_id=?`,
					rel.ID).Scan(&sv)
				if sv > 0 {
					db["schema_version"] = sv
				}
				detail.DB = db
			}
		}
	}
	return detail, nil
}

// ListReleases — релизы продукта (или все, если product пуст).
func (e *Engine) ListReleases(ctx context.Context, product string) ([]ReleaseInfo, error) {
	q := `SELECT r.release_id,r.product_id,r.version,r.image_digest,r.created_at,coalesce(r.schema_version,0),
		coalesce(p.active_release_id,'')
		FROM releases r JOIN products p ON p.product_id=r.product_id`
	args := []any{}
	if product != "" {
		q += ` WHERE r.product_id=?`
		args = append(args, product)
	}
	q += ` ORDER BY r.created_at DESC LIMIT 200`
	rows, err := e.L.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseInfo{}
	for rows.Next() {
		var r ReleaseInfo
		var pid, active string
		if err := rows.Scan(&r.ReleaseID, &pid, &r.Version, &r.Digest, &r.CreatedAt, &r.SchemaVersion, &active); err != nil {
			continue
		}
		r.Active = r.ReleaseID == active
		out = append(out, r)
	}
	return out, rows.Err()
}

// Operations — список операций с фильтрами (status, product) и лимитом.
func (e *Engine) Operations(ctx context.Context, status, product string, limit int) ([]Operation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := `SELECT operation_id,product_id,environment,kind,status,coalesce(step,''),error_json,started_at,updated_at
		FROM operations WHERE 1=1`
	args := []any{}
	if status != "" && status != "all" {
		if status == "active" {
			q += ` AND status IN ('QUEUED','RUNNING','NEEDS_HUMAN')`
		} else {
			q += ` AND status=?`
			args = append(args, status)
		}
	}
	if product != "" {
		q += ` AND product_id=?`
		args = append(args, product)
	}
	q += ` ORDER BY updated_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := e.L.DB().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Operation{}
	for rows.Next() {
		var op Operation
		var errJSON []byte
		if err := rows.Scan(&op.ID, &op.Product, &op.Env, &op.Kind, &op.Status, &op.Step, &errJSON, &op.StartedAt, &op.UpdatedAt); err != nil {
			continue
		}
		if len(errJSON) > 0 {
			op.Error = errJSON
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

// ResolveOperation — ручное разрешение операции NEEDS_HUMAN (IQD-DEP-005).
func (e *Engine) ResolveOperation(ctx context.Context, opID, note string) error {
	payload, _ := json.Marshal(map[string]string{"resolved_by": "dashboard", "note": note})
	res, err := e.L.DB().ExecContext(ctx, `UPDATE operations SET status='RESOLVED', updated_at=?, error_json=?
		WHERE operation_id=? AND status='NEEDS_HUMAN'`,
		time.Now().UTC().Format(time.RFC3339Nano), string(payload), opID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("операция %s не в статусе NEEDS_HUMAN", opID)
	}
	e.auditOp(ctx, "operation.resolve", opID, "ok")
	return nil
}

// SetFreeze — заморозка/разморозка продукта (замороженный продукт не принимает выкладок).
func (e *Engine) SetFreeze(ctx context.Context, product string, frozen bool) error {
	if err := e.requireProduct(ctx, product); err != nil {
		return err
	}
	v := 0
	if frozen {
		v = 1
	}
	if _, err := e.L.DB().ExecContext(ctx, `UPDATE products SET frozen=? WHERE product_id=?`, v, product); err != nil {
		return err
	}
	res := "unfrozen"
	if frozen {
		res = "frozen"
	}
	e.auditOp(ctx, "product.freeze", product, res)
	return nil
}

// SetMaintenancePage сохраняет владельческую страницу-заглушку (HTML санитизируется).
// Пустая строка возвращает встроенную страницу «выключен владельцем».
func (e *Engine) SetMaintenancePage(ctx context.Context, product, rawHTML string) (string, error) {
	if err := e.requireProduct(ctx, product); err != nil {
		return "", err
	}
	mgr := ingress.NewManager(e.D, e.L, e.DataDir)
	if err := mgr.SetCustomPage(product, rawHTML); err != nil {
		return "", err
	}
	clean := ingress.SanitizePageHTML(rawHTML)
	if e.productDisabled(ctx, product, productEnv) {
		if err := e.SyncIngress(ctx); err != nil {
			return clean, err
		}
	}
	e.auditOp(ctx, "product.maintenance_page", product, "ok")
	return clean, nil
}

// DisableProduct выключает продукт владельцем (ADR-115, IQD-DASH-004/005):
// state=disabled → флаг flags/<p>.on → страница-заглушка → SyncIngress → стоп контейнеров
// приложения (БД и тома остаются). Идемпотентно. Возвращает время изменения.
func (e *Engine) DisableProduct(ctx context.Context, product string) (string, error) {
	if err := e.requireProduct(ctx, product); err != nil {
		return "", err
	}
	if err := e.ensureNoActiveOperation(ctx, product, productEnv); err != nil {
		return "", err
	}
	if st, at, ok := e.productStateRow(ctx, product, productEnv); ok && st == StateDisabled {
		return at, nil
	}
	mgr := ingress.NewManager(e.D, e.L, e.DataDir)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := e.setProductState(ctx, product, productEnv, StateDisabled, now); err != nil {
		return "", err
	}
	if err := mgr.SetFlag(product, true); err != nil {
		return "", err
	}
	custom, _ := mgr.CustomPage(product)
	pageDir := filepath.Join(mgr.PagesDir(), product)
	if err := os.MkdirAll(pageDir, 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(pageDir, "maintenance.html"),
		[]byte(ingress.RenderOwnerDisabledPage(product, custom)), 0o644); err != nil {
		return "", err
	}
	// Сначала трафик: Caddy получает флаг и отдаёт 503 с заглушкой, затем гасим контейнеры.
	if err := e.SyncIngress(ctx); err != nil {
		return "", fmt.Errorf("ingress: %w", err)
	}
	list, lerr := e.D.List(ctx, map[string]string{"iqd.product": product})
	if lerr == nil {
		for _, c := range list {
			if c.Config.Labels["iqd.role"] == "db" {
				continue // БД остаётся запущенной: включение быстрее, том и данные сохраняются
			}
			if !c.State.Running {
				continue
			}
			if err := e.D.Stop(ctx, c.ID, 15); err != nil {
				return now, fmt.Errorf("остановка %s: %w", strings.TrimPrefix(c.Name, "/"), err)
			}
		}
	}
	e.auditOp(ctx, "product.disable", product, "ok")
	return now, nil
}

// EnableProduct включает продукт владельцем: снимает флаг, запускает контейнер активного
// слота и ждёт health (до 60 с). Возвращает healthy=false с причиной, если запуск не удался
// (состояние продукта при этом остаётся enabled/degraded — повтор возможен).
func (e *Engine) EnableProduct(ctx context.Context, product string) (bool, error) {
	if err := e.requireProduct(ctx, product); err != nil {
		return false, err
	}
	if err := e.ensureNoActiveOperation(ctx, product, productEnv); err != nil {
		return false, err
	}
	mgr := ingress.NewManager(e.D, e.L, e.DataDir)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := mgr.SetFlag(product, false); err != nil {
		return false, err
	}
	if err := e.setProductState(ctx, product, productEnv, "enabled", now); err != nil {
		return false, err
	}
	slot, relID, err := e.ActiveSlot(ctx, product, productEnv)
	if err != nil {
		return false, err
	}
	if relID == "" || slot == "" {
		if err := e.SyncIngress(ctx); err != nil {
			return false, err
		}
		e.auditOp(ctx, "product.enable", product, "ok")
		return true, nil // продукт ещё не выкладывался — запускать нечего
	}
	rel, err := e.LoadRelease(ctx, relID)
	if err != nil {
		return false, err
	}
	name := containerName(product, productEnv, slot)
	ct, ierr := e.D.Inspect(ctx, name)
	if ierr != nil {
		if docker.IsNotFound(ierr) {
			_ = e.SyncIngress(ctx)
			return false, fmt.Errorf("контейнер активного слота %s не найден — перевыложите релиз", name)
		}
		return false, ierr
	}
	if !ct.State.Running {
		if err := e.D.Start(ctx, name); err != nil {
			return false, err
		}
	}
	if err := e.SyncIngress(ctx); err != nil {
		return false, err
	}
	published := ""
	if rel.Manifest.Network.Expose {
		published = PortBinding(product, slot)
	}
	appPort := ContainerPort(rel.Manifest)
	if rel.Manifest.Network.Host {
		appPort = HostPortBinding(product, slot)
	}
	hctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if herr := e.WaitHealthy(hctx, name, rel.Manifest, published, appPort); herr != nil {
		e.auditOp(ctx, "product.enable", product, "unhealthy")
		return false, fmt.Errorf("health: %w", herr)
	}
	e.auditOp(ctx, "product.enable", product, "ok")
	return true, nil
}

// auditOp — запись действия дашборда в append-only аудит (IQD-AUD-001, IQD-DASH-010).
func (e *Engine) auditOp(ctx context.Context, tool, target, result string) {
	_ = e.L.Audit(ctx, ledger.AuditEntry{ActorID: "dashboard", ActorType: "operator", KeyRole: "admin",
		Via: "dashboard", ToolName: tool, Target: target, Result: result, TraceID: ledger.NewTraceID()})
}

// ManifestPreview — разбор манифеста для валидации из дашборда.
func ManifestPreview(raw []byte) (manifest.Manifest, []map[string]any) {
	m, errs := manifest.Parse(raw)
	if len(errs) == 0 {
		return m, nil
	}
	out := make([]map[string]any, 0, len(errs))
	for _, e := range errs {
		out = append(out, map[string]any{"code": e.Code, "stage": "validate", "reason": e.Field + ": " + e.Reason,
			"required_action": "исправить манифест", "doc_ref": e.DocRef})
	}
	return m, out
}
