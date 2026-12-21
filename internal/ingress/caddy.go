// Package ingress — вход продуктов по доменам через Caddy (ворк 012, IQD-MNT-001/002/007).
// Caddyfile генерируется из ledger (products + edge_state active_slot/upstream + домены
// активного релиза) и монтируется в контейнер iqd-edge; контейнер слушает 127.0.0.1:18080
// (HTTP; TLS терминирует внешний cloudflared-туннель).
package ingress

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

const (
	DefaultCaddyImage  = "caddy:2.8-alpine"
	CaddyContainerName = "iqd-edge"
	DefaultListen      = "127.0.0.1:18080"
	FlagsDirInside     = "/srv/iqd/flags"
	PagesDirInside     = "/srv/iqd/pages"
	CaddyfileInside    = "/etc/caddy/Caddyfile"
)

// Site — один домен продукта, маршрутизируемый на активный слот.
type Site struct {
	Host            string
	Product         string
	Upstream        string
	RetryAfter      int
	MaintenancePage string
}

// GenerateCaddyfile строит детерминированный Caddyfile из сайтов (без Docker).
func GenerateCaddyfile(sites []Site) string {
	sorted := append([]Site(nil), sites...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Host != sorted[j].Host {
			return sorted[i].Host < sorted[j].Host
		}
		return sorted[i].Product < sorted[j].Product
	})
	var b strings.Builder
	b.WriteString("{\n\tauto_https off\n\thttp_port 8080\n\tadmin unix//run/caddy/admin.sock\n}\n")
	for _, s := range sorted {
		retry := s.RetryAfter
		if retry <= 0 {
			retry = 60
		}
		fmt.Fprintf(&b, "\nhttp://%s {\n", s.Host)
		fmt.Fprintf(&b, "\t@maintenance file {\n\t\troot %s\n\t\ttry_files /%s.on\n\t}\n", FlagsDirInside, s.Product)
		b.WriteString("\terror @maintenance 503\n\n")
		fmt.Fprintf(&b, "\treverse_proxy %s {\n\t\theader_up X-Forwarded-Proto https\n\t}\n\n", s.Upstream)
		b.WriteString("\thandle_errors 503 {\n")
		fmt.Fprintf(&b, "\t\theader Retry-After \"%d\"\n", retry)
		b.WriteString("\t\theader Cache-Control \"no-store\"\n")
		fmt.Fprintf(&b, "\t\troot * %s/%s\n", PagesDirInside, s.Product)
		b.WriteString("\t\trewrite * /maintenance.html\n\t\tfile_server\n\t}\n}\n")
	}
	return b.String()
}

// LoadSites читает из ledger активные продукты с доменами и их upstream.
func LoadSites(ctx context.Context, l *ledger.Ledger) ([]Site, error) {
	rows, err := l.DB().QueryContext(ctx, `SELECT p.product_id, r.manifest_json, coalesce(e.edge_enabled,1)
		FROM products p
		JOIN releases r ON r.release_id = p.active_release_id
		LEFT JOIN environments e ON e.product_id=p.product_id AND e.environment='production'
		ORDER BY p.product_id`)
	if err != nil {
		return nil, err
	}
	type row struct {
		product    string
		manifest   string
		edgeEnable int
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.product, &r.manifest, &r.edgeEnable); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var sites []Site
	for _, r := range list {
		if r.edgeEnable == 0 {
			continue
		}
		var m manifest.Manifest
		if err := json.Unmarshal([]byte(r.manifest), &m); err != nil {
			continue
		}
		if len(m.Network.Domains) == 0 {
			continue
		}
		env := "production"
		slot := ""
		_ = l.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='active_slot' AND key=?`,
			r.product+"/"+env).Scan(&slot)
		upstream := ""
		_ = l.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='upstream' AND key=?`,
			r.product+"/"+env).Scan(&upstream)
		if upstream == "" {
			if slot == "" {
				continue
			}
			port := m.Network.InternalPort
			if port <= 0 {
				port = 8080
			}
			upstream = fmt.Sprintf("iqd-%s-%s-%s:%d", r.product, env, slot, port)
		}
		if upstream == "" {
			continue
		}
		retry := m.RetryAfter
		if retry <= 0 {
			retry = 60
		}
		for _, d := range m.Network.Domains {
			sites = append(sites, Site{
				Host: d, Product: r.product, Upstream: upstream,
				RetryAfter: retry, MaintenancePage: m.MaintenancePage,
			})
		}
	}
	sort.Slice(sites, func(i, j int) bool {
		if sites[i].Host != sites[j].Host {
			return sites[i].Host < sites[j].Host
		}
		return sites[i].Product < sites[j].Product
	})
	return sites, nil
}

// upstreamForProduct — для тестов/отладки: ищет upstream активного слота продукта.
func upstreamForProduct(ctx context.Context, l *ledger.Ledger, product string) (string, error) {
	var v string
	err := l.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='upstream' AND key=?`,
		product+"/production").Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}
