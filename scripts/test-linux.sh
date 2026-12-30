#!/usr/bin/env bash
# Optional, offline Linux smoke test for Bash on Linux or Git for Windows.
# Supply trusted local kernels with gzip initramfs, devtmpfs, tmpfs and serial
# console support. No disk, host share, NIC, Docker socket or credentials.
set -euo pipefail
umask 077

usage() {
  cat <<'EOF'
Usage: bash scripts/test-linux.sh [-L FIRMWARE_DIR] ARCH KERNEL [ARCH KERNEL]
  amd64  x86-64 bzImage, qemu-system-x86_64
  arm64  AArch64 Image, qemu-system-aarch64
Example: bash scripts/test-linux.sh amd64 ./linux-amd64 arm64 ./linux-arm64
Requires local Go 1.24+, Python 3.8+ (optional PYTHON path), GNU timeout
and QEMU with TCG. Use only trusted local kernels and firmware.
EOF
}
fail() { echo "linux smoke: $*" >&2; exit 1; }
if [[ ${1:-} == -h || ${1:-} == --help ]]; then usage; exit 0; fi
repo=$(cd "$(dirname "$0")/.." && pwd -P)

# Native programs in Git Bash need Windows paths. Convert only host file
# arguments, never the guest's rdinit=/init or other kernel arguments.
native() {
  case "$OSTYPE" in
    msys*|cygwin*) cygpath -am -- "$1" ;;
    *) if [[ $1 == /* ]]; then printf '%s\n' "$1"; else printf '%s/%s\n' "$PWD" "$1"; fi ;;
  esac
}
firmware=()
if [[ ${1:-} == -L ]]; then
  [[ $# -ge 2 && -d $2 ]] || fail 'expected a local firmware directory after -L'
  firmware=(-L "$(native "$2")")
  shift 2
fi
if [[ $# != 2 && $# != 4 ]]; then usage >&2; exit 2; fi
arches=()
kernels=()
emulators=()
while (( $# )); do
  case "$1" in
    amd64) qemu=qemu-system-x86_64 ;;
    arm64) qemu=qemu-system-aarch64 ;;
    *) fail "unknown architecture: $1" ;;
  esac
  [[ ${arches[0]:-} != "$1" ]] || fail "duplicate architecture: $1"
  [[ -f $2 && -r $2 && -s $2 ]] || fail "expected a readable kernel for $1"
  command -v "$qemu" >/dev/null || fail "missing $qemu on PATH"
  arches+=("$1")
  kernels+=("$(native "$2")")
  emulators+=("$qemu")
  shift 2
done
command -v go >/dev/null || fail 'missing Go toolchain'
if ! timeout --version 2>/dev/null | grep -Fq 'GNU coreutils'; then
  fail 'GNU timeout required (in Git Bash use /usr/bin before System32 in PATH)'
fi
python=${PYTHON:-python3}
if [[ -z ${PYTHON:-} ]] && ! command -v python3 >/dev/null; then python=python; fi
"$python" -I -B -c 'import sys; sys.exit(sys.version_info < (3,8))' || fail 'set PYTHON to a Python 3.8+ interpreter'

tmp=$(mktemp -d "${TMPDIR:-/tmp}/forgepilot-linux.XXXXXXXXXX")
pid=
cleanup() {
  rc=$?
  trap - EXIT HUP INT TERM
  if [[ -n $pid ]]; then
    kill -TERM "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf -- "$tmp" || rc=1
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

export CGO_ENABLED=0 GOOS=linux GOAMD64=v1 GOARM64=v8.0
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off GOFLAGS=
for i in "${!arches[@]}"; do
  arch=${arches[i]}
  export GOARCH="$arch"
  case "$arch" in
    amd64) machine=(-machine pc -cpu max); console=ttyS0 ;;
    arm64) machine=(-machine virt -cpu cortex-a57); console=ttyAMA0 ;;
  esac
  dir="$tmp/$arch"
  mkdir "$dir"
  host=$(native "$dir")
  echo "Building offline linux/$arch fixture"
  (
    cd "$repo"
    build=(go build -buildvcs=false -trimpath -ldflags='-s -w')
    "${build[@]}" -o "$host/init" ./scripts/linux-smoke
    "${build[@]}" -o "$host/forgepilot" ./cmd/forgepilot
    "${build[@]}" -o "$host/forgepilot-runner" ./cmd/forgepilot-runner
    "$python" -I -B scripts/linux-smoke/mkinit.py "$host/init" "$host/forgepilot" \
      "$host/forgepilot-runner" "$host/init.cpio.gz"
  )
  # Keep QEMU's diagnostics separate from the guest success marker. GNU
  # timeout owns the process group and escalates if termination is ignored.
  MSYS2_ARG_CONV_EXCL='*' MSYS_NO_PATHCONV=1 timeout -k 10s 180s "${emulators[i]}" \
    -no-user-config -nodefaults -accel tcg "${machine[@]}" "${firmware[@]}" \
    -m 512 -smp 1 -no-reboot -display none -monitor none -nic none \
    -serial "file:$host/serial.log" -kernel "${kernels[i]}" -initrd "$host/init.cpio.gz" \
    -append "console=$console rdinit=/init panic=1 quiet" </dev/null &
  pid=$!
  rc=0
  wait "$pid" || rc=$?
  pid=
  if [[ -f $dir/serial.log ]]; then
    tr -d '\r' <"$dir/serial.log" >"$dir/result"
    cat "$dir/result"
  fi
  (( rc == 0 )) || fail "linux/$arch QEMU exited $rc (124 indicates timeout)"
  [[ -s $dir/result ]] || fail "linux/$arch produced no serial output"
  if grep -Fq 'FORGEPILOT_LINUX_SMOKE_FAIL' "$dir/result" ||
     [[ $(grep -Fxc "FORGEPILOT_LINUX_SMOKE_OK arch=$arch" "$dir/result") != 1 ]]; then
    fail "linux/$arch missing or inconsistent success marker"
  fi
done
