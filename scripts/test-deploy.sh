#!/usr/bin/env bash
# Offline command sequencing only. Never consult an actual Docker daemon or .env.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
sh -n scripts/deploy.sh
project=$(mktemp -d "$PWD/.test-deploy.XXXXXXXX")
trap 'rm -rf -- "$project"' EXIT
mkdir "$project/bin" "$project/scripts"
cp scripts/deploy.sh "$project/scripts/"
cd "$project"
cat >bin/docker <<'SH'
#!/bin/sh
set -eu
line="docker $*"
printf '%s\n' "$line" >>trace
if [ -f .env ] && [ "${COMPOSE_DISABLE_ENV_FILE+x}" = x ]; then exit 20; fi
case "$line" in
  *' config --quiet')
    case ${CHECK_TOKEN:-} in
      generated) [ -z "${FORGEPILOT_TOKEN+x}" ] || exit 18 ;;
      explicit) [ "${FORGEPILOT_TOKEN:-}" = forbidden-value ] || exit 19 ;;
    esac ;;
esac
if [ "$line" = "$FAIL_AT" ]; then
  case "$line" in *' config --quiet') echo 'bad .env: forbidden-value' >&2 ;; esac
  exit 17
fi
case "$line" in *' port forgepilot 8080') echo '127.0.0.1:18080' ;; esac
SH
cat >bin/flock <<'SH'
#!/bin/sh
set -eu
printf 'flock %s\n' "$*" >>trace
[ "flock $*" != "$FAIL_AT" ]
SH
cat >bin/python3 <<'SH'
#!/bin/sh
set -eu
printf 'python3 %s\n' "$*" >>trace
[ "python3 $*" != "$FAIL_AT" ]
SH
chmod 700 bin/docker bin/flock bin/python3
export PATH="$project/bin:/usr/bin:/bin"
[[ $(command -v docker) == "$project/bin/docker" && $(command -v flock) == "$project/bin/flock" &&
   $(command -v python3) == "$project/bin/python3" ]]

fail() { echo "deploy stub test failed: $*" >&2; exit 1; }
fail_at=
vars=()
deploy() {
  local expected=$1 code=0
  shift
  : >trace
  env -i PATH="$PATH" FAIL_AT="$fail_at" "${vars[@]}" sh scripts/deploy.sh "$@" >output 2>&1 || code=$?
  if [[ $expected == ok ]]; then
    (( code == 0 )) || fail "unexpected rejection of $*"
  else
    (( code != 0 )) || fail "unsafe acceptance of $*"
  fi
  [[ ! -e sourced ]] || fail '.env was executed'
  if grep -Fq forbidden-value trace output; then fail 'sensitive input was printed'; fi
  if [[ -f original ]]; then cmp -s original .env || fail '.env changed'; fi
}

expect() {
  printf '%s\n' "$@" >expected
  cmp -s expected trace || fail 'incorrect Docker command or ordering'
}

header=('flock -n 9' 'docker compose version')
base='docker compose -f compose.yaml'
live="$base -f compose.live.yaml"
secure="$live -f compose.secrets.yaml"
run='run --rm --no-deps -T'
api='forgepilot -doctor -listen :8080'
live_api="$api -config /etc/forgepilot/config.json -runner-socket /run/forgepilot/runner.sock"
runner='runner -doctor -config /etc/forgepilot/config.json'
up='up -d --no-build --wait --wait-timeout 120'
port='port forgepilot 8080'
demo=("${header[@]}" "$base config --quiet" "$base build" "$base $run $api")
checks=("${header[@]}" "$secure config --quiet" "$secure build" "$secure $run $live_api" "$secure $run $runner")

# Explicit diagnostics never bootstrap credentials, even on failure.
fail_at="$base $run $api"
deploy reject demo doctor
expect "${demo[@]}"
[[ ! -e .env ]] || fail 'failed doctor created credentials'
fail_at=
vars=('FORGEPILOT_TOKEN=forbidden-value')
deploy ok demo doctor
expect "${demo[@]}"
[[ ! -e .env ]] || fail 'doctor created credentials'

