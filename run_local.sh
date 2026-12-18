#!/usr/bin/env sh
# Единый скрипт локального запуска IQD (AQ-DEPLOY-008).
# Никаких host-процессов: только docker compose. Всё, что видит пользователь, — из контейнера.
set -eu
cd "$(dirname "$0")"

PORT=18880
VOLUME=iqdeploymcp-data
COMPOSE="docker compose -f compose.yaml"
# Вход владельца в дашборд: без токена дашборд закрыт. Для полигона — понятный дефолт.
export IQD_ADMIN_TOKEN="${IQD_ADMIN_TOKEN:-poligon-admin-token}"

log() { printf '\033[36m[iqd]\033[0m %s\n' "$*"; }
die() { printf '\033[31m[iqd] %s\033[0m\n' "$*" >&2; exit 1; }

need_docker() {
  docker info >/dev/null 2>&1 || die "Docker не запущен"
}

init_data() {
  # Данные узла — named volume iqdeploymcp-data (том создаётся Docker-ом с владельцем из образа).
  if docker run --rm -v "$VOLUME:/d" --entrypoint sh iqd:${IQD_VERSION:-0.2.0} -c 'test -f /d/ledger.sqlite' 2>/dev/null; then
    return 0
  fi
  log "первичная инициализация тома $VOLUME"
  $COMPOSE build iqd-executor >/dev/null
  # Первичная установка: секреты + scopes + bootstrap-ключ (показывается один раз).
  # Выбор публикации — [3] без edge (полигон локальный), дальше edge можно включить `iqd edge quick`.
  printf '3\n' | $COMPOSE run --rm --no-deps -T iqd-executor install
}

case "${1:-up}" in
  up)
    need_docker
    init_data
    log "сборка образа и запуск"
    $COMPOSE up -d --build iqd-executor iqd-serve
    log "жду healthcheck…"
    i=0
    while [ $i -lt 40 ]; do
      st=$(docker inspect -f '{{.State.Health.Status}}' iqd-serve 2>/dev/null || echo none)
      [ "$st" = healthy ] && break
      i=$((i+1)); sleep 1
    done
    [ "$st" = healthy ] || { $COMPOSE logs --tail=50; die "контейнер не стал healthy"; }
    log "готово: http://127.0.0.1:$PORT/  (healthz: /healthz)"
    ;;
  down)
    need_docker
    $COMPOSE down
    ;;
  status)
    need_docker
    docker ps --filter name=iqd-serve --format '{{.Names}}\t{{.Status}}\t{{.Ports}}'
    curl -fsS "http://127.0.0.1:$PORT/healthz" && echo
    ;;
  logs)
    need_docker
    $COMPOSE logs -f --tail=100
    ;;
  key)
    # ./run_local.sh key <scope> <role> <products-json> <caps-json>
    need_docker
    scope=${2:-op}; role=${3:-operator}
    products=${4:-["*"]}
    caps=${5:-["logs:read","deploy:execute"]}
    $COMPOSE run --rm --no-deps iqd-executor cli scope-create --name "$scope" --role "$role" \
      --products "$products" --caps "$caps" 2>/dev/null || true
    log "ключ (показывается один раз):"
    $COMPOSE run --rm --no-deps iqd-executor cli key-create --scope "$scope"
    ;;
  exec)
    shift
    need_docker
    $COMPOSE exec iqd-executor "$@"
    ;;
  *)
    echo "usage: $0 {up|down|status|logs|key [scope] [role] [products] [caps]|exec <cmd>}" >&2
    exit 2
    ;;
esac
