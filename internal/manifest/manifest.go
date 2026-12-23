// Package manifest — типы и семантическая проверка контракта приложения (03, IQD-MAN-*).
// Схема проверяет форму; этот пакет — то, что схемой не выразить: digest, secret_ref, ресурсы,
// уникальность процессов, запрещённые опции.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// APIVersion — единственная поддерживаемая версия контракта (IQD-MAN-008: текущая и предыдущая).
const APIVersion = "iqd/v1"

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	digestRe = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	envRe    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,127}$`)
	secretRe = regexp.MustCompile(`^[a-z0-9][a-z0-9/_-]{0,127}$`)
	domainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)
)

// Manifest — контракт приложения.
type Manifest struct {
	APIVersion string `json:"api_version"`
	ProductID  string `json:"product_id"`
	Version    string `json:"version"`
	Profile    string `json:"profile"`
	// User — UID:GID приложения (тома). По умолчанию 65534:65534 (IQD-VOL-002).
	User            string    `json:"user,omitempty"`
	Artifact        Artifact  `json:"artifact"`
	Resources       Resource  `json:"resources"`
	Env             []EnvVar  `json:"env,omitempty"`
	Health          Health    `json:"healthcheck"`
	Network         Network   `json:"network"`
	Volumes         []Volume  `json:"volumes,omitempty"`
	DB              *DB       `json:"db,omitempty"`
	Processes       []Process `json:"processes,omitempty"`
	Actions         []Action  `json:"actions,omitempty"`
	MaintenancePage string    `json:"maintenance_page_path,omitempty"`
	RetryAfter      int       `json:"retry_after_seconds,omitempty"`
}

// Artifact — образ по digest.
type Artifact struct {
	Image    string `json:"image"`
	Digest   string `json:"digest"`
	Platform string `json:"platform"`
}

// Resource — лимиты.
type Resource struct {
	CPUs        float64 `json:"cpus"`
	MemoryLimit string  `json:"memory_limit"`
	MemoryRes   string  `json:"memory_reservation,omitempty"`
	PidsLimit   int64   `json:"pids_limit"`
}

// EnvVar — переменная: либо значение, либо ссылка на секрет (никогда оба).
type EnvVar struct {
	Name      string  `json:"name"`
	Value     *string `json:"value,omitempty"`
	SecretRef string  `json:"secret_ref,omitempty"`
}

// Health — проверка живости.
type Health struct {
	Type            string `json:"type"` // http | tcp | heartbeat
	Path            string `json:"path,omitempty"`
	ExpectedStatus  int    `json:"expected_status,omitempty"`
	IntervalSeconds int    `json:"interval_seconds,omitempty"`
	TimeoutSeconds  int    `json:"timeout_seconds,omitempty"`
	Retries         int    `json:"retries,omitempty"`
	StartTimeout    int    `json:"start_timeout_seconds,omitempty"`
	MaxAgeSeconds   int    `json:"max_age_seconds,omitempty"`
}

// Network — сеть приложения.
type Network struct {
	InternalPort   int             `json:"internal_port"`
	Expose         bool            `json:"expose"`
	Egress         string          `json:"egress"`
	Host           bool            `json:"host,omitempty"`
	Domains        []string        `json:"domains,omitempty"`
	DependsOn      []Dependency    `json:"depends_on,omitempty"`
	PublishedPorts []PublishedPort `json:"published_ports,omitempty"`
}

// Dependency — зависимость продукта от другого продукта (требует гранта admin, IQD-NET-007).
type Dependency struct {
	Product string `json:"product"`
	Port    int    `json:"port"`
}

// PublishedPort — внешний порт (этап 2; принимается схемой, требует гранта port).
type PublishedPort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

// Volume — том.
type Volume struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	Mode   string `json:"mode"`
	Backup bool   `json:"backup,omitempty"`
}

// DB — база.
type DB struct {
	Mode           string    `json:"mode"` // bundled | external
	Engine         string    `json:"engine"`
	EngineVersion  string    `json:"engine_version,omitempty"`
	Image          string    `json:"image,omitempty"` // образ bundled БД (postgres:16-alpine по умолчанию)
	Resources      *Resource `json:"resources,omitempty"`
	URLEnv         string    `json:"url_env"`
	MigratorURLEnv string    `json:"migrator_url_env,omitempty"`
	// AppRole — какую роль bundled PostgreSQL получает приложение в url_env: app (по умолчанию,
	// только DML) или migrator (владелец БД; нужен сервисам, которые сами управляют схемами и
	// ролями, например aq-dereq). Для external БД оба URL совпадают.
	AppRole              string   `json:"app_role,omitempty"`  // app | migrator
	Lifecycle            string   `json:"lifecycle,omitempty"` // runner | app
	Files                string   `json:"files,omitempty"`
	RunnerImage          string   `json:"runner_image,omitempty"`
	RunnerDigest         string   `json:"runner_digest,omitempty"`
	TargetVersion        int      `json:"target_version"`
	MinCompatibleVersion int      `json:"min_compatible_version"`
	BackwardCompatible   bool     `json:"backward_compatible"`
	MigrateCommand       []string `json:"migrate_command,omitempty"`
	MigrateArgs          []string `json:"migrate_args,omitempty"`
	StatusCommand        []string `json:"status_command,omitempty"`
	MigrationsDir        string   `json:"migrations_dir,omitempty"`
	TimeoutSeconds       int      `json:"timeout_seconds,omitempty"`
	LockTimeoutMS        int      `json:"lock_timeout_ms,omitempty"`
}

// Process — дополнительный процесс.
type Process struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Command   []string `json:"command"`
	WritesDB  bool     `json:"writes_db"`
	Resources Resource `json:"resources"`
	Health    Health   `json:"healthcheck"`
}

// Action — фиксированная команда.
type Action struct {
	Name        string   `json:"name"`
	Component   string   `json:"component"`
	Command     []string `json:"command"`
	TimeoutSec  int      `json:"timeout_seconds,omitempty"`
	Destructive bool     `json:"destructive,omitempty"`
}

// Error — нарушение контракта с кодом (IQD-ERR-002).
type Error struct {
	Code   string `json:"code"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
	DocRef string `json:"doc_ref"`
}