# The service is resolved from .env unless an explicit process value wins.
# A generated credential must not be hidden by an exported empty string.
for kind in source prebuilt; do
  flags=()
  if [[ $kind == prebuilt ]]; then flags=(--prebuilt); fi
  vars=('CHECK_TOKEN=explicit' 'FORGEPILOT_TOKEN=forbidden-value')
  deploy ok demo up "${flags[@]}"
  [[ ! -e .env ]] || fail 'overwrote explicit credential'
  vars=('FORGEPILOT_TOKEN=' 'FORGEPILOT_TOKEN_FILE=forbidden-value')
  deploy ok demo up "${flags[@]}"
  [[ ! -e .env ]] || fail 'overwrote file credential'
  vars=('CHECK_TOKEN=generated' 'FORGEPILOT_TOKEN=' 'FORGEPILOT_PORT=0')
  deploy ok demo up "${flags[@]}"
  grep -qE '^FORGEPILOT_TOKEN=[a-f0-9]{64}$' .env || fail 'empty exported token hid generated credential'
  grep -qx 'FORGEPILOT_PORT=0' .env || fail 'lost dynamic port'
  mv .env "generated-$kind"
done

# A local project file must be honored on first up and all later operations.
reject_override() {
  deploy reject "$@"
  [[ ! -s trace ]] || expect 'flock -n 9'
  grep -Fq 'unset COMPOSE_DISABLE_ENV_FILE COMPOSE_ENV_FILES' output || fail 'missing Compose override diagnostic'
}
for override in COMPOSE_DISABLE_ENV_FILE=1 COMPOSE_ENV_FILES=forbidden-value; do
  vars=("$override")
  reject_override demo up
  reject_override demo up --prebuilt
  [[ ! -e .env ]] || fail 'created .env that Compose would not read'
done
# Without a local file or bootstrap, leave external configuration alone.
vars=('COMPOSE_ENV_FILES=forbidden-value')
deploy ok demo status
expect 'docker compose version' "$base ps --all"

# Bootstrap remains restricted to the first demo up without mounted secrets.
vars=()
demo_local='python3 -I scripts/maintenance.py demo prebuilt-doctor  -f compose.yaml'
deploy ok demo doctor --prebuilt
expect "${header[@]}" "$base config --quiet" "$demo_local"
[[ ! -e .env ]] || fail 'prebuilt doctor created credentials'
deploy ok demo up --prebuilt --secrets
expect "${header[@]}" "$base -f compose.secrets.yaml config --quiet" \
  "python3 -I scripts/maintenance.py demo prebuilt-up  -f compose.yaml -f compose.secrets.yaml" \
  "$base -f compose.secrets.yaml $port"
[[ ! -e .env ]] || fail 'prebuilt mounted-secret mode created credentials'
deploy ok demo --prebuilt
expect "${header[@]}" "$base config --quiet" \
  "python3 -I scripts/maintenance.py demo prebuilt-up  -f compose.yaml" "$base $port"
grep -qE '^FORGEPILOT_TOKEN=[a-f0-9]{64}$' .env || fail 'prebuilt up did not bootstrap a token'
grep -qx 'FORGEPILOT_PORT=8080' .env || fail 'wrong prebuilt default port'
if grep -q '^COMPOSE_PROJECT_NAME=' .env; then fail 'unexpected prebuilt project name'; fi
if grep -qE '[a-f0-9]{64}' trace output; then fail 'generated token exposed'; fi
if [[ $(uname -s) == Linux ]]; then [[ $(stat -c %a .env) == 600 ]] || fail '.env permissions'; fi
mv .env first-prebuilt
for selected in 18082 0; do
  vars=("FORGEPILOT_PORT=$selected")
  deploy ok demo up --prebuilt
  expect "${header[@]}" "$base config --quiet" \
    "python3 -I scripts/maintenance.py demo prebuilt-up  -f compose.yaml" "$base $port"
  grep -qx "FORGEPILOT_PORT=$selected" .env || fail 'prebuilt up lost the selected port'
  if grep -qE '[a-f0-9]{64}' trace output; then fail 'generated token exposed'; fi
  mv .env "first-prebuilt-$selected"
