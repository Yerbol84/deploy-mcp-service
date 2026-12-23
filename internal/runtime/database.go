package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// Встроенная PostgreSQL (ворк 014, IQD-MAN-009): контейнер на продукт+env в internal-сети,
// отдельные роли app (только DML) и migrator (владелец), пароли генерирует IQD и хранит
// в secrets под <product>/db_app_password и <product>/db_migrator_password.
const (
	DefaultPostgresImage   = "postgres:16-alpine"
	dbAppPasswordName      = "db_app_password"
	dbMigratorPasswordName = "db_migrator_password"
	dbExternalURLName      = "db_url"
	dbPGDataDir            = "/var/lib/postgresql/data"
	dbPort                 = 5432
)

// dbContainerName — имя контейнера встроенной БД: iqd-<product>-<env>-db.
func dbContainerName(product, env string) string {
	return fmt.Sprintf("iqd-%s-%s-db", product, env)
}

// dbIdentifiers возвращает имена БД и ролей (валидные идентификаторы PostgreSQL).
func dbIdentifiers(product string) (dbName, appRole, migratorRole string) {
	base := "iqd_" + strings.ReplaceAll(strings.ToLower(product), "-", "_")
	if len(base) > 40 {
		base = base[:40]
	}
	return base, base + "_app", base + "_migrator"
}

func randomDBPassword() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// ensureDBPassword читает действующий пароль из secrets или создаёт версию 1 (если записи нет).
// Значение никогда не логируется и не возвращается агенту.
func (e *Engine) ensureDBPassword(ctx context.Context, product, name string) (string, error) {
	ref := product + "/" + name
	if v, err := e.S.Latest(ctx, ref); err == nil {
		return e.S.Get(ctx, ref, v)
	} else if !errors.Is(err, ledger.ErrNotFound) {
		return "", err
	}
	pw := randomDBPassword()
	if _, err := e.S.Set(ctx, ref, pw); err != nil {
		return "", err
	}
	return pw, nil
}

