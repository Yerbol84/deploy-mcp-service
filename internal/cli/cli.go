// Package cli — операторские команды `iqd cli …`. Работают локально на узле (на Linux — от root,
// на Windows — от пользователя-владельца данных), не через MCP.
package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/auth"
	"github.com/aqplatform/iqdeploymcp/internal/config"
	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/edge"
	"github.com/aqplatform/iqdeploymcp/internal/grants"
	"github.com/aqplatform/iqdeploymcp/internal/ingress"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/platform"
)

// Run выполняет подкоманду.
func Run(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: iqd cli <init|scope-create|key-create|op-resolve|product-freeze|grant-add|grant-list|edge|version>")
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(out, config.DefaultVersion)
		return nil
	case "init":
		return initNode(dataDir, out)
	case "scope-create":
		return scopeCreate(ctx, dataDir, args[1:], out)
	case "key-create":
		return keyCreate(ctx, dataDir, args[1:], out)
	case "op-resolve":
		return opResolve(ctx, dataDir, args[1:], out)
	case "product-freeze":
		return productFreeze(ctx, dataDir, args[1:], out)
	case "grant-add":
		return grantAdd(ctx, dataDir, args[1:], out)
	case "grant-list":
		return grantList(ctx, dataDir, args[1:], out)
	case "edge":
		return edgeCommand(ctx, dataDir, args[1:], out)
	default:
		return fmt.Errorf("неизвестная команда %q", args[0])
	}
}

func open(ctx context.Context, dataDir string) (*ledger.Ledger, error) {
	return ledger.Open(ctx, filepath.Join(dataDir, "ledger.sqlite"))
}

func initNode(dataDir string, out io.Writer) error {
	if err := platform.EnsurePrivateDir(filepath.Join(dataDir, "secrets")); err != nil {
		return err
	}
	pepper := config.RandomHex(32)
	if err := config.WriteSecretFile(filepath.Join(dataDir, "secrets", "pepper"), []byte(pepper+"\n")); err != nil {
		return err
	}
	master := config.RandomHex(32)
	if err := config.WriteSecretFile(filepath.Join(dataDir, "secrets", "master.key"), []byte(master+"\n")); err != nil {
		return err
	}
	fmt.Fprintf(out, "Созданы pepper и master.key в %s/secrets (%s). Сохраните офлайн-копию (IQD-OPS-009).\n", dataDir, platform.SecretProtection())
	return nil
}