done
vars=()
deploy ok demo reload
expect "${header[@]}" "$base config --quiet" "python3 -I scripts/maintenance.py demo reload  -f compose.yaml"
[[ ! -e .env ]] || fail 'reload created credentials'
deploy ok demo up --secrets
mounted="$base -f compose.secrets.yaml"
expect "${header[@]}" "$mounted config --quiet" "$mounted build" "$mounted $run $api" "$mounted $up" "$mounted $port"
[[ ! -e .env ]] || fail 'mounted-secret mode created credentials'

# Validate before generating credentials. A malformed port must never add
# other settings to the new file or print the rejected value.
for invalid in -1 +80 65536 999999999999999999999999 '80:8080' ' 80' '80 ' forbidden-value $'80\nX=forbidden-value'; do
  vars=("FORGEPILOT_PORT=$invalid")
  deploy reject demo up
  expect "${header[@]}"
  [[ ! -e .env ]] || fail 'invalid port created credentials'
  grep -Fq 'FORGEPILOT_PORT' output || fail 'missing port diagnostic'
done
vars=('FORGEPILOT_PORT=65536')
deploy reject demo up --prebuilt
expect "${header[@]}"
[[ ! -e .env ]] || fail 'invalid prebuilt port created credentials'

# The shell that chose a project may go away even during the first up.
# Keep explicit names alongside the port. Omit empty names so Compose
# can continue to choose its normal directory-based default.
for kind in source prebuilt; do
  flags=()
  if [[ $kind == prebuilt ]]; then flags=(--prebuilt); fi
  for name in fp-demo 7_team-2 ''; do
    vars=("COMPOSE_PROJECT_NAME=$name" 'FORGEPILOT_PORT=18082')
    deploy ok demo up "${flags[@]}"
    grep -qx 'FORGEPILOT_PORT=18082' .env || fail 'project selection changed the port'
    if [[ -n $name ]]; then
      [[ $(grep '^COMPOSE_PROJECT_NAME=' .env) == "COMPOSE_PROJECT_NAME=$name" ]] ||
        fail "$kind up lost the selected Compose project"
    elif grep -q '^COMPOSE_PROJECT_NAME=' .env; then
      fail 'empty project name should use the Compose default'
    fi
    mv .env "first-$kind-project-${name:-empty}"
  done
  for invalid in -demo _demo Demo 'demo.team' 'a b' 'demo=forbidden-value' $'demo\nX=forbidden-value'; do
    vars=("COMPOSE_PROJECT_NAME=$invalid")
    deploy reject demo up "${flags[@]}"
    expect "${header[@]}"
    [[ ! -e .env ]] || fail 'invalid project name created credentials'
    grep -Fq 'COMPOSE_PROJECT_NAME' output || fail 'missing project name diagnostic'
  done
done

# A failed startup must leave the original project available for diagnosis.
vars=('COMPOSE_PROJECT_NAME=fp-first')
fail_at="$base config --quiet"
deploy reject demo up --prebuilt
expect "${header[@]}" "$base config --quiet"
grep -qx 'COMPOSE_PROJECT_NAME=fp-first' .env || fail 'failed startup lost the project'
fail_at=
cp .env original
for value in true TRUE tRuE 1 Yes on t Y forbidden-value; do
  vars=("COMPOSE_DISABLE_ENV_FILE=$value")
  reject_override demo status
done
for value in 0 FALSE fAlSe nO oFF f N ''; do
  vars=("COMPOSE_DISABLE_ENV_FILE=$value" 'COMPOSE_ENV_FILES=')
  deploy ok demo status
  expect 'docker compose version' "$base ps --all"
done
vars=('COMPOSE_ENV_FILES=forbidden-value,second')
reject_override demo down
reject_override live upgrade --prebuilt --secrets
reject_override demo restore file.json
vars=('COMPOSE_DISABLE_ENV_FILE=1' 'COMPOSE_ENV_FILES=forbidden-value')
deploy ok demo verify file.json
expect 'python3 -I scripts/maintenance.py demo verify file.json'
vars=('CHECK_TOKEN=explicit' 'FORGEPILOT_TOKEN=forbidden-value')
deploy ok demo up --prebuilt
reject_project() {
  deploy reject "$@"
  [[ ! -s trace ]] || expect 'flock -n 9'
  grep -Fq 'unset COMPOSE_PROJECT_NAME' output || fail 'missing project recovery instruction'
  if grep -Fq 'fp-first' output; then fail 'persisted project name exposed'; fi
}
vars=('COMPOSE_PROJECT_NAME=forbidden-value')
for action in up doctor down status logs backup reload upgrade rollback; do
  reject_project demo "$action"