// postgresURL собирает URL подключения с экранированием компонентов.
func postgresURL(role, password, host string, port int, db string) string {
	u := url.URL{
		Scheme:   "postgresql",
		User:     url.UserPassword(role, password),
		Host:     net.JoinHostPort(host, fmt.Sprint(port)),
		Path:     "/" + db,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

// buildInitSQL — идемпотентное создание роли приложения с DML-правами и default privileges
// для таблиц/последовательностей, которые создаст мигратор. Пароль приложения передаётся
// через GUC iqd.app_password (PGOPTIONS), а не в argv/SQL-тексте.
func buildInitSQL(dbName, appRole, migratorRole string) string {
	return fmt.Sprintf(`DO $iqd$
DECLARE
  app_pw text := current_setting('iqd.app_password');
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '%[2]s') THEN
    EXECUTE format('CREATE ROLE %%I LOGIN PASSWORD %%L', '%[2]s', app_pw);
  ELSE
    EXECUTE format('ALTER ROLE %%I WITH LOGIN PASSWORD %%L', '%[2]s', app_pw);
  END IF;
  EXECUTE format('GRANT CONNECT ON DATABASE %%I TO %%I', '%[1]s', '%[2]s');
  EXECUTE format('REVOKE CREATE ON SCHEMA public FROM %%I', '%[2]s');
  EXECUTE format('GRANT USAGE ON SCHEMA public TO %%I', '%[2]s');
  EXECUTE format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO %%I', '%[2]s');
  EXECUTE format('GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO %%I', '%[2]s');
  EXECUTE format('ALTER DEFAULT PRIVILEGES FOR ROLE %%I IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %%I', '%[3]s', '%[2]s');
  EXECUTE format('ALTER DEFAULT PRIVILEGES FOR ROLE %%I IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO %%I', '%[3]s', '%[2]s');
  REVOKE CREATE ON SCHEMA public FROM PUBLIC;
END
$iqd$;`, dbName, appRole, migratorRole)
}

// ensureImageRef проверяет образ по ссылке (тег или digest) и при отсутствии тянет его.
func (e *Engine) ensureImageRef(ctx context.Context, ref string) error {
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

// ensureBundledPostgres поднимает (или переиспользует) контейнер БД, ждёт готовности и
// идемпотентно создаёт/обновляет роль приложения. Контейнер и том переживают откаты.
func (e *Engine) ensureBundledPostgres(ctx context.Context, product, env string, m manifest.Manifest) error {
	if m.DB == nil || m.DB.Mode != "bundled" || m.DB.Engine != "postgres" {
		return nil
	}
	dbName, appRole, migratorRole := dbIdentifiers(product)
	appPass, err := e.ensureDBPassword(ctx, product, dbAppPasswordName)
	if err != nil {
		return err
	}
	migPass, err := e.ensureDBPassword(ctx, product, dbMigratorPasswordName)
	if err != nil {
		return err
	}
	image := m.DB.Image
	if image == "" {
		image = DefaultPostgresImage
	}
	if err := e.ensureImageRef(ctx, image); err != nil {
		return err
	}
	name := dbContainerName(product, env)
	if ct, err := e.D.Inspect(ctx, name); err == nil {
		if !ct.State.Running {
			if err := e.D.Start(ctx, name); err != nil {
				return err
			}
		}
	} else if !docker.IsNotFound(err) {
		return err
	} else {
		res := manifest.Resource{CPUs: 0.5, MemoryLimit: "256M", PidsLimit: 128}
		if m.DB.Resources != nil {
			res = *m.DB.Resources
		}
		spec := docker.ContainerSpec{
			Name:  name,
			Image: image,
			Env: []string{
				"POSTGRES_USER=" + migratorRole,
				"POSTGRES_PASSWORD=" + migPass,
				"POSTGRES_DB=" + dbName,
			},
			Labels: map[string]string{
				"iqd.managed": "true", "iqd.product": product, "iqd.role": "db",
				"iqd.environment": env,
			},
			Networks:          []string{intNet(product)},
			Binds:             []string{e.EnsureVolume(ctx, product, env, "db") + ":" + dbPGDataDir + ":rw"},
			CPUs:              res.CPUs,
			Memory:            memBytes(res.MemoryLimit),
			MemoryReservation: memBytes(res.MemoryRes),
			PidsLimit:         res.PidsLimit,
			StopGrace:         30,
			// Официальный entrypoint postgres запускается от root и делает chown/setuid
			// (gosu postgres); без этих capabilities старт падает (проверено на реальном Docker).
			CapAdd: []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "SETGID", "SETUID"},
		}
		if _, err := e.D.CreateContainer(ctx, spec); err != nil {
			return err
		}
		if err := e.D.Start(ctx, name); err != nil {
			return err
		}
	}
	if err := e.waitDBReady(ctx, name, migratorRole, dbName); err != nil {
		return err
	}
	return e.initBundledPostgres(ctx, name, dbName, appRole, migratorRole, appPass, migPass)
}

// waitDBReady ждёт pg_isready внутри контейнера БД (не требует сети от executor).
func (e *Engine) waitDBReady(ctx context.Context, container, user, db string) error {
	timeout := 60 * time.Second
	if v, err := time.ParseDuration(envOr("IQD_DB_READY_TIMEOUT", "60s")); err == nil && v > 0 {
		timeout = v
	}
	deadline := time.Now().Add(timeout)
	var last string
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// -h 127.0.0.1: не принимаем временный initdb-сервер на unix-сокете за готовую БД.
		out, code, err := e.D.Exec(ctx, container,
			[]string{"pg_isready", "-h", "127.0.0.1", "-p", fmt.Sprint(dbPort), "-U", user, "-d", db}, nil)
		if err == nil && code == 0 {
			return nil
		}
		if err != nil {
			last = err.Error()
		} else {
			last = fmt.Sprintf("exit %d: %s", code, strings.TrimSpace(out))
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("runtime: база не готова за %s: %s", timeout, genericMask(last))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// initBundledPostgres выполняет идемпотентный SQL через psql в контейнере БД.
func (e *Engine) initBundledPostgres(ctx context.Context, container, dbName, appRole, migratorRole, appPass, migPass string) error {
	env := []string{
		"PGPASSWORD=" + migPass,
		"PGOPTIONS=-c iqd.app_password=" + appPass,
	}
	cmd := []string{"psql", "-h", "127.0.0.1", "-p", fmt.Sprint(dbPort), "-v", "ON_ERROR_STOP=1",
		"-U", migratorRole, "-d", dbName, "-c", buildInitSQL(dbName, appRole, migratorRole)}
	out, code, err := e.D.Exec(ctx, container, cmd, env)
	if err != nil {
		return fmt.Errorf("runtime: инициализация БД: %w", err)
	}
	if code != 0 {
		return fmt.Errorf("runtime: инициализация БД: psql exit %d: %s", code, genericMask(out))
	}
	return nil
}

// dbEnv — URL-ы БД для приложения и мигратора (в памяти, не журналируются).
type dbEnv struct {
	AppURL      string
	MigratorURL string
}

// bundledDBHost — IP контейнера встроенной БД в int-сети. Host-network продукт
// (Work 013) не находится в пользовательской Docker-сети, поэтому DNS-имя
// iqd-<product>-<env>-db ему недоступно; контейнер БД достижим по IP напрямую
// из сетевого стека хоста (а мигратор в int-сети — тоже по этому IP).
func (e *Engine) bundledDBHost(ctx context.Context, product, env string) (string, error) {
	ct, err := e.D.Inspect(ctx, dbContainerName(product, env))
	if err != nil {
		return "", fmt.Errorf("runtime: встроенная БД не найдена: %w", err)
	}
	ip := containerIP(ct)
	if ip == "" {
		return "", fmt.Errorf("runtime: у встроенной БД %s нет IP в сети", dbContainerName(product, env))
	}
	return ip, nil
}

// dbURLs возвращает URL-ы БД: для bundled postgres — сгенерированные роли, для external —
// секрет <product>/db_url (с учётом зафиксированной на операцию версии).
func (e *Engine) dbURLs(ctx context.Context, product, env string, m manifest.Manifest, pins map[string]int) (dbEnv, error) {
	return e.dbURLsForHost(ctx, product, env, m, pins, "")
}

// dbURLsForHost — dbURLs с явным хостом bundled-БД (host-network продукты: IP контейнера БД).
func (e *Engine) dbURLsForHost(ctx context.Context, product, env string, m manifest.Manifest, pins map[string]int, bundledHost string) (dbEnv, error) {
	if m.DB == nil {
		return dbEnv{}, nil
	}
	switch m.DB.Mode {
	case "bundled":
		if m.DB.Engine != "postgres" {
			return dbEnv{}, nil
		}
		dbName, appRole, migratorRole := dbIdentifiers(product)
		appPass, err := e.ensureDBPassword(ctx, product, dbAppPasswordName)
		if err != nil {
			return dbEnv{}, err
		}
		migPass, err := e.ensureDBPassword(ctx, product, dbMigratorPasswordName)
		if err != nil {
			return dbEnv{}, err
		}
		host := dbContainerName(product, env)
		if bundledHost != "" {
			host = bundledHost
		}
		return dbEnv{
			AppURL:      postgresURL(appRole, appPass, host, dbPort, dbName),
			MigratorURL: postgresURL(migratorRole, migPass, host, dbPort, dbName),
		}, nil
	case "external":
		ref := product + "/" + dbExternalURLName
		ver := pins[ref]
		if ver == 0 {
			var err error
			ver, err = e.S.Latest(ctx, ref)
			if errors.Is(err, ledger.ErrNotFound) {
				return dbEnv{}, fmt.Errorf("SECRET_MISSING: %s", ref)
			}
			if err != nil {
				return dbEnv{}, err
			}
		}
		val, err := e.S.Get(ctx, ref, ver)
		if err != nil {
			if errors.Is(err, ledger.ErrNotFound) {
				return dbEnv{}, fmt.Errorf("SECRET_MISSING: %s", ref)
			}
			return dbEnv{}, err
		}
		return dbEnv{AppURL: val, MigratorURL: val}, nil
	default:
		return dbEnv{}, nil
	}
}
