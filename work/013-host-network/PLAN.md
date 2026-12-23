# Work 013 — PLAN

1. **Анализ** (сделано): дерево чистое; найдены все точки — manifest validation,
   Deploy create-ветка, switchTo upstream, WaitHealthy, capabilities, schema.
   Docker-слой уже поддерживает HostNetwork (edge-туннели).
2. **Manifest**: `Network.Host` + правила IQD-NET-006 + schema + тесты.
3. **Runtime**: `HostPortBinding`, host-ветка Deploy (env `IQD_LISTEN_PORT`,
   без сетей/портов), `WaitHealthy` через host-gateway, `hostGatewayIP`,
   `switchTo` upstream + тесты.
4. **Capabilities/docs**: `get_capabilities`, README.
5. **CI**: `make ci` (lint/vet/test/verify) локально и в контейнере на сервере.
6. **Выкладка IQD**: сборка образа из репо, пересоздание `iqd-serve`, проверка
   `get_capabilities` и деплоя существующих продуктов (идемпотентность).
7. **Приёмка**: деплой Router 0.2.3 с `network.host=true` (ворк 24 в ex_ai_router),
   healthz через домен, замер стримов 12× — сравнение с bridge-бейзлайном 8/12.
8. **REPORT.md** с результатами и цифрами.