// Parse читает манифест строго (неизвестные поля — ошибка, IQD-MAN-001).
func Parse(raw []byte) (Manifest, []Error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, []Error{{Code: "MANIFEST_INVALID", Field: "$", Reason: "некорректный JSON: " + err.Error(), DocRef: "IQD-MAN-001"}}
	}
	return m, Validate(m)
}

// Validate — семантические правила. Возвращает все нарушения сразу (IQD-ERR-003).
func Validate(m Manifest) []Error {
	var errs []Error
	add := func(code, field, reason, doc string) {
		errs = append(errs, Error{Code: code, Field: field, Reason: reason, DocRef: doc})
	}
	if m.APIVersion != APIVersion {
		add("MANIFEST_INVALID", "api_version", "ожидается "+APIVersion, "IQD-MAN-008")
	}
	if !nameRe.MatchString(m.ProductID) {
		add("MANIFEST_INVALID", "product_id", "имя по шаблону ^[a-z0-9][a-z0-9-]{0,61}[a-z0-9]$", "IQD-MAN-004")
	}
	if m.Version == "" || len(m.Version) > 64 {
		add("MANIFEST_INVALID", "version", "версия обязательна", "IQD-MAN-002")
	}
	switch m.Profile {
	case "stateless_web_api", "static_frontend", "worker_service", "stateless_with_external_db", "stateful_with_bundled_db":
	default:
		add("MANIFEST_INVALID", "profile", "неизвестный профиль "+m.Profile, "IQD-APP-001")
	}
	if m.Artifact.Image == "" || strings.ContainsAny(m.Artifact.Image, " \t\n") {
		add("MANIFEST_INVALID", "artifact.image", "имя образа обязательно", "IQD-MAN-003")
	}
	if !digestRe.MatchString(m.Artifact.Digest) {
		add("IMAGE_NOT_PINNED", "artifact.digest", "образ задаётся digest sha256:<64 hex>", "IQD-MAN-003")
	}
	if m.Artifact.Platform != "linux/amd64" && m.Artifact.Platform != "linux/arm64" {
		add("ARCH_MISMATCH", "artifact.platform", "поддерживается linux/amd64 или linux/arm64", "IQD-SCOPE-008")
	}
	// Ресурсы обязательны каждому контейнеру (IQD-RES-001).
	if m.Resources.CPUs <= 0 || m.Resources.CPUs > 16 {
		add("MANIFEST_INVALID", "resources.cpus", "cpus в диапазоне (0,16]", "IQD-RES-001")
	}
	limit, ok := parseBytes(m.Resources.MemoryLimit)
	if !ok || limit < 16<<20 || limit > 32<<30 {
		add("MANIFEST_INVALID", "resources.memory_limit", "memory_limit от 16M до 32G", "IQD-RES-001")
	}
	if m.Resources.MemoryRes != "" {
		res, ok := parseBytes(m.Resources.MemoryRes)
		if !ok || res > limit {
			add("MANIFEST_INVALID", "resources.memory_reservation", "reservation ≤ limit", "IQD-RES-001")
		}
	}
	if m.Resources.PidsLimit <= 0 || m.Resources.PidsLimit > 8192 {
		add("MANIFEST_INVALID", "resources.pids_limit", "pids_limit в (0,8192]", "IQD-RES-001")
	}
	// env: уникальные имена, ровно одно из value/secret_ref, секрет — своего продукта (IQD-MAN-005).
	seen := map[string]bool{}
	for i, e := range m.Env {
		f := fmt.Sprintf("env[%d].name", i)
		if !envRe.MatchString(e.Name) {
			add("MANIFEST_INVALID", f, "имя переменной по шаблону ^[A-Z][A-Z0-9_]*$", "IQD-MAN-004")
		}
		if seen[e.Name] {
			add("MANIFEST_INVALID", f, "дубликат имени "+e.Name, "IQD-MAN-001")
		}
		seen[e.Name] = true
		hasVal, hasRef := e.Value != nil, e.SecretRef != ""
		if hasVal == hasRef {
			add("MANIFEST_INVALID", f, "ровно одно из value или secret_ref", "IQD-MAN-005")
		}
		if hasRef {
			if !secretRe.MatchString(e.SecretRef) {
				add("MANIFEST_INVALID", f, "некорректный secret_ref", "IQD-MAN-004")
			} else if !strings.HasPrefix(e.SecretRef, m.ProductID+"/") {
				add("MANIFEST_INVALID", f, "secret_ref вне пространства продукта", "IQD-MAN-005")
			}
		}
		if hasVal && looksSecret(*e.Value) {
			add("MANIFEST_INVALID", f, "значение похоже на секрет; используйте secret_ref", "IQD-MAN-005")
		}
	}
	if m.Health.Type == "" {
		add("MANIFEST_INVALID", "healthcheck.type", "проверка живости обязательна", "IQD-APP-004")
	}
	if (m.Profile != "worker_service" && m.Profile != "static_frontend") && (m.Health.Type != "http" && m.Health.Type != "tcp") {
		add("MANIFEST_INVALID", "healthcheck.type", "для web-профиля нужен http или tcp", "IQD-APP-004")
	}
	if m.Network.Expose && m.Network.InternalPort <= 0 {
		add("MANIFEST_INVALID", "network.internal_port", "порт обязателен при expose", "IQD-MAN-001")
	}
	if m.Network.Egress != "none" && m.Network.Egress != "internet" {
		add("MANIFEST_INVALID", "network.egress", "egress: none | internet", "IQD-NET-005")
	}
	// IQD-NET-006: host network — прямой стек хоста без bridge/NAT. Разрешён только
	// операторским манифестом для сервисов с внешним HTTPS-egress; сочетания с
	// сетевыми зависимостями и port-mapping'ами невозможны конструктивно.
	if m.Network.Host {
		if m.Network.Egress != "internet" {
			add("MANIFEST_INVALID", "network.host", "network.host=true требует egress:internet", "IQD-NET-006")
		}
		if len(m.Network.DependsOn) > 0 {
			add("MANIFEST_INVALID", "network.host", "network.host несовместим с network.depends_on", "IQD-NET-006")
		}
		if len(m.Network.PublishedPorts) > 0 {
			add("MANIFEST_INVALID", "network.host", "network.host несовместим с network.published_ports", "IQD-NET-006")
		}
		if m.Network.Expose && m.Network.InternalPort <= 0 {
			add("MANIFEST_INVALID", "network.internal_port", "порт обязателен при expose", "IQD-MAN-001")
		}
	}
	seenDomains := map[string]bool{}
	for i, d := range m.Network.Domains {
		f := fmt.Sprintf("network.domains[%d]", i)
		if len(d) > 253 || !domainRe.MatchString(d) {
			add("MANIFEST_INVALID", f, "некорректный hostname", "IQD-MAN-004")
		}
		if seenDomains[d] {
			add("MANIFEST_INVALID", f, "дубликат домена "+d, "IQD-MAN-001")
		}
		seenDomains[d] = true
	}
	seenDeps := map[string]bool{}
	for i, dep := range m.Network.DependsOn {
		f := fmt.Sprintf("network.depends_on[%d]", i)
		if !nameRe.MatchString(dep.Product) {
			add("MANIFEST_INVALID", f+".product", "некорректный product", "IQD-MAN-004")
		}
		if dep.Product == m.ProductID {
			add("MANIFEST_INVALID", f+".product", "зависимость от самого себя запрещена", "IQD-NET-007")
		}
		if dep.Port < 1 || dep.Port > 65535 {
			add("MANIFEST_INVALID", f+".port", "порт 1..65535", "IQD-MAN-001")
		}
		key := fmt.Sprintf("%s:%d", dep.Product, dep.Port)
		if seenDeps[key] {
			add("MANIFEST_INVALID", f, "дубликат зависимости "+key, "IQD-MAN-001")
		}
		seenDeps[key] = true
	}
	for i, pp := range m.Network.PublishedPorts {
		f := fmt.Sprintf("network.published_ports[%d]", i)
		if pp.Port < 1024 || pp.Port > 65535 {
			add("MANIFEST_INVALID", f+".port", "порт 1024..65535", "IQD-NET-001")
		}
		if pp.Protocol != "tcp" && pp.Protocol != "udp" {
			add("MANIFEST_INVALID", f+".protocol", "протокол tcp | udp", "IQD-MAN-001")
		}
	}
	if m.DB != nil {
		if m.DB.Mode != "bundled" && m.DB.Mode != "external" {
			add("MANIFEST_INVALID", "db.mode", "bundled | external", "IQD-MAN-009")
		}
		if m.DB.Engine != "postgres" && m.DB.Engine != "sqlite" {
			add("MANIFEST_INVALID", "db.engine", "postgres | sqlite", "IQD-DB-001")
		}
		if m.DB.Lifecycle != "" && m.DB.Lifecycle != "runner" && m.DB.Lifecycle != "app" {
			add("UNSUPPORTED_LIFECYCLE", "db.lifecycle", "runner | app", "ADR-106")
		}
		if m.DB.Lifecycle == "app" {
			// В режиме app миграции выполняет контейнер приложения: runner_image не нужен,
			// нужен каталог миграций внутри артефакта (ADR-106).
			if m.DB.MigrationsDir == "" {
				add("MANIFEST_INVALID", "db.migrations_dir", "для lifecycle=app нужен migrations_dir", "ADR-106")
			}
		}
		if m.DB.URLEnv != "" && seen[m.DB.URLEnv] {
			add("MANIFEST_INVALID", "db.url_env", "url_env пересекается с env", "IQD-MAN-009")
		}
		if m.DB.MigratorURLEnv != "" && seen[m.DB.MigratorURLEnv] {
			add("MANIFEST_INVALID", "db.migrator_url_env", "migrator_url_env пересекается с env", "IQD-MAN-009")
		}
		if m.DB.URLEnv != "" && m.DB.MigratorURLEnv != "" && m.DB.URLEnv == m.DB.MigratorURLEnv {
			add("MANIFEST_INVALID", "db.migrator_url_env", "migrator_url_env совпадает с url_env", "IQD-MAN-009")
		}
		if m.DB.AppRole != "" && m.DB.AppRole != "app" && m.DB.AppRole != "migrator" {
			add("MANIFEST_INVALID", "db.app_role", "app | migrator", "IQD-MAN-009")
		}
		if m.DB.AppRole == "migrator" && m.DB.Mode != "bundled" {
			add("MANIFEST_INVALID", "db.app_role", "app_role=migrator допустим только для bundled", "IQD-MAN-009")
		}
		if m.DB.AppRole == "migrator" && m.DB.URLEnv == "" {
			add("MANIFEST_INVALID", "db.url_env", "для app_role=migrator нужен url_env", "IQD-MAN-009")
		}
		if m.DB.Resources != nil {
			r := *m.DB.Resources
			if r.CPUs <= 0 || r.CPUs > 16 {
				add("MANIFEST_INVALID", "db.resources.cpus", "cpus в диапазоне (0,16]", "IQD-RES-001")
			}
			lim, ok := parseBytes(r.MemoryLimit)
			if !ok || lim < 16<<20 || lim > 32<<30 {
				add("MANIFEST_INVALID", "db.resources.memory_limit", "memory_limit от 16M до 32G", "IQD-RES-001")
			}
			if r.MemoryRes != "" {
				res, ok := parseBytes(r.MemoryRes)
				if !ok || res > lim {
					add("MANIFEST_INVALID", "db.resources.memory_reservation", "reservation ≤ limit", "IQD-RES-001")
				}
			}
			if r.PidsLimit <= 0 || r.PidsLimit > 8192 {
				add("MANIFEST_INVALID", "db.resources.pids_limit", "pids_limit в (0,8192]", "IQD-RES-001")
			}
		}
		if m.DB.MinCompatibleVersion > m.DB.TargetVersion {
			add("MANIFEST_INVALID", "db.min_compatible_version", "min ≤ target", "IQD-DB-004")
		}
		if m.Profile == "stateless_web_api" && m.DB != nil {
			add("PROFILE_CHANGE_DENIED", "profile", "stateless_web_api не имеет БД", "IQD-APP-003")
		}
	}
	// Запрещённые опции (IQD-MAN-006).
	if len(m.Volumes) > 0 {
		for i, v := range m.Volumes {
			if !strings.HasPrefix(v.Target, "/") || strings.Contains(v.Target, "..") || v.Target == "/" {
				add("FORBIDDEN_OPTION", fmt.Sprintf("volumes[%d].target", i), "недопустимый путь", "IQD-SEC-007")
			}
		}
	}
	if m.Profile == "stateless_web_api" && len(m.Volumes) > 0 {
		add("FORBIDDEN_OPTION", "volumes", "stateless не имеет постоянных томов", "IQD-APP-003")
	}
	// Процессы: уникальные имена.
	pseen := map[string]bool{}
	for i, p := range m.Processes {
		if !nameRe.MatchString(p.Name) || pseen[p.Name] {
			add("MANIFEST_INVALID", fmt.Sprintf("processes[%d].name", i), "некорректное или повторное имя", "IQD-MAN-004")
		}
		pseen[p.Name] = true
		if len(p.Command) == 0 {
			add("MANIFEST_INVALID", fmt.Sprintf("processes[%d].command", i), "команда обязательна", "IQD-EXT-001")
		}
	}
	return errs
}

