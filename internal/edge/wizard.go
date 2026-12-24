package edge

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"golang.org/x/term"
)

// Prompt — мелкий вопрошатель терминала: скрытый ввод для токенов, без echo в логах.
type Prompt struct {
	In  io.Reader
	Out io.Writer
	r   *bufio.Reader
}

func NewPrompt(in io.Reader, out io.Writer) *Prompt {
	return &Prompt{In: in, Out: out, r: bufio.NewReader(in)}
}

func (p *Prompt) ask(label, def string) string {
	fmt.Fprintf(p.Out, "%s", label)
	if def != "" {
		fmt.Fprintf(p.Out, " [%s]", def)
	}
	fmt.Fprint(p.Out, ": ")
	line, _ := p.r.ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

// secret — скрытый ввод, если stdin — терминал; иначе читает строку (для скриптов/тестов).
func (p *Prompt) secret(label string) (string, error) {
	fmt.Fprintf(p.Out, "%s: ", label)
	if f, ok := p.In.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(p.Out)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(b)), nil
	}
	line, err := p.r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

func (p *Prompt) askID(label string) string {
	return p.ask(label, "")
}

// Драйвер — результат выбора в мастере.
type Driver struct {
	Mode     string // cloudflare | quick-tunnel | none
	Hostname string
	Zone     string
	APIToken string
}

// WizardCloudflare — интерактивные вопросы установки (ADR-101 §1).
// Токен вводится скрыто и не попадает в argv/логи; сохраняется AEAD-ом в ledger.
func WizardCloudflare(in io.Reader, out io.Writer) (Driver, error) {
	p := NewPrompt(in, out)
	fmt.Fprintln(out, "Публикация IQDeployMCP наружу:")
	fmt.Fprintln(out, "  [1] Cloudflare (у меня есть зона и API-токен)")
	fmt.Fprintln(out, "  [2] Без домена — временный адрес *.trycloudflare.com")
	fmt.Fprintln(out, "  [3] Не публиковать сейчас (только локально)")
	choice := p.ask("Выбор", "2")
	d := Driver{Mode: "none"}
	switch choice {
	case "1":
		d.Mode = "cloudflare"
		d.Zone = p.ask("Cloudflare zone (example.com)", "")
		if d.Zone == "" {
			return d, errors.New("нужна зона")
		}
		sub := p.ask("Поддомен (например deploy-management)", "deploy-management")
		d.Hostname = sub + "." + d.Zone
		if err := ValidateHostname(d.Hostname); err != nil {
			return d, err
		}
		tok, err := p.secret("Cloudflare API token (Zone:DNS:Edit, Zone:Read, Account:Tunnel:Edit), скрытый ввод")
		if err != nil {
			return d, err
		}
		if tok == "" {
			return d, errors.New("пустой токен")
		}
		d.APIToken = tok
	case "2":
		d.Mode = "quick-tunnel"
	case "3":
		d.Mode = "none"
	default:
		return d, fmt.Errorf("неизвестный выбор %q", choice)
	}
	return d, nil
}

// SetupCloudflare выполняет всю рутину named tunnel: зона → CNAME → туннель → ingress →
// токен туннеля в файл → контейнер cloudflared (ADR-101 §2). Возвращает URL.
func SetupCloudflare(ctx context.Context, l *ledger.Ledger, r *Runner, d Driver) (string, error) {
	cf := &CF{Token: d.APIToken}
	zone, err := cf.ZoneByName(ctx, d.Zone)
	if err != nil {
		return "", err
	}
	acct, err := cf.AccountIDForZone(ctx, zone.ID)
	if err != nil {
		return "", err
	}
	name := "iqd-" + d.Hostname + "-" + RandSuffix()
	if t, err := cf.FindTunnelByName(ctx, acct, name); err == nil && t.ID != "" {
		name = t.Name // уже есть с таким именем (повторная установка)
	}
	t, err := cf.CreateTunnel(ctx, acct, name)
	if err != nil {
		return "", err
	}
	if err := cf.SetIngress(ctx, acct, t.ID, d.Hostname, r.serveAddr()); err != nil {
		return "", err
	}
	if _, err := cf.UpsertCNAME(ctx, zone.ID, d.Hostname, t.ID); err != nil {
		return "", err
	}
	_ = cf.SetZoneSSLStrict(ctx, zone.ID)
	tok, err := cf.TunnelToken(ctx, acct, t.ID)
	if err != nil {
		return "", err
	}
	// Токен туннеля — файл 0400 в dataDir/edge (не в argv, IQD-SEC-009).
	tokenFile := tokenFilePath(r)
	if err := config.WriteSecretFile(tokenFile, []byte(tok+"\n")); err != nil {
		return "", err
	}
	if err := r.NamedTunnel(ctx, tokenFile); err != nil {
		return "", err
	}
	url := "https://" + d.Hostname
	_ = SaveState(ctx, l, map[string]string{
		stateMode: "cloudflare", stateHost: d.Hostname, stateURL: url,
		stateTunnelID: t.ID, stateTunnelNm: name, stateZoneID: zone.ID, stateAcctID: acct,
		stateEdgeCtr: edgeContainer,
	})
	return url, nil
}

