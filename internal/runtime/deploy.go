package runtime

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// DeployRequest — параметры выкладки.
type DeployRequest struct {
	ProductID      string `json:"product_id"`
	Environment    string `json:"environment"`
	ReleaseID      string `json:"release_id"`
	ActorID        string `json:"-"`
	IdempotencyKey string `json:"idempotency_key"`
}

// DeployResult — итог.
type DeployResult struct {
	OperationID string `json:"operation_id"`
	Status      string `json:"status"`
	Step        string `json:"step,omitempty"`
}

// RequestHash — стабильный хэш тела запроса для идемпотентности.
func RequestHash(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Release — запись релиза.
type Release struct {
	ID       string
	Product  string
	Version  string
	Digest   string
	Hash     string
	Manifest manifest.Manifest
	Created  string
}

// LoadRelease читает релиз.
func (e *Engine) LoadRelease(ctx context.Context, id string) (Release, error) {
	var r Release
	var raw []byte
	err := e.L.DB().QueryRowContext(ctx, `SELECT release_id,product_id,version,image_digest,manifest_hash,
		manifest_json,created_at FROM releases WHERE release_id=?`, id).
		Scan(&r.ID, &r.Product, &r.Version, &r.Digest, &r.Hash, &raw, &r.Created)
	if errors.Is(err, sql.ErrNoRows) {
		return r, ledger.ErrNotFound
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(raw, &r.Manifest); err != nil {
		return r, err
	}
	return r, nil
}

// EnsureEnvironment создаёт окружение, если его нет (ADR-102).
func (e *Engine) EnsureEnvironment(ctx context.Context, product, env string) error {
	_, err := e.L.DB().ExecContext(ctx, `INSERT INTO environments(product_id,environment,created_at)
		VALUES(?,?,?) ON CONFLICT(product_id,environment) DO NOTHING`,
		product, env, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// Deploy регистрирует операцию выкладки (синхронно, с проверками scope/продукта) и возвращает её.
// Шаги выполняет Execute — отдельным вызовом, чтобы MCP-ответ не ждал минуты.
func (e *Engine) Deploy(ctx context.Context, req DeployRequest) (DeployResult, error) {
	env := req.Environment
	if env == "" {
		env = "production"
	}
	if req.ProductID == "" || req.ReleaseID == "" || req.IdempotencyKey == "" {
		return DeployResult{}, fmt.Errorf("deploy: нужны product_id, release_id, idempotency_key")
	}
	reqHash := RequestHash(map[string]string{"product": req.ProductID, "env": env, "release": req.ReleaseID})
	op, dup, err := e.CreateOperation(ctx, req.ProductID, env, "deploy", req.ActorID, req.IdempotencyKey, reqHash)
	if err != nil {
		return DeployResult{}, err
	}
	if dup {
		return DeployResult{OperationID: op.ID, Status: op.Status, Step: op.Step}, nil
	}
	// Предварительная проверка релиза — до фоновой работы (ошибки видны сразу агенту).
	rel, err := e.LoadRelease(ctx, req.ReleaseID)
	if err != nil || rel.Product != req.ProductID {
		_ = e.SetOperation(ctx, op.ID, "FAILED_SAFE", "authorize",
			map[string]string{"code": mcpNotFound, "reason": "релиз не найден у этого продукта"})
		if err == nil {
			err = fmt.Errorf("%s: релиз %s не принадлежит %s", mcpNotFound, req.ReleaseID, req.ProductID)
		}
		return DeployResult{OperationID: op.ID, Status: "FAILED_SAFE", Step: "authorize"}, err
	}
	if err := CheckPlatform(rel.Manifest); err != nil {
		_ = e.SetOperation(ctx, op.ID, "FAILED_SAFE", "authorize",
			map[string]string{"code": CodeUnsupportedOnPlatform, "reason": err.Error()})
		return DeployResult{OperationID: op.ID, Status: "FAILED_SAFE", Step: "authorize"}, err
	}
	if err := e.CheckGrants(ctx, rel.Manifest); err != nil {
		_ = e.SetOperation(ctx, op.ID, "NEEDS_HUMAN", "authorize",
			map[string]string{"code": "GRANT_REQUIRED", "reason": err.Error()})
		return DeployResult{OperationID: op.ID, Status: "NEEDS_HUMAN", Step: "authorize"}, err
	}
	return DeployResult{OperationID: op.ID, Status: op.Status, Step: op.Step}, nil
}

// mcpNotFound — код NOT_FOUND без импорта mcp (чтобы не плодить циклы).
const mcpNotFound = "NOT_FOUND"

// Execute выполняет шаги зарегистрированной операции (в фоне, с собственным таймаутом).
func (e *Engine) Execute(ctx context.Context, req DeployRequest) (DeployResult, error) {
	env := req.Environment
	if env == "" {
		env = "production"
	}
	op, _, err := e.CreateOperation(ctx, req.ProductID, env, "deploy", req.ActorID, req.IdempotencyKey,
		RequestHash(map[string]string{"product": req.ProductID, "env": env, "release": req.ReleaseID}))
	if err != nil {
		return DeployResult{}, err
	}
	res, derr := e.deploy(ctx, op, req, env)
	if derr != nil {
		code, step := classify(derr)
		_ = e.SetOperation(ctx, op.ID, code, step, map[string]string{"error": derr.Error()})
		return DeployResult{OperationID: op.ID, Status: code, Step: step}, derr
	}
	return res, nil
}

// Classify — публичная обёртка над classify.
func Classify(err error) (string, string) { return classify(err) }

// classify переводит ошибку шага в статус операции.
func classify(err error) (status, step string) {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "HEALTHCHECK_TIMEOUT"):
		return "FAILED_SAFE", "health"
	case strings.Contains(msg, "SECRET_MISSING"):
		return "FAILED_SAFE", "prepare"
	case strings.Contains(msg, "GRANT_REQUIRED"):
		return "NEEDS_HUMAN", "authorize"
	case strings.Contains(msg, "APPROVAL_REQUIRED"):
		return "NEEDS_HUMAN", "approval"
	case strings.Contains(msg, CodeUnsupportedOnPlatform):
		return "FAILED_SAFE", "authorize"
	default:
		return "FAILED_SAFE", "runtime"
	}
}

func (e *Engine) deploy(ctx context.Context, op Operation, req DeployRequest, env string) (DeployResult, error) {
	rel, err := e.LoadRelease(ctx, req.ReleaseID)
	if err != nil {
		return DeployResult{}, err
	}
	if rel.Product != req.ProductID {
		return DeployResult{}, fmt.Errorf("deploy: релиз принадлежит другому продукту")
	}
	if err := CheckPlatform(rel.Manifest); err != nil {
		return DeployResult{}, err
	}
	m := rel.Manifest

	activeSlot, activeRelease, err := e.ActiveSlot(ctx, req.ProductID, env)
	if err != nil {
		return DeployResult{}, err
	}
	if activeRelease == rel.ID && activeSlot != "" {
		// Идемпотентно: уже выложено. Исключение — ротация секрета (IQD-SEC-010): если для
		// продукта появилась новая действующая версия секрета, повторный deploy_release того же
		// релиза делает перевыкладку с новыми версиями (активное поколение фиксирует свои).
		rotated, rerr := e.secretRotated(ctx, req.ProductID, env, m)
		if rerr != nil {
			return DeployResult{}, rerr
		}
		if !rotated {
			_ = e.SetOperation(ctx, op.ID, "SUCCEEDED", "already-active", nil)
			return DeployResult{OperationID: op.ID, Status: "SUCCEEDED", Step: "already-active"}, nil
		}
		_ = e.Journal(ctx, op.ID, "prepare", "info", map[string]string{"note": "secret-rotation"})
	}
	candidate := SlotA
	if activeSlot == SlotA {
		candidate = SlotB
	}
	candName := containerName(req.ProductID, env, candidate)
	port := ContainerPort(m)
	published := PortBinding(req.ProductID, candidate)
	if !m.Network.Expose {
		published = ""
	}
	// Work 013 (IQD-NET-006): host network — контейнер без сетей Docker, слушает
	// порт хоста напрямую. Приложение получает порт через env IQD_LISTEN_PORT.
	hostMode := m.Network.Host
	appPort := port
	if hostMode {
		published = ""
		appPort = HostPortBinding(req.ProductID, candidate)
	}

	// Гранты проверяются и в фоне: администратор мог отозвать грант между регистрацией и выкладкой.
	if err := e.CheckGrants(ctx, m); err != nil {
		return DeployResult{}, err
	}

	_ = e.SetOperation(ctx, op.ID, "RUNNING", "prepare", nil)
	if err := e.Step(ctx, op.ID, "prepare", func() error {
		return e.EnsureNetworks(ctx, req.ProductID)
	}); err != nil {
		return DeployResult{}, err
	}

	// Встроенная PostgreSQL: контейнер и роли создаются до миграций (ворк 014, IQD-MAN-009).
	if m.DB != nil && m.DB.Mode == "bundled" && m.DB.Engine == "postgres" {
		_ = e.SetOperation(ctx, op.ID, "RUNNING", "database", nil)
		if err := e.Step(ctx, op.ID, "database", func() error {
			return e.ensureBundledPostgres(ctx, req.ProductID, env, m)
		}); err != nil {
			return DeployResult{}, err
		}
	}

	// Версии секретов фиксируются на операцию (IQD-SEC-010): повтор/откат используют те же
	// версии; свежесозданная версия не подменяет значения «на лету».
	pins, err := e.pinSecrets(ctx, op.ID, m)
	if err != nil {
		_ = e.Journal(ctx, op.ID, "prepare", "failed", map[string]string{"error": err.Error()})
		return DeployResult{}, err
	}
	var dbe dbEnv
	if m.DB != nil {
		dbHost := ""
		if hostMode && m.DB.Mode == "bundled" && m.DB.Engine == "postgres" {
			// Work 013: host-network продукт не резолвит имя контейнера БД (он вне
			// Docker-сети), поэтому подключаемся к IP контейнера БД в int-сети.
			dbHost, err = e.bundledDBHost(ctx, req.ProductID, env)
			if err != nil {
				_ = e.Journal(ctx, op.ID, "prepare", "failed", map[string]string{"error": err.Error()})
				return DeployResult{}, err
			}
		}
		dbe, err = e.dbURLsForHost(ctx, req.ProductID, env, m, pins, dbHost)
		if err != nil {
			_ = e.Journal(ctx, op.ID, "prepare", "failed", map[string]string{"error": err.Error()})
			return DeployResult{}, err
		}
	}

	// Миграции — до запуска кандидата (IQD-DB-002): живучесть между слотами обеспечивают тома.
	var migrateNote string
	if shouldMigrate(m) {
		_ = e.SetOperation(ctx, op.ID, "RUNNING", "migrate", nil)
		note, err := e.prepareDatabase(ctx, op.ID, rel, env, pins, dbe)
		if err != nil {
			return DeployResult{}, err
		}
		migrateNote = note
	}

	envv, err := e.BuildEnvPinned(ctx, m, nil, pins)
	if err != nil {
		_ = e.Journal(ctx, op.ID, "prepare", "failed", map[string]string{"error": err.Error()})
		return DeployResult{}, err
	}
	if m.DB != nil && m.DB.URLEnv != "" {
		appURL := dbe.AppURL
		if m.DB.AppRole == "migrator" {
			appURL = dbe.MigratorURL
		}
		if appURL != "" {
			envv = append(envv, m.DB.URLEnv+"="+appURL)
		}
	}
	// Идентификация контейнера: слот, релиз, продукт.
	envv = append(envv, "IQD_RELEASE="+rel.Version, "IQD_ENVIRONMENT="+env, "IQD_SLOT="+string(candidate))

	// Тома: владелец — uid приложения (Docker создаёт том от root, IQD-VOL-002).
	if err := e.Step(ctx, op.ID, "volumes", func() error {
		return e.ensureVolumeOwnership(ctx, req.ProductID, env, m)
	}); err != nil {
		return DeployResult{}, err
	}

	// Образ: локально по digest или тянем его (IQD-MAN-003).
	if err := e.Step(ctx, op.ID, "image", func() error {
		return e.ensureImage(ctx, m.Artifact.Image, m.Artifact.Digest)
	}); err != nil {
		return DeployResult{}, err
	}

	// Страница техработ из артефакта (IQD-MNT-004): если объявлена или есть домены.
	if m.MaintenancePage != "" || len(m.Network.Domains) > 0 {
		if err := e.Step(ctx, op.ID, "maintenance_page", func() error {
			return e.EnsureMaintenancePage(ctx, req.ProductID, imageRef(m.Artifact.Image, m.Artifact.Digest), m.MaintenancePage)
		}); err != nil {
			return DeployResult{}, err
		}
	}

	_ = e.SetOperation(ctx, op.ID, "RUNNING", "create", nil)
	if err := e.Step(ctx, op.ID, "create", func() error {
		e.RemoveContainerSoft(ctx, candName) // недоделанный кандидат прошлой попытки
		ports := map[string]string{}
		if published != "" {
			ports[fmt.Sprintf("%d/tcp", port)] = published
		}
		binds := e.bindsFor(ctx, req.ProductID, env, m)
		spec := docker.ContainerSpec{
			Name:  candName,
			Image: imageRef(m.Artifact.Image, m.Artifact.Digest),
			Env:   envv,
			Labels: map[string]string{
				"iqd.managed": "true", "iqd.product": req.ProductID, "iqd.environment": env,
				"iqd.release": rel.ID, "iqd.version": rel.Version, "iqd.slot": string(candidate),
			},
			Networks:          []string{edgeNet(req.ProductID), intNet(req.ProductID)},
			Aliases:           map[string][]string{edgeNet(req.ProductID): {req.ProductID}},
			Ports:             ports,
			CPUs:              m.Resources.CPUs,
			Memory:            memBytes(m.Resources.MemoryLimit),
			MemoryReservation: memBytes(m.Resources.MemoryRes),
			PidsLimit:         m.Resources.PidsLimit,
			ReadOnly:          false,
			StopGrace:         30,
			Binds:             binds,
			User:              m.AppUser(),
		}
		if hostMode {
			// Work 013 (IQD-NET-006): сетевой стек хоста, без сетей/алиасов/mapping'ов.
			spec.HostNetwork = true
			spec.Networks = nil
			spec.Aliases = nil
			spec.Ports = nil
			spec.Env = append(spec.Env,
				"IQD_LISTEN_PORT="+strconv.Itoa(appPort),
				"IQD_BIND_ADDR=0.0.0.0")
		}
		_, err := e.D.CreateContainer(ctx, spec)
		return err
	}); err != nil {
		e.RemoveContainerSoft(ctx, candName)
		return DeployResult{}, err
	}

	_ = e.SetOperation(ctx, op.ID, "RUNNING", "start", nil)
	if err := e.Step(ctx, op.ID, "start", func() error {
		if err := e.D.Start(ctx, candName); err != nil {
			return err
		}
		if hostMode {
			// Host-контейнер не подключается к сетям провайдеров (валидация
			// запрещает depends_on вместе с network.host).
			return nil
		}
		// Потребитель подключается к edge-сети каждого провайдера по гранту (IQD-NET-007).
		return e.connectDependencyNetworks(ctx, candName, m)
	}); err != nil {
		e.RemoveContainerSoft(ctx, candName)
		return DeployResult{}, err
	}

	_ = e.SetOperation(ctx, op.ID, "RUNNING", "health", nil)
	if err := e.Step(ctx, op.ID, "health", func() error {
		return e.WaitHealthy(ctx, candName, m, published, appPort)
	}); err != nil {
		e.RemoveContainerSoft(ctx, candName)
		return DeployResult{}, err
	}

	// Точка невозврата: намерение переключения пишется до переключения (IQD-DEP-003).
	_ = e.SetOperation(ctx, op.ID, "RUNNING", "switch", nil)
	if err := e.Step(ctx, op.ID, "switch", func() error {
		return e.switchTo(ctx, req.ProductID, env, rel, candidate, published, appPort)
	}); err != nil {
		// Переключение не удалось — кандидат не стал активным; старый слот не трогаем.
		e.RemoveContainerSoft(ctx, candName)
		return DeployResult{}, err
	}

	// Caddyfile перегенерируется из ledger и применяется после каждого успешного switchTo.
	_ = e.SetOperation(ctx, op.ID, "RUNNING", "ingress", nil)
	if err := e.Step(ctx, op.ID, "ingress", func() error {
		return e.SyncIngress(ctx)
	}); err != nil {
		return DeployResult{}, err
	}

	_ = e.SetOperation(ctx, op.ID, "RUNNING", "stop_old", nil)
	if activeSlot != "" {
		_ = e.Step(ctx, op.ID, "stop_old", func() error {
			return e.StopOld(ctx, req.ProductID, env, activeSlot)
		})
	}

	// Наблюдение после переключения (IQD-DEP-008).
	observe := 120 * time.Second
	if v, err := strconv.Atoi(envOr("IQD_OBSERVE_SECONDS", "120")); err == nil {
		observe = time.Duration(v) * time.Second
	}
	if observe > 0 {
		_ = e.SetOperation(ctx, op.ID, "RUNNING", "observe", nil)
		_ = e.Step(ctx, op.ID, "observe", func() error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(observe):
			}
			ct, err := e.D.Inspect(ctx, candName)
			if err != nil {
				return err
			}
			if !ct.State.Running {
				return fmt.Errorf("наблюдение: контейнер остановился")
			}
			return nil
		})
	}

	if migrateNote != "" {
		_ = e.Journal(ctx, op.ID, "migrate", "done", map[string]string{"note": migrateNote})
	}
	_ = e.SetOperation(ctx, op.ID, "SUCCEEDED", "done", nil)
	return DeployResult{OperationID: op.ID, Status: "SUCCEEDED", Step: "done"}, nil
}

