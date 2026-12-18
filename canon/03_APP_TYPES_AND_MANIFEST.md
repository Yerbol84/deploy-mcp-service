# 03. Профили и манифест

| Профиль | Этап | Выкладка | Особые требования |
|---|---|---|---|
| `stateless_web_api` | 1 | swap | нет постоянных томов |
| `stateless_with_external_db` | 1 | swap после проверки схемы | `db.mode: external` |
| `stateful_with_bundled_db` | 1 | swap / expand / guarded | `db.mode: bundled`; SQLite всегда guarded |
| `static_frontend` | 1 | swap | хэшированные ассеты, без секретов |
| `worker_service` | 1 | stop-old, start-new | heartbeat или команда |
| `scheduled_job` | 2 | замена расписания | `schedule`, overlap запрещён |
| `network_service` | 2 | recreate с простоем | TCP/UDP-порты по гранту |
| `backing_service` | 2 | бэкап + recreate | только образ из каталога узла |

Один продукт может иметь дополнительные процессы из того же образа (`processes`): фоновые обработчики и cron. Процесс с `writes_db: true` считается writer.

## Пример
```json
{
  "api_version": "iqd/v1",
  "product_id": "billing-service",
  "version": "1.4.2",
  "profile": "stateful_with_bundled_db",
  "artifact": {"image": "iqd.local/billing-service", "digest": "sha256:1111111111111111111111111111111111111111111111111111111111111111", "platform": "linux/amd64"},
  "resources": {"cpus": 1.0, "memory_limit": "512M", "memory_reservation": "256M", "pids_limit": 256},
  "env": [
    {"name": "APP_ENV", "value": "production"},
    {"name": "STRIPE_KEY", "secret_ref": "billing-service/stripe_key"}
  ],
  "healthcheck": {"type": "http", "path": "/healthz", "expected_status": 200, "interval_seconds": 2, "timeout_seconds": 2, "retries": 3, "start_timeout_seconds": 60},
  "network": {"internal_port": 8080, "expose": true, "egress": "internet", "domains": ["billing.example.com"]},
  "maintenance_page_path": "static/maintenance.html",
  "retry_after_seconds": 60,
  "db": {
    "mode": "bundled", "engine": "postgres", "engine_version": "17",
    "url_env": "DATABASE_URL",
    "resources": {"cpus": 1.0, "memory_limit": "768M", "memory_reservation": "384M", "pids_limit": 256},
    "target_version": 14, "min_compatible_version": 14, "backward_compatible": false,
    "migrate_command": ["./billing", "migrate", "up"],
    "status_command": ["./billing", "migrate", "status", "--json"],
    "migrations_dir": "migrations", "timeout_seconds": 120, "lock_timeout_ms": 5000
  },
  "processes": [
    {"name": "mailer", "kind": "worker", "command": ["./billing", "mailer"], "writes_db": true,
     "resources": {"cpus": 0.25, "memory_limit": "128M", "memory_reservation": "64M", "pids_limit": 64},
     "healthcheck": {"type": "heartbeat", "max_age_seconds": 60, "interval_seconds": 15, "timeout_seconds": 5, "retries": 3}}
  ]
}
```

## Два уровня проверки
**Схема** проверяет форму. **Семантический валидатор** проверяет: reservation ≤ limit; `secret_ref` в пространстве своего продукта; `min_compatible_version` ≤ `target_version`; уникальность имён процессов; гранты на домены, порты и зависимости; `url_env` не пересекается с `env`; ресурсы помещаются на узле.

## Правила
| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-APP-001 | Один профиль на продукт; смена только с подтверждением admin | Меняется модель риска | `PROFILE_CHANGE_DENIED` |
| IQD-APP-002 | Стратегию выбирает планировщик, не агент | Детерминизм | Табличные тесты |
| IQD-APP-003 | Stateless-профили не имеют постоянных томов | Нет скрытого состояния | Схема |
| IQD-APP-004 | Фоновый процесс имеет проверку прогресса | Живой PID не означает работу | Зависший worker |
| IQD-APP-005 | Все процессы продукта выкладываются одним релизом; новые writers запускаются только после открытия трафика | Согласованные версии; restore не теряет их записи | E2E порядка |
| IQD-APP-006 | Конкурентность singleton-процессов объявляется; по умолчанию две версии не работают вместе | Нет двойной обработки | Тест swap |
| IQD-MAN-001 | Неизвестные поля отклоняются | Опечатка не отключает защиту | Негативные тесты |
| IQD-MAN-002 | Релиз неизменяем; идентичность: SHA-256 канонического JSON (RFC 8785) и digest | Выполняется проверенное | Тест подмены |
| IQD-MAN-003 | Образ задаётся digest | Теги изменяемы | `IMAGE_NOT_PINNED` |
| IQD-MAN-004 | Имена соответствуют шаблону схемы, пути строит IQD | Нет обхода каталогов | Fuzz |
| IQD-MAN-005 | Значения секретов в манифесте запрещены; подозрительное значение `value` отклоняется | Нет секретов в Git | Сканер |
| IQD-MAN-006 | Нет privileged, devices, cap_add, host network/pid, docker.sock, host-путей | Защита узла | Негативный набор |
| IQD-MAN-007 | Манифест не выдаёт прав: домены, внешние порты, зависимости и чужие ресурсы требуют гранта | Ключ агента не расширяет свою область | `GRANT_REQUIRED` |
| IQD-MAN-008 | Узел поддерживает текущую и предыдущую `api_version` | Эволюция без поломок | Тесты совместимости |
| IQD-MAN-009 | Учётные данные bundled БД создаёт IQD: отдельные роли приложения и мигратора, выдача через `url_env` и `migrator_url_env` | Минимальные права, пароли не видит агент | Проверка ролей БД |
