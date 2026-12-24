package ingress

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
)

// Manager управляет контейнером iqd-edge (Caddy) и его конфигурацией из ledger.
type Manager struct {
	D       *docker.Client
	L       *ledger.Ledger
	DataDir string
	// Image — образ Caddy (env IQD_CADDY_IMAGE; по умолчанию caddy:2.8-alpine, IQD-MNT-007).
	Image string
	// Listen — адрес публикации на loopback хоста (по умолчанию 127.0.0.1:18080).
	Listen string
}

// NewManager создаёт менеджер с настройками из окружения.
func NewManager(d *docker.Client, l *ledger.Ledger, dataDir string) *Manager {
	img := os.Getenv("IQD_CADDY_IMAGE")
	if img == "" {
		img = DefaultCaddyImage
	}
	listen := os.Getenv("IQD_CADDY_LISTEN")
	if listen == "" {
		listen = DefaultListen
	}
	return &Manager{D: d, L: l, DataDir: dataDir, Image: img, Listen: listen}
}

func (m *Manager) image() string {
	if m.Image != "" {
		return m.Image
	}
	return DefaultCaddyImage
}

func (m *Manager) listen() string {
	if m.Listen != "" {
		return m.Listen
	}
	return DefaultListen
}

// CaddyDir — каталог конфигурации Caddy (локальная копия для аудита/статуса).
func (m *Manager) CaddyDir() string { return filepath.Join(m.DataDir, "edge", "caddy") }

// CaddyfilePath — путь Caddyfile на хосте/в томе данных.
func (m *Manager) CaddyfilePath() string { return filepath.Join(m.CaddyDir(), "Caddyfile") }

// RunDir — каталог unix-socket admin API Caddy (локальный).
func (m *Manager) RunDir() string { return filepath.Join(m.DataDir, "edge", "run") }

// FlagsDir — флаги техработ (локальный).
func (m *Manager) FlagsDir() string { return filepath.Join(m.DataDir, "flags") }

// PagesDir — страницы техработ (локальный).
func (m *Manager) PagesDir() string { return filepath.Join(m.DataDir, "pages") }