func (e *Engine) switchTo(ctx context.Context, product, env string, rel Release, slot Slot, published string, appPort int) error {
	tx, err := e.L.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := tx.ExecContext(ctx, `UPDATE products SET active_release_id=? WHERE product_id=?`, rel.ID, product); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('active_slot',?,?,?)
		ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		slotKey(product, env), string(slot), ts); err != nil {
		return err
	}
	// Work 013 (IQD-NET-006): host-network продукт достижим из Caddy через gateway
	// Docker-сетей (адрес хоста), а не по имени контейнера в edge-сети.
	upstream := containerName(product, env, slot) + ":" + fmt.Sprint(ContainerPort(rel.Manifest))
	if rel.Manifest.Network.Host {
		upstream = e.hostGatewayIP(ctx) + ":" + fmt.Sprint(appPort)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('upstream',?,?,?)
		ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
		product+"/"+env, upstream, ts); err != nil {
		return err
	}
	if published != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('published',?,?,?)
			ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`,
			product+"/"+env, published, ts); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func slotKey(product, env string) string { return product + "/" + env }

// dbDataDir — каталог данных встроенной БД внутри контейнера (монтируется томом iqd_<p>_<env>_db).
const dbDataDir = "/var/lib/iqd/db"

// bindsFor — тома слота: объявленные в манифесте + том данных встроенной БД.
// Тома переживают смену слота: данные остаются на диске хоста, владелец uid приложения (IQD-VOL-002).
func (e *Engine) bindsFor(ctx context.Context, product, env string, m manifest.Manifest) []string {
	binds := make([]string, 0, len(m.Volumes)+1)
	for _, v := range m.Volumes {
		binds = append(binds, e.EnsureVolume(ctx, product, env, v.Name)+":"+v.Target+":rw")
	}
	if m.DB != nil && m.DB.Mode == "bundled" && m.DB.Engine == "sqlite" {
		binds = append(binds, e.EnsureVolume(ctx, product, env, "db")+":"+dbDataDir+":rw")
	}
	return binds
}

// secretRotated отвечает, появилась ли новая действующая версия секрета для манифеста
// относительно версий, зафиксированных последней успешной операцией выкладки продукта.
func (e *Engine) secretRotated(ctx context.Context, product, env string, m manifest.Manifest) (bool, error) {
	for _, ref := range secretRefsOf(m) {
		// Версия, которой реально выложен продукт: пин последней успешной выкладки с этим ref.
		var pinned int
		if err := e.L.DB().QueryRowContext(ctx, `SELECT os.version FROM operation_secrets os
			JOIN operations o ON o.operation_id = os.operation_id
			WHERE o.product_id=? AND o.environment=? AND o.kind='deploy' AND o.status='SUCCEEDED'
			  AND os.ref=? ORDER BY o.updated_at DESC LIMIT 1`, product, env, ref).Scan(&pinned); err != nil {
			continue
		}
		latest, err := e.S.Latest(ctx, ref)
		if err != nil {
			continue
		}
		if latest != pinned {
			return true, nil
		}
	}
	return false, nil
}

// secretRefsOf — refs, версии которых фиксируются на операцию: env-секреты + внешний db_url.
func secretRefsOf(m manifest.Manifest) []string {
	seen := map[string]bool{}
	var refs []string
	add := func(ref string) {
		if ref != "" && !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	for _, v := range m.Env {
		add(v.SecretRef)
	}
	if m.DB != nil && m.DB.Mode == "external" {
		add(m.ProductID + "/db_url")
	}
	return refs
}

// pinSecrets фиксирует версии секретов операции: первый вызов записывает latest, последующие
// берут сохранённые (идемпотентно; отзыв версии делает Get ошибкой → откат на неё блокируется).
func (e *Engine) pinSecrets(ctx context.Context, opID string, m manifest.Manifest) (map[string]int, error) {
	pins := map[string]int{}
	for _, ref := range secretRefsOf(m) {
		var ver int
		err := e.L.DB().QueryRowContext(ctx, `SELECT version FROM operation_secrets WHERE operation_id=? AND ref=?`,
			opID, ref).Scan(&ver)
		if err == nil {
			pins[ref] = ver
			continue
		}
		ver, err = e.S.Latest(ctx, ref)
		if err != nil {
			if errors.Is(err, ledger.ErrNotFound) {
				return nil, fmt.Errorf("SECRET_MISSING: %s", ref)
			}
			return nil, err
		}
		if _, err := e.L.DB().ExecContext(ctx, `INSERT OR IGNORE INTO operation_secrets(operation_id,ref,version)
			VALUES(?,?,?)`, opID, ref, ver); err != nil {
			return nil, err
		}
		pins[ref] = ver
	}
	return pins, nil
}

// connectDependencyNetworks подключает контейнер потребителя к edge-сети провайдера
// для каждой объявленной зависимости (грант проверен до начала выкладки, IQD-NET-007).
func (e *Engine) connectDependencyNetworks(ctx context.Context, container string, m manifest.Manifest) error {
	for _, dep := range m.Network.DependsOn {
		netName := edgeNet(dep.Product)
		if err := e.D.EnsureNetwork(ctx, docker.NetworkSpec{Name: netName,
			Labels: map[string]string{"iqd.managed": "true", "iqd.product": dep.Product}}); err != nil {
			return err
		}
		if err := e.D.ConnectNetwork(ctx, netName, container); err != nil {
			return fmt.Errorf("runtime: подключение к сети %s: %w", netName, err)
		}
	}
	return nil
}

// ensureVolumeOwnership выставляет владельца томов продукта под uid приложения.
func (e *Engine) ensureVolumeOwnership(ctx context.Context, product, env string, m manifest.Manifest) error {
	names := volumeNames(m)
	if len(names) == 0 {
		return nil
	}
	ref := imageRef(m.Artifact.Image, m.Artifact.Digest)
	if _, err := e.D.InspectImage(ctx, ref); err != nil {
		if err := e.ensureImage(ctx, m.Artifact.Image, m.Artifact.Digest); err != nil {
			return err
		}
	}
	uid, gid := "65534", "65534"
	if u, g, ok := strings.Cut(m.AppUser(), ":"); ok {
		uid, gid = u, g
	}
	for _, n := range names {
		vol := e.EnsureVolume(ctx, product, env, n)
		name := fmt.Sprintf("iqd-initvol-%s-%s-%s", product, env, n)
		e.RemoveContainerSoft(ctx, name)
		spec := docker.ContainerSpec{
			Name: name, Image: ref, User: "0:0",
			Entrypoint: []string{"sh", "-c", "chown -R " + uid + ":" + gid + " /mnt && chmod 0775 /mnt"},
			Binds:      []string{vol + ":/mnt:rw"},
			OneShot:    true,
			Labels:     map[string]string{"iqd.managed": "true", "iqd.product": product, "iqd.role": "initvol"},
		}
		if _, err := e.D.CreateContainer(ctx, spec); err != nil {
			return err
		}
		if err := e.D.Start(ctx, name); err != nil {
			e.RemoveContainerSoft(ctx, name)
			return err
		}
		for i := 0; i < 40; i++ {
			ct, err := e.D.Inspect(ctx, name)
			if err == nil && !ct.State.Running {
				break
			}
			select {
			case <-ctx.Done():
				e.RemoveContainerSoft(ctx, name)
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
		e.RemoveContainerSoft(ctx, name)
	}
	return nil
}

// imageRef — ссылка на образ по digest.
func imageRef(image, digest string) string { return image + "@" + digest }

// ensureImage проверяет наличие образа по ссылке с digest и при отсутствии тянет его.
func (e *Engine) ensureImage(ctx context.Context, image, digest string) error {
	ref := imageRef(image, digest)
	if _, err := e.D.InspectImage(ctx, ref); err == nil {
		return nil
	} else if !docker.IsNotFound(err) {
		return err
	}
	if err := e.D.Pull(ctx, ref); err != nil {
		return fmt.Errorf("ARTIFACT_MISSING: %w", err)
	}
	return nil
}

// PreviousRelease — самый свежий релиз продукта, отличный от активного (IQD-DEP-009).
func (e *Engine) PreviousRelease(ctx context.Context, product string) (string, error) {
	var exists int
	if err := e.L.DB().QueryRowContext(ctx, `SELECT count(*) FROM products WHERE product_id=?`, product).
		Scan(&exists); err != nil {
		return "", err
	}
	if exists == 0 {
		return "", ErrProductNotFound
	}
	var prev string
	err := e.L.DB().QueryRowContext(ctx, `SELECT r.release_id FROM releases r
		JOIN products p ON p.product_id=r.product_id
		WHERE r.product_id=? AND r.release_id<>coalesce(p.active_release_id,'')
		ORDER BY r.created_at DESC LIMIT 1`, product).Scan(&prev)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("нет предыдущего релиза")
	}
	return prev, err
}

// StackStatus — состояние продуктов и контейнеров.
func (e *Engine) StackStatus(ctx context.Context) ([]map[string]any, error) {
	rows, err := e.L.DB().QueryContext(ctx, `SELECT p.product_id,p.profile,p.deploy_policy,p.frozen,
		coalesce(p.active_release_id,''),coalesce(r.version,''),coalesce(e.environment,'production'),
		coalesce(e.domain,'')
		FROM products p
		LEFT JOIN releases r ON r.release_id=p.active_release_id
		LEFT JOIN environments e ON e.product_id=p.product_id AND e.environment='production'
		ORDER BY p.product_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var product, profile, policy, release, version, environment, domain string
		var frozen int
		if err := rows.Scan(&product, &profile, &policy, &frozen, &release, &version, &environment, &domain); err != nil {
			return nil, err
		}
		item := map[string]any{
			"product_id": product, "profile": profile, "deploy_policy": policy, "frozen": frozen == 1,
			"active_release_id": release, "version": version, "environment": environment, "domain": domain,
			"containers": e.containersOf(ctx, product),
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (e *Engine) containersOf(ctx context.Context, product string) []map[string]any {
	list, err := e.D.List(ctx, map[string]string{"iqd.product": product})
	if err != nil {
		return []map[string]any{{"error": "docker недоступен"}}
	}
	var out []map[string]any
	for _, c := range list {
		st := c.State.Status
		out = append(out, map[string]any{
			"name": strings.TrimPrefix(c.Name, "/"), "status": st, "running": c.State.Running,
			"slot": c.Config.Labels["iqd.slot"], "version": c.Config.Labels["iqd.version"],
			"image": c.Config.Image,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out
}

// Logs читает логи активного контейнера, маскирует секреты и помечает untrusted (IQD-SEC-011/012).
func (e *Engine) Logs(ctx context.Context, product, env string, tail int) (string, error) {
	if tail <= 0 || tail > 500 {
		tail = 200
	}
	slot, _, err := e.ActiveSlot(ctx, product, env)
	if err != nil || slot == "" {
		return "", fmt.Errorf("NOT_FOUND: у продукта нет активного контейнера")
	}
	raw, err := e.D.Logs(ctx, containerName(product, env, slot), tail, 1<<20)
	if err != nil {
		return "", err
	}
	return maskSecrets(ctx, e, product, string(raw)), nil
}

// maskSecrets — второй эшелон (IQD-SEC-011); значения секретов продукта заменяются.
func maskSecrets(ctx context.Context, e *Engine, product string, text string) string {
	rows, err := e.L.DB().QueryContext(ctx, `SELECT ref,version FROM secrets WHERE ref LIKE ? AND revoked_at IS NULL`,
		product+"/%")
	if err != nil {
		return text
	}
	// Сначала снимаем строки, потом расшифровываем: нельзя держать открытый курсор
	// на той же базе, пока идёт другой запрос (одно соединение).
	defer rows.Close()
	type sv struct {
		ref string
		ver int
	}
	var list []sv
	for rows.Next() {
		var x sv
		if err := rows.Scan(&x.ref, &x.ver); err != nil {
			continue
		}
		list = append(list, x)
	}
	_ = rows.Err()
	for _, x := range list {
		if val, err := e.S.Get(ctx, x.ref, x.ver); err == nil && len(val) >= 6 {
			text = strings.ReplaceAll(text, val, "«redacted:"+x.ref+"»")
		}
	}
	return genericMask(text)
}

var (
	reBearer = regexp.MustCompile(`(?i)(authorization:\s*bearer\s+)[A-Za-z0-9._~+/=-]{12,}`)
	reKeyish = regexp.MustCompile(`\b(iqd_mcp_[a-z]+_[a-z0-9]{10}_[a-f0-9]{64})\b`)
)

func genericMask(s string) string {
	s = reBearer.ReplaceAllString(s, "${1}«redacted»")
	return reKeyish.ReplaceAllString(s, "«redacted:key»")
}

func memBytes(s string) int64 {
	s = strings.ToUpper(strings.TrimSpace(s))
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "G"):
		mult, s = 1<<30, strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "M"):
		mult, s = 1<<20, strings.TrimSuffix(s, "M")
	case strings.HasSuffix(s, "K"):
		mult, s = 1<<10, strings.TrimSuffix(s, "K")
	}
	var n int64
	fmt.Sscan(s, &n)
	return n * mult
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
