# Ворк 010 — GitHub-ready: репорт

## Что сделано

| Изменение | Файл |
|---|---|
| README для GitHub: описание, быстрый старт, публикация (quick/Cloudflare), ключи/scopes, подключение агента, архитектура, CLI, разработка, безопасность | `README.md` |
| Отдельный git-репозиторий продукта (ветка `main`), два коммита | `.git/` |
| `go mod tidy`: `golang.org/x/crypto`, `golang.org/x/term` — прямые зависимости | `go.mod`, `go.sum` |

## Проверка

| Проверка | Результат |
|---|---|
| `make ci` (gofmt, vet, test, lint_canon, state_model, check_schemas) | зелёный |
| В коммит не попали `var/`, `secrets/`, `*.sqlite*`, `*.key`, `*.token`, `.env*` | подтверждено `git diff --cached --name-only` |
| Коммиты | `af4b38f` сервис целиком; `8bbf614` README + tidy |

## Осталось / открытые вопросы владельцу

- **Q2 лицензия** — `LICENSE` не добавлен до ответа (AGPL-3.0 / BSL / MIT / private).
- **Q1** префикс ключей по умолчанию — сейчас `iqd_mcp_<role>_<prefix>_<secret>` по канону.
- **Cloudflare Access (service token)** — не включён; нужно ваше подтверждение сценария.
- **`iqd install` с живой зоной Cloudflare** — не прогонялся (нужна ваша зона и токен).
- `direct`-драйвер (Caddy+ACME) описан ADR, в мастере не выбирается.