done
reject_project demo up --prebuilt
reject_project demo restore file.json
reject_project live restore file.json --legacy-restore --secrets
reject_project live upgrade --prebuilt --secrets
deploy ok demo verify file.json
expect 'python3 -I scripts/maintenance.py demo verify file.json'
vars=('COMPOSE_PROJECT_NAME=')
reject_project demo down
vars=('COMPOSE_PROJECT_NAME=fp-first')
deploy ok demo up
expect "${demo[@]}" "$base $up" "$base $port"
vars=()
deploy ok demo up --prebuilt
expect "${header[@]}" "$base config --quiet" \
  "python3 -I scripts/maintenance.py demo prebuilt-up  -f compose.yaml" "$base $port"
mv .env project-on-first-failure
mv original original-project-on-first-failure

# Compose accepts quoted literals, whitespace, export, comments and CRLF.
vars=('COMPOSE_PROJECT_NAME=forbidden-value')
for assignment in '  export COMPOSE_PROJECT_NAME = "fp-first" # retained' \
                  "COMPOSE_PROJECT_NAME: 'fp-first'" 'COMPOSE_PROJECT_NAME=fp-first  # saved'; do
  printf '\357\273\277%s\r\n' "$assignment" >.env
  cp .env original
  reject_project demo backup
done

# Only a final literal setting binds the project. Do not read assignments
# from a multiline value, evaluate substitutions or invent an override.
cat >.env <<'ENV'
# COMPOSE_PROJECT_NAME=fp-first
EXAMPLE='first line with an escaped \' quote
COMPOSE_PROJECT_NAME=fp-first
last line'
EXAMPLE_TWO="another line
COMPOSE_PROJECT_NAME=fp-first
last line"
EXECUTE=$(touch sourced)
ENV
cp .env original
deploy ok demo status
expect 'docker compose version' "$base ps --all"
for value in '' 'forbidden-value' '${PREFIX:-fp-first}' '"${PREFIX}"'; do
  printf 'COMPOSE_PROJECT_NAME=fp-first\nCOMPOSE_PROJECT_NAME=%s\n' "$value" >.env
  cp .env original
  deploy ok demo status
  expect 'docker compose version' "$base ps --all"
done
mv .env project-formats
mv original original-project-formats

# Zero requests dynamic allocation. Empty and unset values default to 8080.
for selected in 9090 0 65535 ''; do
  vars=("FORGEPILOT_PORT=$selected")
  deploy ok demo up
  expect "${demo[@]}" "$base $up" "$base $port"
  grep -qx "FORGEPILOT_PORT=${selected:-8080}" .env || fail 'demo up lost the selected port'
  if grep -qE '[a-f0-9]{64}' trace output; then fail 'generated token exposed'; fi
  mv .env "first-${selected:-empty}"
done
vars=()
deploy ok demo
expect "${demo[@]}" "$base $up" "$base $port"
grep -qE '^FORGEPILOT_TOKEN=[a-f0-9]{64}$' .env || fail 'missing generated token'
grep -qx 'FORGEPILOT_PORT=8080' .env || fail 'wrong default port'
if grep -q '^COMPOSE_PROJECT_NAME=' .env; then fail 'unexpected project name'; fi
if grep -qE '[a-f0-9]{64}' trace output; then fail 'generated token exposed'; fi
if [[ $(uname -s) == Linux ]]; then [[ $(stat -c %a .env) == 600 ]] || fail '.env permissions'; fi
cp .env original
deploy ok demo up
expect "${demo[@]}" "$base $up" "$base $port"
grep -Fq 'Dashboard: http://127.0.0.1:18080' output || fail 'missing dashboard address'
vars=('FORGEPILOT_PORT=9090')
deploy ok demo up
expect "${demo[@]}" "$base $up" "$base $port"
vars=()

