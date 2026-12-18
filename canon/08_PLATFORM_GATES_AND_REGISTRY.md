# 08. Платформенные гейты

```
Check(ctx, {product_id, profile, version, domains, env_names, secret_refs})
 → {status: pass|fail|unavailable, findings[], checked_at, policy_version}
```
Адаптеры: `none`, `static_policy`, `http_registry`, `oidc_client`, `vulnerability`.

Пример: продукт не зарегистрирован → `GATE_FAILED`: «Зарегистрируйте billing-service в Registry, задайте OIDC client_id и redirect URI».

| ID | Правило | Обоснование | Проверка |
|---|---|---|---|
| IQD-GATE-001 | Адаптер только читает | Платформа не обходится | Mock |
| IQD-GATE-002 | Обязательный гейт `unavailable` блокирует | Fail-closed | Отключить Registry |
| IQD-GATE-003 | Набор гейтов задаёт admin, не манифест и не агент | Проверки не самоотключаются | Тест |
| IQD-GATE-004 | Повтор перед выполнением плана, результат в доказательствах | Состояние меняется | `PLAN_STALE` |
| IQD-GATE-005 | Для платформенных продуктов проверяются регистрация, статус, SSO-клиент, домены, переменные | Полный pre-flight | Контрактные тесты |
| IQD-GATE-006 | Аварийный откат на ранее прошедший релиз не блокируется отказом Registry; факт пишется в аудит | Восстановление важнее | E2E |
| IQD-GATE-007 | Адаптер передаёт только перечисленные поля, не значения секретов | Минимизация данных | Снимок запроса |
