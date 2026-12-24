# ADR-112. Двухуровневая поддержка Windows и отчётность о платформе

**Статус:** Proposed · **Дата:** 24.12.2026
**Связано:** IQD-WIN-001, IQD-WIN-016, IQD-GOV-002, IQD-GOV-005

## Контекст
Приёмка 0.3.0 на реальном хосте (Windows 10 Pro build 19041.388, Docker Desktop 4.11.1,
Engine 20.10.17) показала: рантайм полностью работоспособен (named pipe, DACL, задачи,
MCP-цикл, blue/green, rollback), но `scripts\windows\install.ps1` жёстко отказывает на
preflight, потому что канон `IQD-WIN-001` заявляет только Windows 10 22H2 (19045+) и
Windows 11. При этом `run_local.ps1` ОС не проверяет вовсе — поведение несогласовано,
а пользователь на рабочей машине получает тупик установки без объяснения.

## Решение
1. Поддержка Windows — **два уровня**:
   - `supported`: Windows 10 22H2 (build 19045+) и Windows 11 — полная поддержка;
   - `unsupported`: Windows 10 build 19041–19044 — установка и работа **разрешены с явным
     предупреждением**; статус честно отражается в `get_capabilities.platform`
     (`support: "unsupported"`, `windows_build: 19041`), в `/healthz` — поле
     `platform_support`; в логах старта — предупреждение.
   - Вне Windows 10/11 (Server, build < 19041) — жёсткий отказ preflight.
2. Пороги и классификация — чистая функция `platform.WindowsSupportTier(build, caption)`
   (табличные тесты на всех ОС); чтение build — из реестра
   (`HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion`, `CurrentBuildNumber`,
   `InstallationType`) в `platform_windows.go`, без `GetVersionEx`.
3. PowerShell-скрипты используют те же пороги (общий `scripts/windows/lib.ps1`):
   `install.ps1` и `run_local.ps1 up` печатают предупреждение и продолжают для 19041–19044,
   отказывают только вне Windows 10/11.
4. Формулировка `IQD-WIN-001` дополняется уровнями поддержки (Proposed в каноне 13).

## Последствия
- Владелец на 19041 ставит и обновляет IQD одной командой; статус «unsupported» виден
  в API и документации, гарантии для 22H2+/11 не размываются.
- `get_capabilities` получает аддитивные поля; существующие клиенты не ломаются.
- Linux-путь не меняется: `SupportTier()` возвращает `supported`.

## Проверка
Табличные тесты `windowsSupportTier` (19041, 19044, 19045, 22000, Server, не-Windows);
тест `get_capabilities.platform`; PS-тест preflight; приёмка AC1 на 19041 и 22H2+.

## Условия пересмотра
Исключение 19041–19044 из поддержки — если на референсной машине проявятся дефекты
рантайма; расширение на Server — отдельный ADR.