func (m *Manager) prepareDirs() error {
	for _, d := range []string{m.CaddyDir(), m.RunDir(), m.FlagsDir(), m.PagesDir()} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// Disabled — Caddy отключён администратором (`iqd cli edge caddy off`).
func (m *Manager) Disabled(ctx context.Context) bool {
	if m.L == nil {
		return false
	}
	var v string
	if err := m.L.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='edge' AND key='caddy_enabled'`).Scan(&v); err != nil {
		return false
	}
	return v == "0"
}

func (m *Manager) ensureImage(ctx context.Context) error {
	if _, err := m.D.InspectImage(ctx, m.image()); err == nil {
		return nil
	} else if !docker.IsNotFound(err) {
		return err
	}
	if err := m.D.Pull(ctx, m.image()); err != nil {
		return fmt.Errorf("ingress: pull %s: %w", m.image(), err)
	}
	return nil
}

func uniqueProducts(sites []Site) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range sites {
		if !seen[s.Product] {
			seen[s.Product] = true
			out = append(out, s.Product)
		}
	}
	sort.Strings(out)
	return out
}

func edgeNetwork(product string) string { return "iqd_" + product + "_edge" }

// runtimeFiles собирает файлы для копирования в контейнер iqd-edge. Конфигурация и
// страницы доставляются через Docker Engine API (архив), а не bind-монтированием с хоста:
// executor сам работает в контейнере, и путь /var/lib/iqd на хосте не существует.
func (m *Manager) runtimeFiles(configName, content string, pages map[string][]byte, flags []string) map[string][]byte {
	files := map[string][]byte{
		"etc/caddy/" + configName: []byte(content),
		"run/caddy/":              nil,
		"srv/iqd/flags/":          nil,
		"srv/iqd/pages/":          nil,
	}
	// Флаги выключения/техработ: flags/<product>.on → /srv/iqd/flags/<product>.on (ADR-115).
	for _, p := range flags {
		files["srv/iqd/flags/"+p+".on"] = []byte("1\n")
	}
	for p, raw := range pages {
		files["srv/iqd/pages/"+p+"/maintenance.html"] = raw
	}
	return files
}

// Ensure генерирует Caddyfile из ledger, валидирует и применяет его, запускает iqd-edge
// при необходимости и подключает Caddy к edge-сетям продуктов (идемпотентно).
// Если администратор выключил Caddy (`edge caddy off`), сверка ничего не делает.
func (m *Manager) Ensure(ctx context.Context) error {
	if m.Disabled(ctx) {
		return nil
	}
	sites, err := LoadSites(ctx, m.L)
	if err != nil {
		return err
	}
	content := GenerateCaddyfile(sites)
	if err := m.prepareDirs(); err != nil {
		return err
	}
	pages := map[string][]byte{}
	flags := []string{}
	for _, p := range uniqueProducts(sites) {
		if err := m.EnsurePage(ctx, p, "", ""); err != nil {
			return err
		}
		if raw, err := os.ReadFile(filepath.Join(m.PagesDir(), p, "maintenance.html")); err == nil {
			pages[p] = raw
		}
		if m.HasFlag(p) {
			flags = append(flags, p)
		}
	}
	ct, inspectErr := m.D.Inspect(ctx, CaddyContainerName)
	exists := inspectErr == nil
	if inspectErr != nil && !docker.IsNotFound(inspectErr) {
		return inspectErr
	}
	if !exists && len(sites) == 0 {
		return nil // не поднимаем Caddy, пока нет ни одного домена
	}
	if err := m.ensureImage(ctx); err != nil {
		return err
	}
	if !exists {
		if err := m.validateContent(ctx, content); err != nil {
			return err
		}
		if err := m.createAndStart(ctx, content, pages, flags); err != nil {
			return err
		}
	} else {
		if !ct.State.Running {
			if err := m.D.Start(ctx, CaddyContainerName); err != nil {
				return err
			}
		}
		if err := m.applyUpdate(ctx, content, pages, flags); err != nil {
			return err
		}
	}
	if err := os.WriteFile(m.CaddyfilePath(), []byte(content), 0o644); err != nil {
		return err
	}
	for _, p := range uniqueProducts(sites) {
		netName := edgeNetwork(p)
		if err := m.D.EnsureNetwork(ctx, docker.NetworkSpec{Name: netName,
			Labels: map[string]string{"iqd.managed": "true", "iqd.product": p}}); err != nil {
			return fmt.Errorf("ingress: сеть %s: %w", netName, err)
		}
		if err := m.D.ConnectNetwork(ctx, netName, CaddyContainerName); err != nil {
			return fmt.Errorf("ingress: подключение Caddy к %s: %w", netName, err)
		}
	}
	return nil
}

// applyUpdate обновляет конфиг и страницы уже существующего контейнера: новый файл
// проверяется `caddy validate`, подменяется атомарно через mv и применяется reload (IQD-DEP-006).
func (m *Manager) applyUpdate(ctx context.Context, content string, pages map[string][]byte, flags []string) error {
	old, oldErr := os.ReadFile(m.CaddyfilePath())
	// Снимаем прежние флаги: снятый флаг должен исчезнуть из контейнера, а не остаться навсегда.
	_, _, _ = m.D.Exec(ctx, CaddyContainerName, []string{"sh", "-c", "rm -f " + FlagsDirInside + "/*.on"}, nil)
	if err := m.D.CopyToContainer(ctx, CaddyContainerName, "/",
		m.runtimeFiles("Caddyfile.new", content, pages, flags)); err != nil {
		return err
	}
	out, code, err := m.D.Exec(ctx, CaddyContainerName,
		[]string{"caddy", "validate", "--config", "/etc/caddy/Caddyfile.new", "--adapter", "caddyfile"}, nil)
	if err != nil || code != 0 {
		_, _, _ = m.D.Exec(ctx, CaddyContainerName, []string{"rm", "-f", "/etc/caddy/Caddyfile.new"}, nil)
		return fmt.Errorf("ingress: caddy validate: %v %s", err, strings.TrimSpace(out))
	}
	if _, code, err := m.D.Exec(ctx, CaddyContainerName,
		[]string{"mv", "/etc/caddy/Caddyfile.new", "/etc/caddy/Caddyfile"}, nil); err != nil || code != 0 {
		return fmt.Errorf("ingress: замена Caddyfile: %v (код %d)", err, code)
	}
	if err := m.reload(ctx); err != nil {
		if oldErr == nil {
			if cerr := m.D.CopyToContainer(ctx, CaddyContainerName, "/",
				m.runtimeFiles("Caddyfile.restore", string(old), pages, flags)); cerr == nil {
				_, _, _ = m.D.Exec(ctx, CaddyContainerName,
					[]string{"mv", "/etc/caddy/Caddyfile.restore", "/etc/caddy/Caddyfile"}, nil)
				_ = m.reload(ctx)
			}
		}
		return err
	}
	return nil
}

func (m *Manager) reload(ctx context.Context) error {
	out, code, err := m.D.Exec(ctx, CaddyContainerName,
		[]string{"caddy", "reload", "--config", CaddyfileInside, "--adapter", "caddyfile",
			"--address", "unix//run/caddy/admin.sock"}, nil)
	if err != nil || code != 0 {
		return fmt.Errorf("ingress: caddy reload: %v %s", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *Manager) createAndStart(ctx context.Context, content string, pages map[string][]byte, flags []string) error {
	spec := docker.ContainerSpec{
		Name:  CaddyContainerName,
		Image: m.image(),
		Ports: map[string]string{"8080/tcp": m.listen()},
		Labels: map[string]string{
			"iqd.managed": "true", "iqd.role": "edge", "iqd.edge": "caddy",
		},
		CPUs:              0.25,
		Memory:            128 << 20,
		MemoryReservation: 64 << 20,
		PidsLimit:         128,
		StopGrace:         10,
		// Бинарник caddy в официальном образе имеет file capability cap_net_bind_service:
		// без неё в bounding set exec падает с EPERM (CapDrop=ALL у всех контейнеров IQD).
		CapAdd: []string{"NET_BIND_SERVICE"},
	}
	id, err := m.D.CreateContainer(ctx, spec)
	if err != nil {
		return err
	}
	if err := m.D.CopyToContainer(ctx, id, "/", m.runtimeFiles("Caddyfile", content, pages, flags)); err != nil {
		_ = m.D.ForceRemove(ctx, CaddyContainerName)
		return err
	}
	if err := m.D.Start(ctx, id); err != nil {
		_ = m.D.ForceRemove(ctx, CaddyContainerName)
		return err
	}
	return nil
}

// validateContent проверяет Caddyfile разовым контейнером caddy validate (IQD-DEP-006/MNT-007).
func (m *Manager) validateContent(ctx context.Context, content string) error {
	name := "iqd-caddy-validate"
	_ = m.D.ForceRemove(ctx, name)
	spec := docker.ContainerSpec{
		Name:       name,
		Image:      m.image(),
		Entrypoint: []string{"caddy"},
		Cmd:        []string{"validate", "--config", CaddyfileInside, "--adapter", "caddyfile"},
		OneShot:    true,
		Labels:     map[string]string{"iqd.managed": "true", "iqd.role": "caddy-validate"},
		CapAdd:     []string{"NET_BIND_SERVICE"},
	}
	id, err := m.D.CreateContainer(ctx, spec)
	if err != nil {
		return err
	}
	defer m.D.ForceRemove(ctx, name)
	if err := m.D.CopyToContainer(ctx, id, "/", map[string][]byte{"etc/caddy/Caddyfile": []byte(content)}); err != nil {
		return err
	}
	if err := m.D.Start(ctx, id); err != nil {
		return err
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		ct, err := m.D.Inspect(ctx, name)
		if err != nil {
			return err
		}
		if !ct.State.Running {
			if ct.State.ExitCode == 0 {
				return nil
			}
			logs, _ := m.D.Logs(ctx, name, 50, 32<<10)
			return fmt.Errorf("ingress: caddy validate: exit %d: %s", ct.State.ExitCode, strings.TrimSpace(string(logs)))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("ingress: caddy validate: таймаут")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Stop останавливает и удаляет контейнер iqd-edge (Caddy).
func (m *Manager) Stop(ctx context.Context) error {
	return m.D.ForceRemove(ctx, CaddyContainerName)
}

// Status — состояние Caddy-контейнера и число маршрутов.
func (m *Manager) Status(ctx context.Context) (map[string]any, error) {
	sites, err := LoadSites(ctx, m.L)
	if err != nil {
		return nil, err
	}
	disabled := m.Disabled(ctx)
	st := map[string]any{
		"container": CaddyContainerName, "image": m.image(), "listen": m.listen(),
		"config_path": m.CaddyfilePath(), "sites": len(sites), "enabled": false,
		"disabled": disabled, "running": false,
	}
	if _, err := os.Stat(m.CaddyfilePath()); err == nil {
		st["config_present"] = true
	}
	ct, err := m.D.Inspect(ctx, CaddyContainerName)
	if err == nil {
		st["running"] = ct.State.Running
		st["enabled"] = ct.State.Running && !disabled
		st["status"] = ct.State.Status
	} else if !docker.IsNotFound(err) {
		return nil, err
	}
	return st, nil
}

// EnsurePage кладёт страницу техработ продукта в pages/<product>/maintenance.html.
// Приоритет: владельческая страница (custom.html) → артефакт релиза (maintenance_page_path)
// → уже лежащая страница → самодостаточный fallback (IQD-MNT-002/003/004, ADR-115).
func (m *Manager) EnsurePage(ctx context.Context, product, imageRef, artifactPath string) error {
	dir := filepath.Join(m.PagesDir(), product)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(dir, "maintenance.html")
	if custom, ok := m.CustomPage(product); ok {
		return os.WriteFile(dest, []byte(RenderOwnerDisabledPage(product, custom)), 0o644)
	}
	if artifactPath != "" && imageRef != "" {
		if m.extractPage(ctx, product, imageRef, artifactPath, dest) {
			return nil
		}
	}
	if _, err := os.Stat(dest); err == nil {
		return nil
	}
	return os.WriteFile(dest, []byte(FallbackMaintenanceHTML), 0o644)
}

func (m *Manager) extractPage(ctx context.Context, product, imageRef, artifactPath, dest string) bool {
	name := "iqd-page-" + product
	_ = m.D.ForceRemove(ctx, name)
	spec := docker.ContainerSpec{
		Name:       name,
		Image:      imageRef,
		Entrypoint: []string{"cat", artifactPath},
		OneShot:    true,
		Labels:     map[string]string{"iqd.managed": "true", "iqd.product": product, "iqd.role": "page"},
	}
	if _, err := m.D.CreateContainer(ctx, spec); err != nil {
		return false
	}
	defer m.D.ForceRemove(ctx, name)
	if err := m.D.Start(ctx, name); err != nil {
		return false
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		ct, err := m.D.Inspect(ctx, name)
		if err != nil {
			return false
		}
		if !ct.State.Running {
			if ct.State.ExitCode != 0 {
				return false
			}
			logs, err := m.D.Logs(ctx, name, 500, 300<<10)
			if err != nil || len(logs) == 0 || len(logs) > 256<<10 {
				return false
			}
			return os.WriteFile(dest, logs, 0o644) == nil
		}
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// FallbackMaintenanceHTML — самодостаточная страница заглушки (без скриптов/внешних ресурсов).
const FallbackMaintenanceHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Service temporarily unavailable</title>
<style>
body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;background:#0f172a;color:#e2e8f0;
display:flex;align-items:center;justify-content:center;min-height:100vh;margin:0}
main{max-width:34rem;padding:2rem;text-align:center}
h1{font-size:1.5rem;margin:0 0 .75rem}
p{margin:0;line-height:1.5;color:#cbd5e1}
</style>
</head>
<body><main>
<h1>Service temporarily unavailable</h1>
<p>The service is undergoing scheduled maintenance. Please try again shortly.</p>
</main></body>
</html>
`
