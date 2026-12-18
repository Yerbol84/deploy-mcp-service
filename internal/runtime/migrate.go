package runtime

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/aqplatform/iqdeploymcp/internal/docker"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// Состояние миграций (ворк 005, ADR-106): runner (образ миграций отдельно от приложения) и
// app (миграции внутри образа приложения, каталог migrations_dir).
// Живучесть схемы данных между слотами обеспечивают тома: они не привязаны к контейнеру.

// stateful — stateful-профиль (миграции обязательны перед запуском кандидата).
func stateful(m manifest.Manifest) bool {
	return m.DB != nil && m.Profile == "stateful_with_bundled_db"
}

// prepareDatabase — до запуска кандидата: проверка версий и миграция с журналом.
func (e *Engine) prepareDatabase(ctx context.Context, opID string, rel Release, env string) (string, error) {
	m := rel.Manifest
	if !stateful(m) {
		return "", nil
	}
	from, err := e.SchemaVersion(ctx, rel.Product, env)
	if err != nil {
		return "", err
	}
	target := m.DB.TargetVersion
	if from == target {
		return fmt.Sprintf("схема уже %d", target), nil
	}
	if from > target {
		// Понижение схемы без restore не выполняется (IQD-DB-003).
		if m.DB.BackwardCompatible {
			return fmt.Sprintf("обратная совместимость: схема %d, релиз %d", from, target), nil
		}
		return "", fmt.Errorf("ROLLBACK_INCOMPATIBLE: схема %d несовместима с релизом %d", from, target)
	}
	if target < m.DB.MinCompatibleVersion {
		return "", fmt.Errorf("PLAN_STALE: релиз %d требует схему ≥ %d", target, m.DB.MinCompatibleVersion)
	}
	// Схему меняем только после проверки, что точка восстановления возможна (ворк 005 добавит бэкап).
	if err := e.Step(ctx, opID, "migrate", func() error {
		return e.migrate(ctx, rel, env, from, target)
	}); err != nil {
		return "", err
	}
	if err := e.SetSchemaVersion(ctx, rel.Product, env, target); err != nil {
		return "", err
	}
	return fmt.Sprintf("схема %d→%d", from, target), nil
}

// migrate запускает мигратор ровно один раз (journal + метка запуска).
func (e *Engine) migrate(ctx context.Context, rel Release, env string, from, target int) error {
	m := rel.Manifest
	name := fmt.Sprintf("iqd-migrate-%s-%s-%d-%d", rel.Product, env, from, target)
	e.RemoveContainerSoft(ctx, name)
	timeout := time.Duration(m.DB.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	envv, err := e.BuildEnv(runCtx, m, map[string]string{
		"IQD_TARGET_SCHEMA_VERSION":  strconv.Itoa(target),
		"IQD_CURRENT_SCHEMA_VERSION": strconv.Itoa(from),
	})
	if err != nil {
		return err
	}
	spec := docker.ContainerSpec{
		Name: name, Env: envv, Networks: []string{intNet(rel.Product)},
		CPUs: m.Resources.CPUs, Memory: memBytes(m.Resources.MemoryLimit), PidsLimit: m.Resources.PidsLimit,
		Labels:  map[string]string{"iqd.managed": "true", "iqd.product": rel.Product, "iqd.role": "migrator"},
		Binds:   e.bindsFor(ctx, rel.Product, env, m),
		OneShot: true,
		// Мигратор должен иметь право писать в том данных (uid приложения, IQD-VOL-002).
		User: m.AppUser(),
	}
	switch m.DB.Lifecycle {
	case "runner":
		image, digest := m.DB.RunnerImage, m.DB.RunnerDigest
		if digest == "" {
			digest = m.Artifact.Digest
		}
		if err := e.ensureImage(runCtx, image, digest); err != nil {
			return err
		}
		spec.Image = imageRef(image, digest)
		if len(m.DB.MigrateCommand) > 0 {
			spec.Entrypoint = append([]string{}, m.DB.MigrateCommand...)
			spec.Cmd = append([]string{}, m.DB.MigrateArgs...)
		}
	case "app":
		if err := e.ensureImage(runCtx, m.Artifact.Image, m.Artifact.Digest); err != nil {
			return err
		}
		spec.Image = imageRef(m.Artifact.Image, m.Artifact.Digest)
		// Миграции выполняются внутри образа приложения: переопределяем ENTRYPOINT,
		// чтобы контейнер не запустил сервер вместо мигратора.
		spec.Entrypoint = append([]string{}, m.DB.MigrateCommand...)
		spec.Cmd = append([]string{"up", m.DB.MigrationsDir}, m.DB.MigrateArgs...)
	default:
		return fmt.Errorf("UNSUPPORTED_LIFECYCLE: %q", m.DB.Lifecycle)
	}
	id, err := e.D.CreateContainer(runCtx, spec)
	if err != nil {
		return err
	}
	defer e.RemoveContainerSoft(ctx, name)
	if err := e.D.Start(runCtx, id); err != nil {
		return err
	}
	// Ждём завершения мигратора.
	for {
		ct, err := e.D.Inspect(runCtx, id)
		if err != nil {
			return err
		}
		if !ct.State.Running {
			if ct.State.ExitCode != 0 {
				logs, _ := e.D.Logs(ctx, id, 50, 64<<10)
				return fmt.Errorf("MIGRATION_FAILED: мигратор завершился с кодом %d\n%s",
					ct.State.ExitCode, genericMask(string(logs)))
			}
			return nil
		}
		select {
		case <-runCtx.Done():
			return fmt.Errorf("MIGRATION_FAILED: таймаут %s", timeout)
		case <-time.After(time.Second):
		}
	}
}

// SchemaVersion читает текущую версию схемы данных продукта (таблица iqd_schema_state).
func (e *Engine) SchemaVersion(ctx context.Context, product, env string) (int, error) {
	var v int
	err := e.L.DB().QueryRowContext(ctx, `SELECT value FROM edge_state WHERE kind='schema_version' AND key=?`,
		product+"/"+env).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// SetSchemaVersion фиксирует новую версию схемы.
func (e *Engine) SetSchemaVersion(ctx context.Context, product, env string, v int) error {
	_, err := e.L.DB().ExecContext(ctx, `INSERT INTO edge_state(kind,key,value,updated_at)
		VALUES('schema_version',?,?,?) ON CONFLICT(kind,key) DO UPDATE SET value=excluded.value,
		updated_at=excluded.updated_at`, product+"/"+env, strconv.Itoa(v), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// DumpDatabase — логический дамп (pg_dump через сервисный контейнер). Возвращает путь к файлу
// внутри тома IQD или ошибку. Реализуется в ворке 005 вместе с проверкой восстановления.
func (e *Engine) DumpDatabase(ctx context.Context, product, env string) (string, error) {
	return "", fmt.Errorf("BACKUP_FAILED: логический дамп появится в ворке 005")
}
