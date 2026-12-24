package edge

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// PublicCheck — параметры проверки публичной доступности URL (ADR-113, IQD-WIN-018).
// Нулевые поля заменяются значениями по умолчанию: таймаут 45 с (IQD_EDGE_CHECK_SECONDS),
// интервал 1.5 с, net.DefaultResolver, http.Client с таймаутом 5 с.
type PublicCheck struct {
	Resolver *net.Resolver
	Client   *http.Client
	Timeout  time.Duration
	Interval time.Duration
}

// QuickResult — результат поднятия quick tunnel: URL и итог проверки доступности снаружи.
type QuickResult struct {
	URL       string    `json:"url"`
	Reachable bool      `json:"reachable"`
	Reason    string    `json:"reason,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

const (
	defaultCheckTimeout  = 45 * time.Second
	defaultCheckInterval = 1500 * time.Millisecond
	checkHTTPTimeout     = 5 * time.Second
)

// checkTimeoutFromEnv — таймаут проверки из IQD_EDGE_CHECK_SECONDS (0 — одна попытка).
func checkTimeoutFromEnv() time.Duration {
	if v := strings.TrimSpace(os.Getenv("IQD_EDGE_CHECK_SECONDS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return defaultCheckTimeout
}

// VerifyPublicURL проверяет, что URL доступен снаружи: DNS-резолв хоста и GET <url>/healthz → 200.
// Попытки повторяются до Timeout (по умолчанию 45 с или IQD_EDGE_CHECK_SECONDS) с интервалом
// Interval. Возвращает (true, "") при успехе либо (false, причина последней попытки):
// "DNS: ...", "HTTP <code>", текст сетевой ошибки или "URL: ...".
func VerifyPublicURL(ctx context.Context, rawURL string, c PublicCheck) (bool, string) {
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = checkTimeoutFromEnv()
	}
	interval := c.Interval
	if interval <= 0 {
		interval = defaultCheckInterval
	}
	resolver := c.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: checkHTTPTimeout}
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return false, "URL: не удалось выделить хост"
	}
	host := u.Hostname()
	health := u.Scheme + "://" + u.Host + "/healthz"
	if _, err := http.NewRequest(http.MethodGet, health, nil); err != nil {
		return false, "URL: " + err.Error()
	}
	deadline := time.Now().Add(timeout)
	reason := "проверка не выполнялась"
	for {
		ok, r := checkPublicOnce(ctx, resolver, client, host, health)
		if ok {
			return true, ""
		}
		reason = r
		if !time.Now().Before(deadline) {
			return false, reason
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err().Error()
		case <-time.After(interval):
		}
	}
}

func checkPublicOnce(ctx context.Context, resolver *net.Resolver, client *http.Client, host, health string) (bool, string) {
	if host == "" {
		return false, "URL: не удалось выделить хост"
	}
	// IP-литерал не требует DNS-запроса.
	if net.ParseIP(host) == nil {
		lookupCtx, cancel := context.WithTimeout(ctx, checkHTTPTimeout)
		_, err := resolver.LookupHost(lookupCtx, host)
		cancel()
		if err != nil {
			return false, "DNS: " + err.Error()
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, health, nil)
	if err != nil {
		return false, "URL: " + err.Error()
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<12))
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return true, ""
}
