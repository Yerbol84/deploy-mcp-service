package edge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// Имена в edge_state (ledger).
const (
	stateMode     = "edge_mode"      // direct | cloudflare | quick-tunnel
	stateURL      = "edge_url"       // https://<host>
	stateHost     = "edge_host"      // хост без схемы
	stateTunnelID = "edge_tunnel_id" // id named tunnel
	stateTunnelNm = "edge_tunnel_nm" // имя туннеля
	stateZoneID   = "edge_zone_id"
	stateAcctID   = "edge_account_id"
	stateEdgeCtr  = "edge_container" // имя контейнера cloudflared
	// Итог проверки публичной доступности quick tunnel (ADR-113, IQD-WIN-018).
	stateEdgeReachable = "edge_reachable"  // true | false
	stateEdgeCheckedAt = "edge_checked_at" // RFC3339 UTC
)

// CloudflaredImage — закреплённый образ cloudflared (IQD-STK-014: digest, не тег в проде).
const CloudflaredImage = "cloudflare/cloudflared:2026.9.0"

// Runner запускает cloudflared рядом с IQD: отдельный контейнер iqd-cloudflared (ADR-100/101).
// Имя iqd-edge закреплено за Caddy-контейнером продукта (ворк 012).
type Runner struct {
	D *docker.Client
	L *ledger.Ledger
	// ServeAddr — адрес, по которому cloudflared достаёт serve (в сети edge это iqd-serve:8080;
	// в локальном тесте — host.docker.internal:<port>).
	ServeAddr string
	// Network — сеть для контейнера edge (по умолчанию host).
	Network string
	// Image — образ cloudflared (в тестах можно подменить; в проде закреплён тегом+digest).
	Image string
	// DataDir — каталог данных (файл токена туннеля, 0400).
	DataDir string
	// Проверка публичной доступности quick tunnel (ADR-113); нулевые значения — по умолчанию.
	CheckResolver *net.Resolver
	CheckClient   *http.Client
	CheckTimeout  time.Duration
	CheckInterval time.Duration
}

func (r *Runner) image() string {
	if r.Image != "" {
		return r.Image
	}
	return CloudflaredImage
}

func (r *Runner) network() string {
	if r.Network != "" {
		return r.Network
	}
	return platform.EdgeNetworkDefault()
}

// ensureImage — образ cloudflared есть локально или тянем из реестра.
func (r *Runner) ensureImage(ctx context.Context) error {
	if _, err := r.D.InspectImage(ctx, r.image()); err == nil {
		return nil
	}
	return r.D.Pull(ctx, r.image())
}

func (r *Runner) serveAddr() string {
	if r.ServeAddr != "" {
		return r.ServeAddr
	}
	return platform.EdgeServeAddrDefault()
}

const edgeContainer = "iqd-cloudflared"

// QuickTunnel поднимает cloudflared без аккаунта (trycloudflare.com). URL ловится из лога.
var QuickURLRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// QuickTunnel запускает быстрый туннель, ловит публичный URL из журнала контейнера и
// проверяет, что адрес реально доступен снаружи (ADR-113, IQD-WIN-018). Ошибка проверки
// не отменяет туннель: она фиксируется в QuickResult.Reachable/Reason.
func (r *Runner) QuickTunnel(ctx context.Context) (QuickResult, error) {
	// Временные неудачные попытки не оставляют «наслоений» контейнеров.
	_ = r.D.ForceRemove(ctx, edgeContainer)
	if err := r.ensureImage(ctx); err != nil {
		return QuickResult{}, err
	}
	spec := docker.ContainerSpec{
		Name:  edgeContainer,
		Image: r.image(),
		// --url и --no-autoupdate: без аккаунта, без автообновлений.
		Cmd:      []string{"tunnel", "--url", r.serveAddr(), "--no-autoupdate", "--loglevel", "info"},
		Labels:   map[string]string{"iqd.managed": "true", "iqd.role": "edge", "iqd.edge": "quick-tunnel"},
		ReadOnly: true,
	}
	if r.network() == "host" {
		spec.HostNetwork = true
	} else {
		spec.Networks = []string{r.network()}
	}
	if _, err := r.D.CreateContainer(ctx, spec); err != nil {
		return QuickResult{}, err
	}
	if err := r.D.Start(ctx, edgeContainer); err != nil {
		_ = r.D.ForceRemove(ctx, edgeContainer)
		return QuickResult{}, err
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		logs, _ := r.D.Logs(ctx, edgeContainer, 200, 1<<16)
		if u := QuickURLRe.FindString(string(logs)); u != "" {
			res := QuickResult{URL: u}
			res.Reachable, res.Reason = VerifyPublicURL(ctx, u, PublicCheck{
				Resolver: r.CheckResolver, Client: r.CheckClient,
				Timeout: r.CheckTimeout, Interval: r.CheckInterval,
			})
			res.CheckedAt = time.Now().UTC()
			return res, nil
		}
		if time.Now().After(deadline) {
			_ = r.D.ForceRemove(ctx, edgeContainer)
			return QuickResult{}, errors.New("quick tunnel: URL не получен за 45с")
		}
		select {
		case <-ctx.Done():
			_ = r.D.ForceRemove(ctx, edgeContainer)
			return QuickResult{}, ctx.Err()
		case <-time.After(700 * time.Millisecond):
		}
	}
}

