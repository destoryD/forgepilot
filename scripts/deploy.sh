#!/bin/sh
# Linux server helper. Never source .env as shell code.
set -eu
cd "$(dirname "$0")/.."
umask 077

usage() {
  printf '%s\n' 'Usage: sh scripts/deploy.sh demo|live [doctor|up|status|logs|down|backup|reload|upgrade|rollback] [--secrets]' \
    '       sh scripts/deploy.sh demo|live doctor|up|upgrade --prebuilt [--secrets]' \
    '       sh scripts/deploy.sh demo|live verify|restore FILE [--secrets]' \
    '       sh scripts/deploy.sh live restore FILE --legacy-restore [--secrets]' \
    'Legacy restore requires the exact, paused pre-10 upgrade backup. Schemas 7 through 9 retain restore review.' \
    'Pending publications, manual repairs or active webhooks require a normal live restore.' \
    'Before reload, upgrade or rollback, pause scheduling and wait for tasks and model calls to finish.' \
    'For credential changes, pause and back up first, replace the files, then reload the running images.' \
    'Rollback checks the original configuration, state schema, online settings and history.' \
    'For incompatible changes, preserve current data and restore the matching upgrade backup offline.' >&2
  exit 2
}

valid_demo_port() {
  # Bound the decimal string before the shell's numeric comparison.
  # Docker accepts 0 to allocate a host port dynamically.
  case "$1" in ''|*[!0123456789]*|??????*) return 1 ;; esac
  [ "$1" -le 65535 ]
}

mode=${1:-}
action=${2:-up}
file=
prebuilt=
secrets=
case "$mode" in demo|live) ;; *) usage ;; esac
case "$action" in
  --prebuilt) action=up; prebuilt=1 ;;
  doctor|up|status|logs|down|backup|reload|upgrade|rollback) ;;
  restore|verify)
    file=${3:-}
    case "$file" in ""|--secrets|--legacy-restore|--prebuilt) usage ;; esac
    if [ "${4:-}" = --legacy-restore ]; then
      [ "$mode" = live ] && [ "$action" = restore ] || usage
      action=legacy-restore
      shift
    fi
    shift ;;
  *) usage ;;
esac
if [ "$#" -gt 1 ]; then shift 2; else shift; fi
for option in "$@"; do
  case "$option" in
    --secrets) [ -z "$secrets" ] || usage; secrets=--secrets ;;
    --prebuilt)
      [ -z "$prebuilt" ] || usage
      case "$action" in doctor|up|upgrade) prebuilt=1 ;; *) usage ;; esac ;;
    *) usage ;;
  esac
done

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

bootstrap=
if [ "$action" = up ] && [ "$mode" = demo ] && [ -z "$secrets" ] &&
   [ ! -e .env ] && [ -z "${FORGEPILOT_TOKEN:-}" ] && [ -z "${FORGEPILOT_TOKEN_FILE:-}" ]; then
  bootstrap=1
fi

# Skipping the local .env can silently switch projects and data volumes.
# Normalize common false values before Compose parses its own settings.
if [ -f .env ] || [ -n "$bootstrap" ]; then
  case "${COMPOSE_DISABLE_ENV_FILE:-}" in
    ''|0|[Ff]|[Ff][Aa][Ll][Ss][Ee]|[Nn]|[Nn][Oo]|[Oo][Ff][Ff]) unset COMPOSE_DISABLE_ENV_FILE ;;
  esac
  if [ -n "${COMPOSE_DISABLE_ENV_FILE:-}" ] || [ -n "${COMPOSE_ENV_FILES:-}" ]; then
    echo 'Compose must read the local .env. Run unset COMPOSE_DISABLE_ENV_FILE COMPOSE_ENV_FILES and retry.' >&2
    exit 1
  fi
fi

