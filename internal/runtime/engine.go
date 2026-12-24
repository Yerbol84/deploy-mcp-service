// Package runtime — исполнение выкладки: сети продукта, контейнеры-слоты, health, журнал шагов.
// Все мутации идут через ledger-журнал ДО действия (IQD-DEP-003) и через docker-драйвер.
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
	"github.com/aqplatform/iqdeploymcp/internal/secrets"
)

// Engine — исполнитель операций.
type Engine struct {
	D       *docker.Client
	L       *ledger.Ledger
	S       *secrets.Store
	DataDir string
	// SelfContainer — id/hostname контейнера исполнителя, чтобы подключать его к сетям продуктов.
	SelfContainer string
	// HostLoopback — адрес, под которым исполнитель видит опубликованные порты хоста.
	HostLoopback string
	// gatewayIP/gatewayOnce — кэш host-gateway для host-network продуктов (Work 013).
	gatewayOnce sync.Once
	gatewayIP   string
	// statsMu/statsCache — кэш one-shot статистики контейнеров для дашборда (TTL 2 с, ADR-116).
	statsMu    sync.Mutex
	statsCache map[string]statsEntry
}

// New создаёт движок.
func New(d *docker.Client, l *ledger.Ledger, s *secrets.Store, dataDir string) *Engine {
	self := ""
	host := "127.0.0.1"
	if platform.IsContainer() {
		// Внутри контейнера: имя хоста = id контейнера, а порты хоста — на host.docker.internal.
		self, _ = os.Hostname()
		host = "host.docker.internal"
	}
	return &Engine{D: d, L: l, S: s, DataDir: dataDir, SelfContainer: self, HostLoopback: host}
}

// Connectivity — состояние docker.
func (e *Engine) Ping(ctx context.Context) error { return e.D.Ping(ctx) }

// Slot — имя слота: a или b.
type Slot string

const (
	SlotA Slot = "a"
	SlotB Slot = "b"
)

// Other — противоположный слот.
func (s Slot) Other() Slot {
	if s == SlotA {
		return SlotB
	}
	return SlotA
}

func containerName(product, env string, slot Slot) string {
	return fmt.Sprintf("iqd-%s-%s-%s", product, env, slot)
}

func edgeNet(product string) string { return "iqd_" + product + "_edge" }
func intNet(product string) string  { return "iqd_" + product + "_int" }

// EnsureNetworks создаёт сети продукта (IQD-NET-002) и подключает к edge исполнителя,
// чтобы он мог проверять здоровье кандидата (аналог Caddy, который тоже входит в edge).
func (e *Engine) EnsureNetworks(ctx context.Context, product string) error {
	labels := map[string]string{"iqd.managed": "true", "iqd.product": product}
	if err := e.D.EnsureNetwork(ctx, docker.NetworkSpec{Name: edgeNet(product), Labels: labels}); err != nil {
		return err
	}
	if err := e.D.EnsureNetwork(ctx, docker.NetworkSpec{Name: intNet(product), Internal: true, Labels: labels}); err != nil {
		return err
	}
	if e.SelfContainer != "" {
		// Идемпотентно; ошибка «already exists» проглатывается драйвером.
		if err := e.D.ConnectNetwork(ctx, edgeNet(product), e.SelfContainer); err != nil {
			return fmt.Errorf("runtime: подключение исполнителя к %s: %w", edgeNet(product), err)
		}
	}
	return nil
}

