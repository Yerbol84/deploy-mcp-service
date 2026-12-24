# Work 015 — PLAN

Статус: анализ и дизайн готовы; реализация после ответов владельца на вопросы §7
`ANALYSIS.md` (R2 — вариант B/жёсткий гейт; R3 — ненулевой код CLI).

1. **Анализ R1–R6** (сделано): `ANALYSIS.md`, скрытые дефекты R1b/R6b/R6c.
2. **Документы/ADR/канон** (сделано): `README.md`, `DESIGN.md`, `PLAN.md`;
   ADR-112…114 (Proposed); `IQD-WIN-015…017` в каноне 13 (Proposed).
3. **R1** (план): `scripts/windows/lib.ps1` (`Invoke-NativeQuiet`, `Test-DockerReady`,
   `Get-WindowsSupportTier`), правки `run_local.ps1` (up/status/key/uninstall),
   `install.ps1`, `ci.ps1`; PS-регрессия `scripts/windows/test-scripts.ps1`; шаг в
   CI-job `windows`.
4. **R6** (план): `config.Load` (Version/DataDir/SocketDir из аргументов), тест;
   `install.ps1 -Rebuild`; README/AGENTS «Обновление (Windows)».
5. **R4** (план): `newAdminCookie(pepper, secure)`, `apiLogin` Secure по схеме; тесты
   cookie/Bearer; документация Bearer admin-токена.
6. **R3** (план): `internal/edge/verify.go` (`VerifyPublicURL`), `QuickResult`,
   `SetupQuick`/`Runner.QuickTunnel`, CLI и мастер install, `edge status`; тесты.
7. **R2** (план): `platform.WindowsSupportTier`, реестр в `platform_windows.go`,
   `get_capabilities`/`healthz`, PS-предупреждение; тесты; правка `IQD-WIN-001`.
8. **R5** (план): пометка «experimental» в README/AGENTS + acceptance-чек-лист
   stateful на Windows в REPORT.
9. **Проверка** (план): `make ci`, `GOOS=windows go vet/build`, CI `windows`
   (PS-регрессия), регрессия Linux-пути.
10. **REPORT.md** и release notes 0.4.0 (после реализации).