// SetupQuick поднимает quick-tunnel, проверяет публичную доступность и сохраняет URL и итог
// проверки в edge_state (ADR-113, IQD-WIN-018). Ошибка проверки не является ошибкой SetupQuick:
// вызывающий сам решает (CLI — ненулевой код, мастер install — предупреждение).
func SetupQuick(ctx context.Context, l *ledger.Ledger, r *Runner) (QuickResult, error) {
	res, err := r.QuickTunnel(ctx)
	if err != nil {
		return QuickResult{}, err
	}
	saveQuickState(ctx, l, r, res)
	return res, nil
}

// saveQuickState фиксирует URL, итог проверки и файл edge/url для карточки.
func saveQuickState(ctx context.Context, l *ledger.Ledger, r *Runner, res QuickResult) {
	reachable := "false"
	if res.Reachable {
		reachable = "true"
	}
	checked := res.CheckedAt
	if checked.IsZero() {
		checked = time.Now()
	}
	_ = SaveState(ctx, l, map[string]string{
		stateMode: "quick-tunnel", stateHost: HostFromURL(res.URL), stateURL: res.URL, stateEdgeCtr: edgeContainer,
		stateEdgeReachable: reachable, stateEdgeCheckedAt: checked.UTC().Format(time.RFC3339),
	})
	// URL у quick-tunnel меняется при рестарте: пишем в отдельный файл для «карточки».
	if f := urlFilePath(r); f != "" {
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		_ = os.WriteFile(f, []byte(res.URL+"\n"), 0o644)
	}
}

func tokenFilePath(r *Runner) string {
	return filepath.Join(r.DataDir, "edge", "tunnel-token")
}

func urlFilePath(r *Runner) string {
	if r.DataDir == "" {
		return ""
	}
	return filepath.Join(r.DataDir, "edge", "url")
}

// Status — текущая конфигурация edge (для `iqd edge status` и дашборда).
type Status struct {
	Mode      string `json:"mode"`
	URL       string `json:"url"`
	Host      string `json:"host"`
	TunnelID  string `json:"tunnel_id,omitempty"`
	Tunnel    string `json:"tunnel_name,omitempty"`
	Reachable bool   `json:"reachable"`
	CheckedAt string `json:"checked_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

// LoadStatus читает конфигурацию edge из ledger.
func LoadStatus(ctx context.Context, l *ledger.Ledger) Status {
	st := LoadState(ctx, l)
	return Status{Mode: st[stateMode], URL: st[stateURL], Host: st[stateHost],
		TunnelID: st[stateTunnelID], Tunnel: st[stateTunnelNm],
		Reachable: st[stateEdgeReachable] == "true", CheckedAt: st[stateEdgeCheckedAt]}
}

// WaitHTTPS проверяет, что снаружи https://<host>/healthz отвечает (с таймаутом).
func WaitHTTPS(ctx context.Context, httpCheck func(ctx context.Context, url string) (int, error), url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		code, err := httpCheck(ctx, url+"/healthz")
		if err == nil && code == 200 {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return err
			}
			return fmt.Errorf("healthz: HTTP %d", code)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
