#!/bin/sh
# Linux server helper. Never source .env as shell code.
set -eu
cd "$(dirname "$0")/.."
umask 077

usage() {
  printf '%s\n' 'Usage: sh scripts/deploy.sh demo|live [up|status|logs|down|backup|upgrade|rollback] [--secrets]' \
    '       sh scripts/deploy.sh demo|live verify|restore FILE [--secrets]' \
    '       sh scripts/deploy.sh live restore FILE --legacy-restore [--secrets]' \
    'Legacy restore requires the exact, paused pre-10 upgrade backup. Schemas 7 through 9 retain restore review.' \
    'Pending publications, manual repairs or active webhooks require a normal live restore.' \
    'Before upgrade or rollback, pause scheduling and wait for tasks and model calls to finish.' \
    'Rollback checks the original configuration, state schema, online settings and history.' \
    'For incompatible changes, preserve current data and restore the matching upgrade backup offline.' >&2
  exit 2
}

mode=${1:-}
action=${2:-up}
file=
case "$mode" in demo|live) ;; *) usage ;; esac
case "$action" in
  up|status|logs|down|backup|upgrade|rollback) ;;
  restore|verify)
    file=${3:-}
    [ -n "$file" ] && [ "$file" != --secrets ] && [ "$file" != --legacy-restore ] || usage
    if [ "${4:-}" = --legacy-restore ]; then
      [ "$mode" = live ] && [ "$action" = restore ] || usage
      action=legacy-restore
      shift
    fi
    shift ;;
  *) usage ;;
esac
secrets=${3:-}
case "$secrets" in ""|--secrets) ;; *) usage ;; esac
[ "$#" -le 3 ] || usage

# Verification is offline. Never execute code or Compose settings from backups.
if [ "$action" = verify ]; then
  exec python3 -I scripts/maintenance.py "$mode" verify "$file"
fi
case "$action" in
  logs|status) ;;
  *)
    # Lock the deployment directory itself, including first-run .env creation.
    exec 9< .
    flock -n 9 || { echo 'Another deployment is in progress or flock is unavailable.' >&2; exit 1; }
    ;;
esac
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
  case "$action" in
    backup|upgrade|restore|legacy-restore|rollback) python3 -I scripts/maintenance.py "$mode" "$action" "$file" -f compose.yaml "$@" ;;
    *) docker compose -f compose.yaml "$@" ;;
  esac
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
  backup|upgrade|restore|legacy-restore|rollback) compose ;;
esac