cat >.env <<'ENV'
FORGEPILOT_TOKEN=forbidden-value
FORGEPILOT_MODEL_KEY=forbidden-value
EXECUTE=$(touch sourced)
  export FORGEPILOT_DOCKER_SOCKET = '/custom/docker.sock'
FORGEPILOT_DOCKER_GID=
ENV
cp .env original
deploy reject live doctor
expect "${header[@]}"
grep -Fq 'FORGEPILOT_DOCKER_GID in .env' output || fail 'custom socket silently used the default group'
vars=('FORGEPILOT_DOCKER_GID=not-numeric')
deploy reject live up
expect "${header[@]}"
vars=('FORGEPILOT_DOCKER_GID=0')
deploy ok live doctor
expect "${header[@]}" "$live config --quiet" "$live build" "$live $run $live_api" "$live $run $runner"

vars=()
printf 'FORGEPILOT_DOCKER_GID="123" # group\r\n' >>.env
cp .env original
deploy ok live doctor --secrets
expect "${checks[@]}"
deploy ok live up --secrets
expect "${checks[@]}" "$secure $up" "$secure $port"
# With a rollback selection present the already-built images must be
# verified before reporting success. The shell never interprets the marker.
mkdir backups
printf '%s\n' '$(touch sourced)' >backups/active-rollback-test-live.json
source_switch="python3 -I scripts/maintenance.py live source-up  -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml"
deploy ok live up --secrets
expect "${checks[@]}" "$source_switch" "$secure $port"
fail_at="$source_switch"
deploy reject live up --secrets
expect "${checks[@]}" "$source_switch"
if grep -Fq 'Dashboard:' output; then fail 'advertised an unverified image switch'; fi
fail_at=
rm backups/active-rollback-test-live.json
deploy ok live status --secrets
expect 'docker compose version' "$secure ps --all"
for action in doctor up upgrade; do
  local_action="python3 -I scripts/maintenance.py live prebuilt-$action  -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml"
  steps=("${header[@]}" "$secure config --quiet" "$local_action")
  if [[ $action == up ]]; then steps+=("$secure $port"); fi
  deploy ok live "$action" --secrets --prebuilt
  expect "${steps[@]}"
  for index in "${!steps[@]}"; do
    fail_at="${steps[index]}"
    deploy reject live "$action" --prebuilt --secrets
    expect "${steps[@]:0:index+1}"
    if grep -Fq 'Dashboard:' output; then fail 'advertised a failed offline deployment'; fi
  done
  fail_at=
done
deploy ok live upgrade --secrets
expect "${header[@]}" "python3 -I scripts/maintenance.py live upgrade  -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml"
for action in status logs down reload backup rollback; do
  deploy reject live "$action" --prebuilt
  [[ ! -s trace ]] || fail 'unexpected prebuilt command was executed'
done
for action in restore verify; do
  deploy reject live "$action" --prebuilt
  deploy reject live "$action" file.json --prebuilt
done
deploy reject live restore file.json --legacy-restore --prebuilt
deploy reject live up --prebuilt --prebuilt
deploy reject demo --prebuilt --prebuilt
deploy reject live upgrade --prebuilt --secrets --secrets
deploy reject live up --prebuilt --unknown
deploy ok live restore file.json --legacy-restore --secrets
expect "${header[@]}" "python3 -I scripts/maintenance.py live legacy-restore file.json -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml"
reload="python3 -I scripts/maintenance.py live reload  -f compose.yaml -f compose.live.yaml -f compose.secrets.yaml"
deploy ok live reload --secrets
expect "${header[@]}" "$secure config --quiet" "$reload"
fail_at=$reload
deploy reject live reload --secrets
expect "${header[@]}" "$secure config --quiet" "$reload"
fail_at="$secure config --quiet"
deploy reject live reload --secrets
expect "${header[@]}" "$secure config --quiet"
fail_at=

# At each failure point the failing command must be the last one executed.
steps=("${checks[@]}" "$secure $up" "$secure $port")
for index in "${!steps[@]}"; do
  fail_at="${steps[index]}"
  deploy reject live up --secrets
  expect "${steps[@]:0:index+1}"
  if grep -Fq 'Dashboard:' output; then fail 'advertised a failed deployment'; fi
done
echo 'Deployment command and credential checks passed.'