// NamedTunnel запускает named tunnel по токену из файла (токен не в argv, IQD-SEC-009).
// Linux: tokenFile монтируется в контейнер :ro как /run/secrets/tunnel.
// Windows (IQD-WIN-012): токен передаётся через env TUNNEL_TOKEN — bind-mount с
// Windows-пути не используется; cloudflared запускается без --token-file.
func (r *Runner) NamedTunnel(ctx context.Context, tokenFile string) error {
	_ = r.D.ForceRemove(ctx, edgeContainer)
	if err := r.ensureImage(ctx); err != nil {
		return err
	}
	spec, err := r.namedTunnelSpec(tokenFile, platform.IsWindows())
	if err != nil {
		return err
	}
	if _, err := r.D.CreateContainer(ctx, spec); err != nil {
		return err
	}
	if err := r.D.Start(ctx, edgeContainer); err != nil {
		_ = r.D.ForceRemove(ctx, edgeContainer)
		return err
	}
	return nil
}

// namedTunnelSpec собирает спецификацию контейнера named tunnel (windows — платформенная ветка).
func (r *Runner) namedTunnelSpec(tokenFile string, windows bool) (docker.ContainerSpec, error) {
	spec := docker.ContainerSpec{
		Name:     edgeContainer,
		Image:    r.image(),
		Cmd:      []string{"tunnel", "--no-autoupdate", "--loglevel", "info", "run", "--token-file", "/run/secrets/tunnel"},
		Labels:   map[string]string{"iqd.managed": "true", "iqd.role": "edge", "iqd.edge": "cloudflare"},
		Binds:    []string{tokenFile + ":/run/secrets/tunnel:ro"},
		ReadOnly: true,
	}
	if windows {
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return spec, fmt.Errorf("edge: токен туннеля: %w", err)
		}
		spec.Binds = nil
		spec.Env = []string{"TUNNEL_TOKEN=" + strings.TrimSpace(string(raw))}
		spec.Cmd = []string{"tunnel", "--no-autoupdate", "--loglevel", "info", "run"}
	}
	if r.network() == "host" {
		spec.HostNetwork = true
	} else {
		spec.Networks = []string{r.network()}
	}
	return spec, nil
}

// StopEdge останавливает/удаляет контейнер edge (смена драйвера, `iqd edge off`).
func (r *Runner) StopEdge(ctx context.Context) error { return r.D.ForceRemove(ctx, edgeContainer) }

// SaveState записывает параметры edge в ledger.
func SaveState(ctx context.Context, l *ledger.Ledger, kv map[string]string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for k, v := range kv {
		_, err := l.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at) VALUES('edge',?,?,?)
			ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at`, k, v, now)
		if err != nil {
			return err
		}
	}
	return nil
}

// LoadState читает параметры edge.
func LoadState(ctx context.Context, l *ledger.Ledger) map[string]string {
	out := map[string]string{}
	rows, err := l.DB().QueryContext(ctx, `SELECT key,value FROM edge_state WHERE kind='edge'`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	return out
}

// RandSuffix — случайный суффикс имени туннеля (iqd-<host>-<rand4>, ADR-101).
func RandSuffix() string {
	b := make([]byte, 2)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// HostFromURL вырезает хост из https://host[/…].
func HostFromURL(u string) string {
	u = strings.TrimSpace(u)
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	if i := strings.IndexAny(u, "/?#"); i >= 0 {
		u = u[:i]
	}
	return u
}

// Supported — известные режимы.
func Supported(mode string) bool {
	switch mode {
	case "direct", "cloudflare", "quick-tunnel", "disabled":
		return true
	}
	return false
}

// ValidateHostname — простейшая проверка субдомена (буквы/цифры/дефис/точка).
func ValidateHostname(h string) error {
	if len(h) < 3 || len(h) > 253 {
		return fmt.Errorf("hostname: длина от 3 до 253")
	}
	for _, r := range h {
		ok := r == '.' || r == '-' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		if !ok {
			return fmt.Errorf("hostname: недопустимый символ %q (a-z, 0-9, -, .)", r)
		}
	}
	if strings.HasPrefix(h, "-") || strings.HasSuffix(h, "-") || strings.Contains(h, "..") {
		return fmt.Errorf("hostname: некорректное имя %q", h)
	}
	return nil
}
