# ADR-108. Выравнивание MCP IQD с единым каноном AQ (09/10)

**Статус:** Proposed · **Дата:** 17.12.2026
**Связано:** AQ-MCP-003/004/007/008/009/010/011/013/014, IQD-MCP-001…009, IQD-SCOPE-004, ADR-103

## Решение — по пунктам
| AQ | Требование | IQD сейчас | Что делаем |
|---|---|---|---|
| AQ-MCP-003 | `POST /mcp`, Streamable HTTP | ✅ (IQD-MCP-001) | без изменений |
| AQ-MCP-004 | Bearer только из заголовка | ✅ | без изменений; `Origin` в `/mcp` → 403 |
| AQ-MCP-007 | `capabilities, health, list_docs, read_doc, integration_check` | частично (`get_capabilities`, `get_node_health`) | **добавляем `list_docs`, `read_doc`, `integration_check`** (только чтение, без новых прав) |
| AQ-MCP-008 | `structuredContent` + текстовый summary | ✅ (`data`) | добавляем текстовый `content[].text` в каждый ответ |
| AQ-MCP-009 | `idempotency_key` в изменяющих | ✅ `deploy_release` и др. | расширяем на все мутирующие |
| AQ-MCP-010 | Префиксы `_mk_`/`_sk_` | ❌ `iqd_mon/op_` | **Q1 владельцу**: `iqd_mcp_<role>_…` + `iqd_sk_`; до решения — старый формат |
| AQ-MCP-011 | docs через MCP и `service://docs/<slug>` | ❌ | `list_docs`/`read_doc` + resource `iqd://docs/<slug>` (встроенные .md в бинарник) |
| AQ-MCP-013 | Каталог MCP-серверов в Registry | n/a для self-hosted | `integration_check --registry` опционален |
| AQ-MCP-014 | Версия в capabilities | ✅ | semver + `api_version` |

## Минимальный инструментарий (добавляется к 21 из канона)
| Инструмент | Права | Назначение |
|---|---|---|
| `list_docs` | M O | список встроенных доков (`deploy`, `keys`, `migrations`, `edge`, `agent-protocol`) |
| `read_doc` | M O | текст дока, `untrusted: false` (наш контент) |
| `integration_check` | M O | проверка связности: edge, docker, ledger, бэкап-таргет; результат — список ok/fail |
| `health` | M O | алиас `get_node_health` (оба имени, тот же ответ) |

**Ни один новый инструмент не меняет состояние.**

## Открыто
Изменение списка инструментов — по IQD-ADR-001 требует ADR; этот ADR и есть заявка. До принятия
инструменты **не добавляю** (кроме тестов в ворке 002, которые ветвятся на решение).

## Проверка
`T-MCP-020` набор обязательных AQ-MCP-007 присутствует; `T-MCP-021` `read_doc` не читает
файлы вне встроенного набора; `T-MCP-022` `integration_check` не возвращает времена/секреты;
`T-MCP-023` все ответы содержат `structuredContent` + text.
