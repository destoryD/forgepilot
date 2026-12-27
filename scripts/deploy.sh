#!/bin/sh
# Linux server helper. Never source .env as shell code.
set -eu
cd "$(dirname "$0")/.."
umask 077

usage() {
  printf '%s\n' 'Usage: sh scripts/deploy.sh demo|live [up|status|logs|down|backup] [--secrets]' >&2
  exit 2
}

mode=${1:-}
action=${2:-up}
secrets=${3:-}
case "$mode" in demo|live) ;; *) usage ;; esac
case "$action" in up|status|logs|down|backup) ;; *) usage ;; esac
case "$secrets" in ""|--secrets) ;; *) usage ;; esac
[ "$#" -le 3 ] || usage

docker compose version >/dev/null
if [ "$action" = up ] && [ "$mode" = demo ] && [ -z "$secrets" ] &&
   [ ! -e .env ] && [ -z "${FORGEPILOT_TOKEN:-}" ] && [ -z "${FORGEPILOT_TOKEN_FILE:-}" ]; then
  token=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  [ "${#token}" -eq 64 ] || { echo 'Unable to generate dashboard token' >&2; exit 1; }
  ( set -C; printf 'FORGEPILOT_TOKEN=%s\nFORGEPILOT_PORT=8080\n' "$token" > .env )
  unset token
  echo 'Created a local .env (0600). Read FORGEPILOT_TOKEN there to sign in.'
fi
if [ "$mode" = live ] && [ -z "${FORGEPILOT_DOCKER_GID:-}" ] &&
   ! grep -Eq '^FORGEPILOT_DOCKER_GID=[0-9]+[[:space:]]*$' .env 2>/dev/null; then
  socket=${FORGEPILOT_DOCKER_SOCKET:-/var/run/docker.sock}
  [ -S "$socket" ] || { echo 'Set FORGEPILOT_DOCKER_SOCKET and FORGEPILOT_DOCKER_GID for this host' >&2; exit 1; }
  FORGEPILOT_DOCKER_GID=$(stat -c '%g' "$socket")
  export FORGEPILOT_DOCKER_GID
fi

compose() {
  if [ "$secrets" = --secrets ]; then set -- -f compose.secrets.yaml "$@"; fi
  if [ "$mode" = live ]; then set -- -f compose.live.yaml "$@"; fi
  docker compose -f compose.yaml "$@"
}

case "$action" in
  up)
    compose config --quiet
    compose up -d --build --wait --wait-timeout 120
    printf 'Dashboard: http://%s\n' "$(compose port forgepilot 8080)"
    ;;
  status) compose ps ;;
  logs) compose logs --tail=120 ;;
  down) compose down ;;
  backup)
    mkdir -p backups
    file=$(mktemp "backups/$mode-$(date -u +%Y%m%dT%H%M%SZ)-XXXXXX")
    if compose exec -T forgepilot cat "/var/lib/forgepilot/$mode.json" > "$file" && [ -s "$file" ]; then
      mv "$file" "$file.json"
      printf 'Saved %s.json\n' "$file"
    else
      echo 'Backup failed, check that the selected mode is running.' >&2
      exit 1
    fi
    ;;
esac