// ActiveSlot определяет, какой слот сейчас обслуживает трафик, по записи продукта.
func (e *Engine) ActiveSlot(ctx context.Context, product, env string) (Slot, string, error) {
	var releaseID string
	err := e.L.DB().QueryRowContext(ctx,
		`SELECT coalesce(active_release_id,'') FROM products WHERE product_id=?`, product).Scan(&releaseID)
	if err != nil {
		return "", "", nil
	}
	if releaseID == "" {
		return "", "", err
	}
	var slot string
	_ = e.L.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='active_slot' AND key=?`,
		product+"/"+env).Scan(&slot)
	if slot == "" {
		return "", releaseID, nil
	}
	return Slot(slot), releaseID, nil
}

// ContainerPort — порт, который слушает контейнер (для health).
func ContainerPort(m manifest.Manifest) int {
	if m.Network.InternalPort > 0 {
		return m.Network.InternalPort
	}
	return 8080
}

// WaitHealthy опрашивает healthcheck кандидата. Для http — прямой запрос к IP контейнера,
// для tcp — dial, для heartbeat — статус docker health (если объявлен в образе).
// Host-network продукты (Work 013, IQD-NET-006) проверяются через host-gateway,
// т.к. у контейнера нет IP в bridge-сетях, а приложение слушает 0.0.0.0 на хосте.
func (e *Engine) WaitHealthy(ctx context.Context, containerID string, m manifest.Manifest, published string, appPort int) error {
	timeout := time.Duration(m.Health.StartTimeout) * time.Second
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	interval := time.Duration(m.Health.IntervalSeconds) * time.Second
	if interval <= 0 {
		interval = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	port := appPort
	if port <= 0 {
		port = ContainerPort(m)
	}
	path := m.Health.Path
	if path == "" {
		path = "/healthz"
	}
	expect := m.Health.ExpectedStatus
	if expect == 0 {
		expect = 200
	}
	var last string
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ct, err := e.D.Inspect(ctx, containerID)
		if err != nil {
			return err
		}
		if !ct.State.Running {
			return fmt.Errorf("runtime: контейнер завершился (exit %d)", ct.State.ExitCode)
		}
		if m.Health.Type == "heartbeat" {
			if ct.State.Health != nil && ct.State.Health.Status == "healthy" {
				return nil
			}
			last = "heartbeat: " + healthStatus(ct)
		} else if !platform.ContainerIPReachable() {
			// Windows-native executor (IQD-WIN-013): IP контейнера из WSL2 VM недостижим.
			// 1) published-порт на loopback хоста; 2) разовый probe-контейнер в edge-сети продукта.
			if hp := hostPort(published); hp != 0 {
				if err := probe(ctx, m.Health.Type, e.HostLoopback, hp, path, expect); err == nil {
					return nil
				} else {
					last = err.Error()
				}
			} else if err := e.probeViaContainer(ctx, m, containerID, port, path, expect); err == nil {
				return nil
			} else {
				last = err.Error()
			}
			if ct.State.Health != nil && ct.State.Health.Status == "healthy" {
				return nil
			}
		} else {
			probeHost, probePort := containerIP(ct), port
			if m.Network.Host {
				probeHost, probePort = e.hostGatewayIP(ctx), appPort
			}
			if probeHost == "" {
				last = "нет IP в сети"
			} else if err := probe(ctx, m.Health.Type, probeHost, probePort, path, expect); err == nil {
				return nil
			} else {
				last = err.Error()
				// Хост исполнителя может не видеть bridge-сеть; пробуем опубликованный порт.
				if hp := hostPort(published); hp != 0 {
					if err := probe(ctx, m.Health.Type, e.HostLoopback, hp, path, expect); err == nil {
						return nil
					} else {
						last += "; " + err.Error()
					}
				}
			}
			// Fallback: если образ объявляет собственный HEALTHCHECK, уважаем его.
			if ct.State.Health != nil && ct.State.Health.Status == "healthy" {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("runtime: HEALTHCHECK_TIMEOUT: %s", last)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func healthStatus(ct docker.Container) string {
	if ct.State.Health == nil {
		return "нет healthcheck в образе"
	}
	return ct.State.Health.Status
}

func containerIP(ct docker.Container) string {
	for _, n := range ct.NetworkSettings.Networks {
		if n.IPAddress != "" {
			return n.IPAddress
		}
	}
	return ""
}

func hostPort(binding string) int {
	_, p, ok := strings.Cut(binding, ":")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(p)
	if err != nil {
		return 0
	}
	return n
}

func probe(ctx context.Context, kind, ip string, port int, path string, expect int) error {
	addr := net.JoinHostPort(ip, fmt.Sprint(port))
	if kind == "tcp" {
		c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		return c.Close()
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != expect {
		return fmt.Errorf("health: статус %d, ожидался %d", resp.StatusCode, expect)
	}
	return nil
}

// BuildEnv собирает env контейнера: обычные значения + секреты (значения не логируются).
func (e *Engine) BuildEnv(ctx context.Context, m manifest.Manifest, overrides map[string]string) ([]string, error) {
	return e.BuildEnvPinned(ctx, m, overrides, nil)
}

// BuildEnvPinned — как BuildEnv, но версии секретов фиксированы на операцию (IQD-SEC-010).
// pins[ref] задаёт версию; nil → последняя действующая.
func (e *Engine) BuildEnvPinned(ctx context.Context, m manifest.Manifest, overrides map[string]string, pins map[string]int) ([]string, error) {
	env := []string{"IQD_PRODUCT=" + m.ProductID}
	for _, v := range m.Env {
		if v.Value != nil {
			env = append(env, v.Name+"="+*v.Value)
			continue
		}
		if o, ok := overrides[v.Name]; ok {
			env = append(env, v.Name+"="+o)
			continue
		}
		pinned, hasPin := pins[v.SecretRef]
		ver := pinned
		var err error
		if !hasPin {
			ver, err = e.S.Latest(ctx, v.SecretRef)
		}
		if errors.Is(err, ledger.ErrNotFound) {
			return nil, fmt.Errorf("SECRET_MISSING: %s", v.SecretRef)
		}
		if err != nil {
			return nil, err
		}
		val, err := e.S.Get(ctx, v.SecretRef, ver)
		if err != nil {
			return nil, err
		}
		env = append(env, v.Name+"="+val)
	}
	// Переопределения, не объявленные в манифесте (например IQD_TARGET_SCHEMA_VERSION для мигратора).
	// Объявленные переменные уже учтены выше; секреты сюда не попадают (это не их поле).
	for k, v := range overrides {
		if !declaredEnv(m, k) {
			env = append(env, k+"="+v)
		}
	}
	return env, nil
}

func declaredEnv(m manifest.Manifest, name string) bool {
	for _, v := range m.Env {
		if v.Name == name {
			return true
		}
	}
	return false
}

// Volumes объявленные в манифесте.
func volumeNames(m manifest.Manifest) []string {
	var out []string
	for _, v := range m.Volumes {
		out = append(out, v.Name)
	}
	if m.DB != nil && m.DB.Mode == "bundled" && m.DB.Engine == "sqlite" {
		out = append(out, "db")
	}
	return out
}

// EnsureVolume создаёт именованный том продукта (IQD-VOL-001) и возвращает имя.
func (e *Engine) EnsureVolume(ctx context.Context, product, env, name string) string {
	return fmt.Sprintf("iqd_%s_%s_%s", product, env, name)
}

// PortBinding выделяет loopback-порт для слота. 18000+ — диапазон IQD.
func PortBinding(product string, slot Slot) string {
	h := 0
	for _, r := range product {
		h = (h*31 + int(r)) % 1000
	}
	base := 18000 + h
	if slot == SlotB {
		base += 500
	}
	return fmt.Sprintf("127.0.0.1:%d", base)
}

// HostPortBinding — порт, который host-network продукт слушает напрямую на хосте
// (Work 013, IQD-NET-006). Диапазон 20000+ отделён от loopback-маппингов
// 18000–19499, чтобы исключить EADDRINUSE между 0.0.0.0-биндингом host-продукта
// и docker-proxy других продуктов.
func HostPortBinding(product string, slot Slot) int {
	h := 0
	for _, r := range product {
		h = (h*31 + int(r)) % 500
	}
	base := 20000 + h
	if slot == SlotB {
		base += 500
	}
	return base
}

// hostGatewayIP — адрес хоста, под которым контейнеры (Caddy, executor) достигают
// host-network продукт: gateway сети bridge. Кэшируется на движок.
func (e *Engine) hostGatewayIP(ctx context.Context) string {
	e.gatewayOnce.Do(func() {
		ip := ""
		if e.D != nil {
			ip, _ = e.D.NetworkGateway(ctx, "bridge")
		}
		if ip == "" {
			ip = "172.17.0.1"
		}
		e.gatewayIP = ip
	})
	return e.gatewayIP
}

// Journal записывает намерение/результат шага (IQD-DEP-003).
func (e *Engine) Journal(ctx context.Context, opID, step, phase string, detail any) error {
	raw := "{}"
	if detail != nil {
		if b, err := marshal(detail); err == nil {
			raw = string(b)
		}
	}
	_, err := e.L.DB().ExecContext(ctx, `INSERT INTO operation_journal(operation_id,step,phase,detail_json,at)
		VALUES(?,?,?,?,?)`, opID, step, phase, raw, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// Step — выполнение шага с журналом: intent → действие → done/failed.
func (e *Engine) Step(ctx context.Context, opID, name string, fn func() error) error {
	if err := e.Journal(ctx, opID, name, "intent", nil); err != nil {
		return fmt.Errorf("runtime: журнал недоступен: %w", err) // fail-closed
	}
	if err := fn(); err != nil {
		_ = e.Journal(ctx, opID, name, "failed", map[string]string{"error": err.Error()})
		return err
	}
	return e.Journal(ctx, opID, name, "done", nil)
}

func marshal(v any) ([]byte, error) { return json.Marshal(v) }

// RemoveContainerSoft удаляет контейнер силой (в т.ч. остановленный/рестартящийся),
// не роняя операцию при отсутствии.
func (e *Engine) RemoveContainerSoft(ctx context.Context, name string) {
	if name == "" {
		return
	}
	if ct, err := e.D.Inspect(ctx, name); err == nil && ct.State.Running {
		_ = e.D.Stop(ctx, ct.ID, 5)
	}
	_ = e.D.ForceRemove(ctx, name)
}

// StopOld останавливает слот после переключения.
func (e *Engine) StopOld(ctx context.Context, product, env string, slot Slot) error {
	name := containerName(product, env, slot)
	ct, err := e.D.Inspect(ctx, name)
	if docker.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !ct.State.Running {
		return nil
	}
	return e.D.Stop(ctx, ct.ID, 30)
}

// ContainerName — имя контейнера слота (для логов и UI).
func ContainerName(product, env string, slot Slot) string { return containerName(product, env, slot) }

// TrimHash — короткая форма digest для UI.
func TrimHash(d string) string {
	if len(d) > 19 {
		return d[:19]
	}
	return strings.TrimPrefix(d, "")
}
