# Work 015 — PLAN

Статус: реализовано в 0.4.0. Открытые вопросы §7 `ANALYSIS.md` решены по рекомендациям:
R2 — вариант B (двухуровневая поддержка), R3 — ненулевой код CLI `edge quick`.

1. **Анализ R1–R6** (сделано): `ANALYSIS.md`, скрытые дефекты R1b/R6b/R6c.
2. **Документы/ADR/канон** (сделано): `README.md`, `DESIGN.md`, `PLAN.md`;
   ADR-112…114 (Proposed); `IQD-WIN-015…018` в каноне 13 (Proposed).
3. **R1** (сделано): `scripts/windows/lib.ps1` (`Invoke-NativeQuiet`, `Test-DockerReady`,
   `Get-WindowsSupportTier`), правки `run_local.ps1` (up/status/key/uninstall),
   `install.ps1`, `ci.ps1`; PS-регрессия `scripts/windows/test-scripts.ps1`; шаг в
   CI-job `windows`.
4. **R6** (сделано): `config.Load` (Version/DataDir/SocketDir из аргументов), тест;
   `install.ps1 -Rebuild`; README/AGENTS «Обновление (Windows)».
5. **R4** (сделано): `newAdminCookie(pepper, secure)`, `apiLogin` Secure по схеме; тесты
   cookie/Bearer; документация Bearer admin-токена.
6. **R3** (сделано): `internal/edge/verify.go` (`VerifyPublicURL`), `QuickResult`,
   `SetupQuick`/`Runner.QuickTunnel`, CLI и мастер install, `edge status`; тесты.
7. **R2** (сделано): `platform.WindowsSupportTier`, реестр в `platform_windows.go`,
   `get_capabilities`/`healthz`, PS-предупреждение; тесты; правка `IQD-WIN-001`.
8. **R5** (сделано): пометка «experimental» в README/AGENTS + acceptance-чек-лист
   stateful на Windows в REPORT.
9. **Проверка** (сделано): `make ci`, `GOOS=windows go vet/build`, CI `windows`
   (PS-регрессия), регрессия Linux-пути.
10. **REPORT.md** и release notes 0.4.0 (сделано).