# A leftover export takes precedence over the project saved on first up.
# Compare only a literal assignment. Leave interpolation to Compose, and
# ignore assignment-like lines inside other variables' quoted values.
if [ -f .env ] && [ "${COMPOSE_PROJECT_NAME+x}" = x ]; then
  saved_project=$(LC_ALL=C awk '
    function closes(line, mark) {
      gsub(/\\./, "", line)
      return index(line, mark)
    }
    NR == 1 { sub(/^\357\273\277/, "") }
    quote != "" {
      if (closes($0, quote)) quote = ""
      next
    }
    { sub(/^[[:space:]]*(export[[:space:]]+)?/, "") }
    /^COMPOSE_PROJECT_NAME[[:space:]]*$/ { name = ""; next }
    /^[^#:=]+[:=]/ {
      project = /^COMPOSE_PROJECT_NAME[[:space:]]*[:=]/
      if (project) name = ""
      sub(/^[^:=]+[:=][[:space:]]*/, "")
      if (/^["\047]/) {
        mark = substr($0, 1, 1)
        if (!closes(substr($0, 2), mark)) { quote = mark; next }
        sub(/#.*/, "")
        sub(/[[:space:]]+$/, "")
        if (substr($0, length($0), 1) != mark) next
        $0 = substr($0, 2, length($0)-2)
      } else {
        sub(/[[:space:]]+#.*/, "")
        sub(/[[:space:]]+$/, "")
      }
      if (project && /^[a-z0-9][a-z0-9_-]*$/) name = $0
    }
    END { print name }' .env)
  if [ -n "$saved_project" ] && [ "$saved_project" != "$COMPOSE_PROJECT_NAME" ]; then
    echo 'COMPOSE_PROJECT_NAME conflicts with .env. Run unset COMPOSE_PROJECT_NAME and retry.' >&2
    exit 1
  fi
fi
docker compose version >/dev/null
if [ -n "$bootstrap" ]; then
  # Keep the selected port and project for maintenance from a new shell.
  demo_port=${FORGEPILOT_PORT:-8080}
  valid_demo_port "$demo_port" || { echo 'FORGEPILOT_PORT must be a decimal port from 0 to 65535.' >&2; exit 1; }
  demo_project=${COMPOSE_PROJECT_NAME:-}
  # Match maintenance.py. Leave the directory-based default to Compose.
  case "$demo_project" in
    [-_]*|*[!abcdefghijklmnopqrstuvwxyz0123456789_-]*)
      echo 'COMPOSE_PROJECT_NAME must start with a lowercase letter or digit and use only a-z, 0-9, _ or -.' >&2
      exit 1 ;;
  esac
  token=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
  [ "${#token}" -eq 64 ] || { echo 'Unable to generate dashboard token' >&2; exit 1; }
  (
    set -C
    {
      printf 'FORGEPILOT_TOKEN=%s\nFORGEPILOT_PORT=%s\n' "$token" "$demo_port"
      if [ -n "$demo_project" ]; then printf 'COMPOSE_PROJECT_NAME=%s\n' "$demo_project"; fi
    } > .env
  )
  # An exported empty value would mask the new credential in .env.
  unset token FORGEPILOT_TOKEN
  echo 'Created a local .env (0600). Read FORGEPILOT_TOKEN there to sign in.'
fi
docker_group() {
  case ${FORGEPILOT_DOCKER_GID:-} in
    '') ;;
    *[!0-9]*) echo 'FORGEPILOT_DOCKER_GID must be numeric.' >&2; exit 1 ;;
    *) return ;;
  esac
  # Let Compose interpret .env. Only classify the two literal settings here.
  # Never interpolate a path from the file or stat a different Docker socket.
  if [ -f .env ]; then
    settings=$(LC_ALL=C awk '
      { sub(/^\357\273\277/, ""); sub(/^[[:space:]]*(export[[:space:]]+)?/, "") }
      /^FORGEPILOT_DOCKER_(GID|SOCKET)[[:space:]]*[:=]/ {
        group = /^FORGEPILOT_DOCKER_GID/
        sub(/^[^:=]+[:=][[:space:]]*/, "")
        sub(/[[:space:]]+#.*/, "")
        sub(/[[:space:]]+$/, "")
        if (/^".*"$/ || /^\047.*\047$/) $0 = substr($0, 2, length($0)-2)
        if (group) gid = $0
        else if ($0 != "" && $0 != "/var/run/docker.sock") custom = 1
      }
      END {
        if (gid ~ /^[0-9]+$/) print "set"
        else if (gid != "") print "invalid"
        else if (custom) print "custom"
      }' .env)
    case "$settings" in
      set) return ;;
      invalid) echo 'FORGEPILOT_DOCKER_GID must be numeric.' >&2; exit 1 ;;
      custom)
        if [ -z "${FORGEPILOT_DOCKER_SOCKET:-}" ]; then
          echo 'Set FORGEPILOT_DOCKER_GID in .env for the custom FORGEPILOT_DOCKER_SOCKET.' >&2
          exit 1
        fi ;;
    esac
  fi
  socket=${FORGEPILOT_DOCKER_SOCKET:-/var/run/docker.sock}
  [ -S "$socket" ] || { echo 'Set FORGEPILOT_DOCKER_SOCKET and FORGEPILOT_DOCKER_GID for this host' >&2; exit 1; }
  FORGEPILOT_DOCKER_GID=$(stat -c '%g' "$socket")
  export FORGEPILOT_DOCKER_GID
}
if [ "$mode" = live ]; then docker_group; fi

