// Package edge — публикация IQD наружу: драйверы direct / cloudflare / quick-tunnel (ADR-100, ADR-101).
// Здесь — клиент Cloudflare API (зона, DNS, named tunnel) и запуск cloudflared в контейнере.
package edge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// CF — клиент Cloudflare API v4 с ограниченным по смыслу токеном (Zone:DNS:Edit, Account:Tunnel:Edit).
type CF struct {
	Token   string
	BaseURL string // по умолчанию https://api.cloudflare.com/client/v4 (подменяется в тестах)
	HTTP    *http.Client
}

const defaultCFBase = "https://api.cloudflare.com/client/v4"

func (c *CF) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return defaultCFBase
}

func (c *CF) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

type cfEnvelope struct {
	Success bool            `json:"success"`
	Errors  []cfError       `json:"errors"`
	Result  json.RawMessage `json:"result"`
}

type cfError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (c *CF) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var env cfEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("cloudflare: HTTP %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}
	if !env.Success {
		msg := fmt.Sprintf("cloudflare: HTTP %d", resp.StatusCode)
		if len(env.Errors) > 0 {
			msg += ": " + env.Errors[0].Message
		}
		return fmt.Errorf("%s", msg)
	}
	if out != nil && len(env.Result) > 0 {
		if err := json.Unmarshal(env.Result, out); err != nil {
			return fmt.Errorf("cloudflare: разбор ответа: %w", err)
		}
	}
	return nil
}

// Zone — зона (домен) в Cloudflare.
type Zone struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ZoneByName находит зону по имени (например example.com).
func (c *CF) ZoneByName(ctx context.Context, name string) (Zone, error) {
	var out []Zone
	p := "/zones?name=" + url.QueryEscape(name) + "&status=active&per_page=50"
	if err := c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return Zone{}, err
	}
	if len(out) == 0 {
		return Zone{}, fmt.Errorf("зона %q не найдена в аккаунте (или у токена нет прав Zone:Read)", name)
	}
	return out[0], nil
}

// Tunnel — named tunnel.
type Tunnel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// CreateTunnel создаёт named tunnel в аккаунте. Идемпотентности у API нет: вызывающий
// сохраняет id в ledger и не создаёт повторно (FindTunnelByName).
func (c *CF) CreateTunnel(ctx context.Context, accountID, name string) (Tunnel, error) {
	var t Tunnel
	body := map[string]any{"name": name, "config_src": "cloudflare"}
	if err := c.do(ctx, http.MethodPost, "/accounts/"+accountID+"/cfd_tunnel", body, &t); err != nil {
		return Tunnel{}, err
	}
	return t, nil
}

// FindTunnelByName ищет туннель по имени (для идемпотентного setup).
func (c *CF) FindTunnelByName(ctx context.Context, accountID, name string) (Tunnel, error) {
	var out []Tunnel
	p := "/accounts/" + accountID + "/cfd_tunnel?name=" + url.QueryEscape(name) + "&is_deleted=false&per_page=50"
	if err := c.do(ctx, http.MethodGet, p, nil, &out); err != nil {
		return Tunnel{}, err
	}
	for _, t := range out {
		if t.Name == name {
			return t, nil
		}
	}
	return Tunnel{}, nil
}

// TunnelToken получает токен туннеля (для cloudflared tunnel run --token-file).
func (c *CF) TunnelToken(ctx context.Context, accountID, tunnelID string) (string, error) {
	var s string
	if err := c.do(ctx, http.MethodGet, "/accounts/"+accountID+"/cfd_tunnel/"+tunnelID+"/token", nil, &s); err != nil {
		return "", err
	}
	return s, nil
}

// SetIngress задаёт ingress туннеля: hostname → сервис (http://iqd-serve:8080), всё остальное — 404.
func (c *CF) SetIngress(ctx context.Context, accountID, tunnelID, hostname, service string) error {
	cfg := map[string]any{
		"config": map[string]any{
			"ingress": []map[string]any{
				{"hostname": hostname, "service": service},
				{"service": "http_status:404"},
			},
		},
	}
	return c.do(ctx, http.MethodPut, "/accounts/"+accountID+"/cfd_tunnel/"+tunnelID+"/configurations", cfg, nil)
}

// DNSRecord — запись DNS.
type DNSRecord struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

// UpsertCNAME создаёт или обновляет proxied CNAME <hostname> → <tunnelID>.cfargotunnel.com.
func (c *CF) UpsertCNAME(ctx context.Context, zoneID, hostname, tunnelID string) (DNSRecord, error) {
	content := tunnelID + ".cfargotunnel.com"
	var existing []DNSRecord
	p := "/zones/" + zoneID + "/dns_records?name=" + url.QueryEscape(hostname) + "&per_page=50"
	if err := c.do(ctx, http.MethodGet, p, nil, &existing); err != nil {
		return DNSRecord{}, err
	}
	body := map[string]any{"type": "CNAME", "name": hostname, "content": content, "proxied": true, "ttl": 1}
	for _, r := range existing {
		if r.Type == "CNAME" && r.Name == hostname {
			var up DNSRecord
			if err := c.do(ctx, http.MethodPut, "/zones/"+zoneID+"/dns_records/"+r.ID, body, &up); err != nil {
				return DNSRecord{}, err
			}
			return up, nil
		}
	}
	var rec DNSRecord
	if err := c.do(ctx, http.MethodPost, "/zones/"+zoneID+"/dns_records", body, &rec); err != nil {
		return DNSRecord{}, err
	}
	return rec, nil
}

// SetZoneSSLStrict включает ssl=strict и always_use_https (ADR-101 §2).
func (c *CF) SetZoneSSLStrict(ctx context.Context, zoneID string) error {
	body := map[string]any{"value": "strict"}
	if err := c.do(ctx, http.MethodPatch, "/zones/"+zoneID+"/settings/ssl", body, nil); err != nil {
		return err
	}
	body2 := map[string]any{"value": "on"}
	return c.do(ctx, http.MethodPatch, "/zones/"+zoneID+"/settings/always_use_https", body2, nil)
}

// AccountIDForZone узнаёт account по зоне (токену нужен Zone:Read).
func (c *CF) AccountIDForZone(ctx context.Context, zoneID string) (string, error) {
	var z struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
	}
	if err := c.do(ctx, http.MethodGet, "/zones/"+zoneID, nil, &z); err != nil {
		return "", err
	}
	if z.Account.ID == "" {
		return "", fmt.Errorf("account зоны %s не определён (нужен Zone:Read)", zoneID)
	}
	return z.Account.ID, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