// AppUser — UID:GID, под которым приложение пишет в тома. По умолчанию 65534:65534 (nobody):
// каталог тома создаётся контейнером и переиспользуется между слотами (IQD-VOL-002).
func (m Manifest) AppUser() string {
	if m.User != "" {
		return m.User
	}
	return "65534:65534"
}

// Hash — канонический хэш релиза (SHA-256 канонического JSON, IQD-MAN-002).
// Канонический JSON: encoding/json сортирует ключи map; структура сериализуется областью видимости
// используем повторную сериализацию в map.
func Hash(m Manifest) (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	var anyv any
	if err := json.Unmarshal(raw, &anyv); err != nil {
		return "", err
	}
	canon, err := json.Marshal(anyv) // encoding/json сортирует ключи map
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

func looksSecret(v string) bool {
	if len(v) < 20 {
		return false
	}
	l := strings.ToLower(v)
	for _, p := range []string{"sk_", "pk_live", "-----begin", "password=", "secret=", "token=", "bearer "} {
		if strings.Contains(l, p) {
			return true
		}
	}
	return false
}

func parseBytes(s string) (int64, bool) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, false
	}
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
	if _, err := fmt.Sscan(s, &n); err != nil || n <= 0 {
		return 0, false
	}
	return n * mult, true
}