compose() {
  # An argument-free call delegates the maintenance action. Commands such
  # as "config --quiet" always use exactly the same Compose file selection.
  operation=${1:-}
  if [ "$secrets" = --secrets ]; then set -- -f compose.secrets.yaml "$@"; fi
  if [ "$mode" = live ]; then set -- -f compose.live.yaml "$@"; fi
  if [ -z "$operation" ]; then
    python3 -I scripts/maintenance.py "$mode" "${prebuilt:+prebuilt-}$action" "$file" -f compose.yaml "$@"
  else
    docker compose -f compose.yaml "$@"
  fi
}

source_up() {
  # Only a prior rollback needs an image selection cleared. Let Compose
  # resolve the project name, including overrides supplied through .env.
  for marker in backups/active-rollback-*-"$mode".json; do
    if [ -e "$marker" ] || [ -L "$marker" ]; then
      ( action=source-up; compose )
      return
    fi
  done
  compose up -d --no-build --wait --wait-timeout 120
}

case "$action" in
  doctor|up|reload|upgrade)
    if [ "$action" = upgrade ] && [ -z "$prebuilt" ]; then compose; exit 0; fi
    # A Compose parse diagnostic can include a line of .env.
    compose config --quiet >/dev/null 2>&1 || { echo 'Invalid Compose configuration. Check .env and Compose files.' >&2; exit 1; }
    if [ "$action" = reload ] || [ "$action" = upgrade ]; then compose; exit 0; fi
    if [ -n "$prebuilt" ]; then
      compose
    else
      compose build
      if [ "$mode" = live ]; then
        compose run --rm --no-deps -T forgepilot -doctor -listen :8080 -config /etc/forgepilot/config.json -runner-socket /run/forgepilot/runner.sock
        compose run --rm --no-deps -T runner -doctor -config /etc/forgepilot/config.json
      else
        compose run --rm --no-deps -T forgepilot -doctor -listen :8080
      fi
    fi
    if [ "$action" = up ]; then
      if [ -z "$prebuilt" ]; then source_up; fi
      address=$(compose port forgepilot 8080)
      printf 'Dashboard: http://%s\n' "$address"
      if [ "$mode" = live ] || [ -n "$secrets" ]; then
        echo 'Compose may reuse containers. For changes to mounted files, pause and back up first, then use reload.'
      fi
    fi
    ;;
  status) compose ps --all ;;
  logs) compose logs --tail=120 ;;
  down) compose down ;;
  backup|restore|legacy-restore|rollback) compose ;;
esac