func scopeCreate(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("scope-create", flag.ExitOnError)
	name := fs.String("name", "", "имя scope")
	role := fs.String("role", auth.RoleMonitor, "monitor|operator")
	products := fs.String("products", `["*"]`, "JSON-массив продуктов")
	caps := fs.String("caps", `[]`, "JSON-массив capability")
	fs.Parse(args)
	if *name == "" {
		return fmt.Errorf("нужен --name")
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	if _, err := auth.CreateScope(ctx, l, *name, *role, []byte(*products), []byte(`["*"]`), []byte(*caps), "cli"); err != nil {
		return err
	}
	fmt.Fprintf(out, "scope %q создан\n", *name)
	return nil
}

func keyCreate(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("key-create", flag.ExitOnError)
	scope := fs.String("scope", "", "имя scope")
	ttl := fs.Duration("ttl", 30*24*time.Hour, "время жизни")
	fs.Parse(args)
	if *scope == "" {
		return fmt.Errorf("нужен --scope")
	}
	pepper, err := config.ResolvePepper()
	if err != nil {
		return fmt.Errorf("%w; задайте IQD_PEPPER_FILE=%s/secrets/pepper", err, dataDir)
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	scopeID, role, err := auth.ScopeByName(ctx, l, *scope)
	if err != nil {
		return err
	}
	eff, err := auth.ClampTTL(role, *ttl)
	if err != nil {
		return err
	}
	ttl = &eff
	token, keyID, _, err := auth.NewKey(role)
	if err != nil {
		return err
	}
	if err := auth.InsertKey(ctx, l, pepper, keyID, token, scopeID, time.Now().Add(*ttl), "cli"); err != nil {
		return err
	}
	trace := ledger.NewTraceID()
	_ = l.Audit(ctx, ledger.AuditEntry{ActorID: "cli", ActorType: "operator", KeyRole: role,
		Via: "cli", ToolName: "key.create", Target: *scope, Result: "ok", TraceID: trace})
	fmt.Fprintf(out, "%s\n", token) // показ один раз (IQD-KEY-002)
	return nil
}

// opResolve завершает зависшую операцию решением человека (IQD-DEP-005).
// Статус RESOLVED означает: оператор посмотрел узел и подтвердил состояние вручную.
func opResolve(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("op-resolve", flag.ExitOnError)
	note := fs.String("note", "", "что сделал оператор")
	fs.Parse(args)
	id := fs.Arg(0)
	if id == "" {
		return fmt.Errorf("usage: iqd cli op-resolve --note \"…\" <operation_id>")
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	res, err := l.DB().ExecContext(ctx, `UPDATE operations SET status='RESOLVED', updated_at=?,
		error_json=? WHERE operation_id=? AND status='NEEDS_HUMAN'`,
		time.Now().UTC().Format(time.RFC3339Nano), `{"resolved_by":"operator","note":"`+*note+`"}`, fs.Arg(0))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("операция %s не в статусе NEEDS_HUMAN", id)
	}
	_ = l.Audit(ctx, ledger.AuditEntry{ActorID: "cli", ActorType: "operator", KeyRole: "operator",
		Via: "cli", ToolName: "op-resolve", Target: id, Result: "ok", TraceID: ledger.NewTraceID()})
	fmt.Fprintf(out, "операция %s разрешена вручную\n", id)
	return nil
}

// productFreeze замораживает/размораживает продукт: замороженный продукт не принимает выкладок.
func productFreeze(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("product-freeze", flag.ExitOnError)
	on := fs.Bool("on", true, "заморозить (false — снять)")
	fs.Parse(args)
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: iqd cli product-freeze <product_id> [--on=false]")
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	v := 0
	if *on {
		v = 1
	}
	res, err := l.DB().ExecContext(ctx, `UPDATE products SET frozen=? WHERE product_id=?`, v, fs.Arg(0))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("продукт %s не найден", fs.Arg(0))
	}
	fmt.Fprintf(out, "продукт %s: frozen=%v\n", fs.Arg(0), *on)
	return nil
}

// grantAdd — административный грант (домен/сетевая зависимость/порт), IQD-NET-007.
// Примеры:
//
//	iqd cli grant-add --kind domain --product demo-api --value demo.example.com --by admin
//	iqd cli grant-add --kind network --value "consumer>>provider:8080" --by admin
func grantAdd(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("grant-add", flag.ExitOnError)
	kind := fs.String("kind", "", "domain | network | port")
	value := fs.String("value", "", `hostname | "<consumer>><provider>:<port>" | порт`)
	product := fs.String("product", "", "продукт (обязателен для domain/port; для network берётся из value)")
	by := fs.String("by", "admin", "кто выдал грант")
	fs.Parse(args)
	if *kind == "" || *value == "" {
		return fmt.Errorf("usage: iqd cli grant-add --kind domain|network|port --value <…> [--product <id>] [--by admin]")
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	k, err := grants.NormalizeKind(*kind)
	if err != nil {
		return err
	}
	prod := *product
	val := *value
	if k == grants.KindConsume {
		consumer, provider, port, err := grants.ParseNetworkValue(*value)
		if err != nil {
			return err
		}
		if prod != "" && prod != consumer {
			return fmt.Errorf("grants: --product %q не совпадает с consumer %q", prod, consumer)
		}
		prod = consumer
		val = grants.NetworkValue(provider, port)
	}
	if prod == "" {
		return fmt.Errorf("grants: для --kind %s нужен --product", *kind)
	}
	if err := grants.Add(ctx, l, prod, k, val, *by); err != nil {
		return err
	}
	_ = l.Audit(ctx, ledger.AuditEntry{ActorID: *by, ActorType: "operator", KeyRole: "admin",
		Via: "cli", ToolName: "grant-add", Target: prod + ":" + k + ":" + val, Result: "ok",
		TraceID: ledger.NewTraceID()})
	fmt.Fprintf(out, "грант выдан: product=%s kind=%s value=%s by=%s\n", prod, k, val, *by)
	return nil
}

// grantList — список грантов (JSON; фильтры --product/--kind опциональны).
func grantList(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("grant-list", flag.ExitOnError)
	product := fs.String("product", "", "фильтр по продукту")
	kind := fs.String("kind", "", "фильтр по виду (domain | network | port)")
	fs.Parse(args)
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	list, err := grants.List(ctx, l, *product, *kind)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	fmt.Fprintln(out, string(b))
	return nil
}

// edgeCommand — `iqd cli edge <status|quick|cloudflare|off>`: публикация наружу (ADR-100/101).
func edgeCommand(ctx context.Context, dataDir string, args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: iqd cli edge <status|quick|cloudflare|off>")
	}
	l, err := open(ctx, dataDir)
	if err != nil {
		return err
	}
	defer l.Close()
	dc := docker.NewEndpoint(platform.DockerEndpoint())
	r := &edge.Runner{D: dc, L: l, DataDir: dataDir,
		ServeAddr: envOr("IQD_SERVE_URL", platform.EdgeServeAddrDefault()),
		Network:   envOr("IQD_EDGE_NETWORK", platform.EdgeNetworkDefault())}
	switch args[0] {
	case "status":
		st := edge.LoadStatus(ctx, l)
		b, _ := json.MarshalIndent(st, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	case "quick":
		fmt.Fprintln(out, "поднимаю quick tunnel (*.trycloudflare.com)…")
		res, err := edge.SetupQuick(ctx, l, r)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "адрес: %s\nMCP:   %s/mcp\n", res.URL, res.URL)
		fmt.Fprintln(out, "внимание: адрес меняется при рестарте контейнера edge (best-effort, без SLA)")
		if !res.Reachable {
			// ADR-113 / IQD-WIN-018: URL из лога cloudflared ещё не значит, что адрес доступен снаружи.
			fmt.Fprintf(out, "ПРОВЕРКА СНАРУЖИ НЕ ПРОЙДЕНА: %s\n", res.Reason)
			fmt.Fprintln(out, "Туннель запущен, но публичный адрес пока не отвечает: DNS trycloudflare может обновляться")
			fmt.Fprintln(out, "до минуты, а сеть или прокси хоста может блокировать исходящий трафик cloudflared.")
			fmt.Fprintln(out, "Повторите проверку: iqd cli edge status; стабильный адрес: iqd cli edge cloudflare")
			return fmt.Errorf("quick tunnel %s недоступен снаружи: %s", res.URL, res.Reason)
		}
		fmt.Fprintf(out, "проверка снаружи: OK (%s/healthz -> 200)\n", res.URL)
		return nil
	case "cloudflare":
		fs := flag.NewFlagSet("edge cloudflare", flag.ExitOnError)
		zone := fs.String("zone", "", "зона Cloudflare (example.com)")
		host := fs.String("host", "", "внешний hostname (deploy-management.example.com)")
		token := fs.String("token-file", "", "файл с API-токеном (0400), не argv")
		fs.Parse(args[1:])
		apiTok := ""
		if *token != "" {
			raw, err := os.ReadFile(*token)
			if err != nil {
				return err
			}
			apiTok = strings.TrimSpace(string(raw))
		}
		if *zone == "" || *host == "" || apiTok == "" {
			// интерактивный мастер
			d, err := edge.WizardCloudflare(os.Stdin, out)
			if err != nil {
				return err
			}
			if d.Mode != "cloudflare" {
				return fmt.Errorf("мастер выбрал режим %q; используйте `iqd cli edge quick`", d.Mode)
			}
			*zone, *host, apiTok = d.Zone, d.Hostname, d.APIToken
		}
		if err := edge.ValidateHostname(*host); err != nil {
			return err
		}
		fmt.Fprintf(out, "настраиваю Cloudflare: %s (зона %s)…\n", *host, *zone)
		url, err := edge.SetupCloudflare(ctx, l, r, edge.Driver{Mode: "cloudflare", Zone: *zone, Hostname: *host, APIToken: apiTok})
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "готово: %s\nMCP:   %s/mcp\n", url, url)
		return nil
	case "off":
		if err := r.StopEdge(ctx); err != nil {
			return err
		}
		_ = edge.SaveState(ctx, l, map[string]string{"edge_mode": "disabled", "edge_host": "", "edge_url": ""})
		fmt.Fprintln(out, "edge остановлен (локальный serve продолжает работать)")
		return nil
	case "caddy":
		sub := "status"
		if len(args) > 1 {
			sub = args[1]
		}
		mgr := ingress.NewManager(dc, l, dataDir)
		switch sub {
		case "on":
			_ = edge.SaveState(ctx, l, map[string]string{"caddy_enabled": "1"})
			if err := mgr.Ensure(ctx); err != nil {
				return err
			}
			st, _ := mgr.Status(ctx)
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Fprintln(out, string(b))
			return nil
		case "off":
			if err := mgr.Stop(ctx); err != nil {
				return err
			}
			_ = edge.SaveState(ctx, l, map[string]string{"caddy_enabled": "0"})
			fmt.Fprintln(out, "Caddy iqd-edge остановлен")
			return nil
		case "status":
			st, err := mgr.Status(ctx)
			if err != nil {
				return err
			}
			b, _ := json.MarshalIndent(st, "", "  ")
			fmt.Fprintln(out, string(b))
			return nil
		default:
			return fmt.Errorf("usage: iqd cli edge caddy <on|off|status>")
		}
	default:
		return fmt.Errorf("неизвестная подкоманда edge %q", args[0])
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
