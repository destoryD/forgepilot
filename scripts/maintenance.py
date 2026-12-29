"""Offline snapshots and reversible Compose image updates, called by deploy.sh."""
import hashlib
import json
import os
import re
import secrets
import subprocess
import sys
import tempfile
import time
from pathlib import Path

BACKUPS = Path("backups")
DATA = "/var/lib/forgepilot"
CURRENT_SCHEMA = 4
CONFIG = "/etc/forgepilot/config.json"
PROOFS = ("controller_sha256", "config_sha256", "backup_sha256")
ACTIVE = {"running", "testing", "reviewing", "publishing"}
SERVICES = {"demo": ("forgepilot",), "live": ("forgepilot", "runner")}


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def digest(raw):
    return hashlib.sha256(raw).hexdigest()


def unique_fields(pairs):
    result = dict(pairs)
    require(len(result) == len(pairs), "Duplicate JSON fields")
    return result


def read_json(raw):
    try:
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields)
        # Reject non-finite numbers and lone escaped surrogates. Go replaces
        # the latter with U+FFFD, which can silently merge distinct map keys.
        json.dumps(value, ensure_ascii=False, allow_nan=False).encode("utf-8")
        return value
    except (UnicodeError, RecursionError) as exc:
        raise ValueError("Invalid JSON encoding or nesting") from exc


# All known field names are ASCII. Go simple folding also maps the long s
# and Kelvin sign to ASCII, but never expands e.g. ß into two letters.
FIELD_FOLD = str.maketrans("ABCDEFGHIJKLMNOPQRSTUVWXYZſK", "abcdefghijklmnopqrstuvwxyzsk")


# Generated from State and the typed online overrides. No Go installation is
# needed on the host. A stale manifest fails the Go release tests.
def field_specs():
    records = read_json(Path(__file__).with_name("state-fields.json").read_bytes())
    records["rollback"] = dict.fromkeys(("images", "schema", "backup", "secrets", *PROOFS), "")
    return {kind: {name.translate(FIELD_FOLD): (name, child) for name, child in row.items()}
            for kind, row in records.items()}


FIELD_SPECS = field_specs()


def check_fields(value, kind, depth=0, strict=False):
    """Check canonical struct names. Never fold paths or user mapping keys."""
    require(depth <= 128, "Invalid JSON nesting")
    if value is None:
        return
    if kind.startswith("[]"):
        require(isinstance(value, list), "Invalid state list")
    elif kind:
        require(isinstance(value, dict), "Invalid state record")
    if isinstance(value, list):
        child = kind[2:] if kind.startswith("[]") else ""
        for item in value:
            check_fields(item, child, depth+1, strict)
    if not isinstance(value, dict):
        return
    fields = FIELD_SPECS.get(kind)
    dynamic = kind[1:] if kind.startswith("*") else ""
    for key, item in value.items():
        child = dynamic
        if fields:
            match = fields.get(key) or fields.get(key.translate(FIELD_FOLD))
            require(not strict or match is not None, "Unrecognized persistent field. Verify the upgrade backup.")
            if match is not None:
                require(key == match[0], "Noncanonical JSON field")
                child = match[1]
        check_fields(item, child, depth+1, strict)


def snapshot(raw, mode):
    state = read_json(raw)
    require(isinstance(state, dict) and state.get("mode") == mode,
            "Invalid snapshot or mode mismatch")
    check_fields(state, "pilot.State")
    version = state.get("schema_version", 0)
    require(type(version) is int and 0 <= version <= CURRENT_SCHEMA, "Unsupported snapshot schema")
    registry = state.get("access", {})
    require(isinstance(registry, dict), "Invalid access registry")
    entries = registry.get("tokens")
    require(entries is None or isinstance(entries, list), "Invalid token list")
    for entry in entries or []:
        require(isinstance(entry, dict), "Invalid token entry")
        if version < 3:
            require("scope" not in entry and "repositories" not in entry,
                    "Legacy snapshots cannot contain repository grants")
        elif entry.get("scope") == "all":
            require("repositories" not in entry, "Ambiguous global grant")
        else:
            names = entry.get("repositories")
            require(entry.get("scope") == "selected" and isinstance(names, list)
                    and 0 < len(names) <= 256 and all(isinstance(n, str) and n for n in names)
                    and sorted(set(names)) == names, "Invalid repository grant")
    require(type(state.get("paused")) is bool and "tasks" in state,
            "Missing scheduling state")
    tasks = state["tasks"]
    require(tasks is None or isinstance(tasks, list), "Invalid task collection")
    by_id = {}
    for task in tasks or []:
        require(isinstance(task, dict) and isinstance(task.get("id"), str)
                and task["id"] and task["id"] not in by_id
                and isinstance(task.get("status"), str) and task["status"],
                "Invalid or duplicate task")
        if "paused" in task:
            require(type(task["paused"]) is bool and
                    (not task["paused"] or version >= 2 and task["status"] == "queued"),
                    "Invalid task pause state")
        by_id[task["id"]] = task
    pending = state.get("pending", {})
    require(isinstance(pending, dict) and pending.keys() <= by_id.keys(), "Invalid pending publications")
    plans = state.get("goal_plans", [])
    require(isinstance(plans, list) and len(plans) <= 64 and (not plans or mode == "live" and version >= 3)
            and all(isinstance(plan, dict) and isinstance(plan.get("call"), dict)
                    and plan["call"].get("status") in ("running", "ok", "failed", "interrupted")
                    for plan in plans), "Invalid goal planning receipts")
    # Lightweight checks for offline verify. The installed binary checks the
    # full attempt history, role and fallback constraints before replacement.
    calls = state.get("inflight_calls", [])
    require(isinstance(calls, list) and len(calls) <= 448 and (not calls or mode == "live" and version >= 4),
            "Invalid in-flight call registry")
    seen = set()
    for call in calls:
        require(isinstance(call, dict) and all(isinstance(call.get(k), str) and call[k] for k in (
            "task_id", "repo", "attempt_started_at", "started_at", "name", "slot", "provider", "model")),
            "Incomplete in-flight call")
        task = by_id.get(call["task_id"])
        slot = (call["task_id"], call["slot"])
        require(task and task["id"] not in pending and task.get("repo") == call["repo"]
                and type(call.get("attempt")) is int and call["attempt"] == task.get("attempt") and call["attempt"] > 0
                and task["status"] in ("running", "reviewing", "cancelled") and slot not in seen
                and call.get("stage") in ("plan", "code", "review") and type(call.get("fallback", False)) is bool
                and type(call.get("estimate_usd")) in (int, float) and 0 < call["estimate_usd"] <= 1e9,
                "Invalid or duplicate in-flight call")
        seen.add(slot)
    return state


def idle(state):
    require(state["paused"] and not any(t["status"] in ACTIVE for t in state["tasks"] or [])
            and not state.get("inflight_calls")
            and not any(plan["call"]["status"] == "running" for plan in state.get("goal_plans", [])),
            "Pause scheduling in the dashboard and wait for active tasks and model calls to finish")


def write_private(path, raw):
    require(not BACKUPS.is_symlink(), "Refusing symlinked backups directory")
    BACKUPS.mkdir(mode=0o700, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=BACKUPS, delete=False) as handle:
        name = Path(handle.name)
        try:
            handle.write(raw)
            handle.flush()
            os.fsync(handle.fileno())
        except BaseException:
            handle.close()
            name.unlink()
            raise
    try:
        os.replace(name, path)
        if os.name == "posix":
            fd = os.open(BACKUPS, os.O_DIRECTORY)
            try:
                os.fsync(fd)
            finally:
                os.close(fd)
    finally:
        name.unlink(missing_ok=True)


def verified_snapshot(path, mode):
    raw = path.read_bytes()
    require(Path(str(path) + ".sha256").read_text(encoding="ascii").strip() == digest(raw),
            "Checksum mismatch")
    return raw, snapshot(raw, mode)


def verify(path, mode):
    return verified_snapshot(path, mode)[1]


def backup(raw, mode):
    snapshot(raw, mode)
    stamp = time.strftime("%Y%m%dT%H%M%SZ", time.gmtime())
    path = BACKUPS / f"{mode}-{stamp}-{secrets.token_hex(6)}.json"
    write_private(path, raw)
    write_private(Path(str(path) + ".sha256"), (digest(raw) + "\n").encode())
    verify(path, mode)
    print(f"Saved and verified {path}", flush=True)
    return path


def output(*args):
    return subprocess.check_output(args)


def run(*args, data=None):
    subprocess.run(args, input=data, check=True)


def probe(image, command, data=b""):
    # Static commands only. Never start a service, mount the volume, supply
    # credentials or expose old binaries' stderr in maintenance logs.
    args = ["docker", "run", "--rm", "-i", "--pull=never", "--read-only", "--network=none",
            "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=10001:10001",
            "--log-driver=none", "--no-healthcheck", "--tmpfs=/tmp:rw,noexec,nosuid,nodev,size=32m,mode=1777",
            "--entrypoint=/bin/sh", image, "-ec", command]
    try:
        result = subprocess.run(args, input=data, capture_output=True, timeout=120)
    except subprocess.TimeoutExpired as exc:
        raise ValueError("Image verification timed out") from exc
    require(result.returncode == 0, "Target image rejected the state or configuration, or failed to run")
    return result.stdout


def controller_hash(image):
    value = probe(image, "sha256sum /usr/local/bin/forgepilot | cut -d ' ' -f 1").strip()
    require(re.fullmatch(rb"[0-9a-f]{64}", value), "Cannot identify controller binary")
    return value.decode("ascii")


def validate_image(image, mode, raw, state, config):
    # -check-state deliberately does not execute restoreSettings. Validate the
    # deployment and the effective settings separately with this exact image.
    base = read_json(config)
    require(isinstance(base, dict) and base.get("mode", "demo") == mode, "Configuration mode mismatch")
    probe(image, "exec forgepilot -check-state " + mode, raw)
    check = "umask 077; cat > /tmp/config.json; exec forgepilot -check -config /tmp/config.json"
    probe(image, check, config)
    values = (state.get("settings") or {}).get("values")
    if values:
        check_fields(values, "pilot.fields", strict=True)
        require(all(v is not None for v in values.values()), "Invalid online settings")
        effective = {**base, **values}
        require(effective.get("mode", "demo") == mode, "Invalid online settings")
        probe(image, check, json.dumps(effective, allow_nan=False).encode())


def restore_bytes(state):
    # Revocations since the backup are unknowable. Never restore delegated
    # authority. Keep the audit trail and the built-in admin's preferences.
    state = dict(state, paused=True)
    if "access" in state:
        state["access"] = dict(state["access"], tokens=[])
    inbox = state.pop("inbox", None)
    if inbox is not None and "root" in inbox:
        state["inbox"] = {"root": inbox["root"]}
    state.pop("inbox_paused_at", None)
    return (json.dumps(state, ensure_ascii=False, allow_nan=False) + "\n").encode()


def compatible_state(state, before):
    # Different controller binaries can share a schema but interpret overrides
    # differently. Only reuse policies already known to the target or cleared
    # ones. Compare canonical JSON, not Python's equality (True == 1).
    check_fields(state, "pilot.State", strict=True)
    def policy(entry):
        require(isinstance(entry, dict), "Invalid settings history")
        return digest(json.dumps(entry.get("values") or {}, sort_keys=True, allow_nan=False).encode())

    current, original = state.get("settings") or {}, before.get("settings") or {}
    active = {policy(original), policy({})}
    known = active | {policy(v) for v in original.get("history") or []}
    require(policy(current) in active and
            all(policy(v) in known for v in current.get("history") or []) and
            (not current.get("values") and not current.get("history") or current.get("base") == original.get("base")),
            "Online settings or their history changed. Preserve current data and restore the upgrade backup.")

    # New bulk rows can contain extra routing controls even after a reset.
    # Derive the set of quote fields from the generated manifest.
    def quotes(data):
        keys = set()
        for receipt in data.get("bulk_receipts") or []:
            require(isinstance(receipt, dict) and isinstance(receipt.get("result"), dict)
                    and isinstance(receipt["result"].get("items"), list), "Invalid batch receipt")
            for row in receipt["result"]["items"]:
                require(isinstance(row, dict), "Invalid batch receipt item")
                keys.update(row.keys() & FIELD_SPECS["pilot.TaskEstimate"].keys())
        return keys

    require(quotes(state) <= quotes(before),
            "Unverified routing fields in batch receipts. Preserve current data and restore the upgrade backup.")


# Only positional values are passed to the shell. Verify complete input before
# replacing the file. Keep a hard link to the prior inode even if it was corrupt.
RESTORE = r"""
set -eu
umask 077
cd /var/lib/forgepilot
file="$1.json"
exec 9>> "$1.lock"
flock -n 9 || { echo 'Data lock is held' >&2; exit 1; }
tmp=$(mktemp .restore-XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
test "$(sha256sum "$tmp" | cut -d ' ' -f 1)" = "$2"
forgepilot -check-state "$1" < "$tmp" >/dev/null 2>&1 || { echo 'Image rejected snapshot' >&2; exit 1; }
if [ -e "$file" ]; then
    test -f "$file" && test ! -L "$file" || exit 1
    ln "$file" "$3"
    echo "Previous snapshot preserved in the volume as $3"
fi
if [ "$4" -lt "$5" ] && [ -e "$file.v$4.bak" ]; then
    # The next legacy migration must get its own exact copy.
    mv "$file.v$4.bak" "$3.v$4.bak"
fi
sync
mv "$tmp" "$file"
sync
"""


class Deployment:
    def __init__(self, mode, compose_args):
        self.mode = mode
        self.secrets = "compose.secrets.yaml" in compose_args
        self.compose = ["docker", "compose", *compose_args]
        # Never log resolved environment values.
        config = json.loads(output(*self.compose, "config", "--format", "json"))
        project = config["name"]
        require(re.fullmatch(r"[a-z0-9][a-z0-9_-]*", project), "Invalid Compose project")
        self.volume = config["volumes"]["data"]["name"]
        service = config["services"]["forgepilot"]
        self.helper = service.get("image") or project + "-forgepilot"
        if self.mode == "live":
            mounts = [v for v in service["volumes"] if v["target"] == CONFIG]
            require(len(mounts) == 1 and mounts[0]["type"] == "bind" and mounts[0].get("read_only"),
                    "Expected one read-only configuration bind mount")
            self.config_path = Path(mounts[0]["source"])
        self.release = BACKUPS / f"rollback-{project}-{mode}.json"

    def config_bytes(self, mounted=False):
        if self.mode == "demo":
            return b'{"mode":"demo"}'
        if mounted:
            return output(*self.compose, "exec", "-T", "forgepilot", "cat", CONFIG)
        require(self.config_path.is_file(), "Missing deployment configuration")
        return self.config_path.read_bytes()

    def containers(self):
        result = {}
        for name in SERVICES[self.mode]:
            ids = output(*self.compose, "ps", "-q", name).decode().split()
            require(len(ids) == 1, f"Expected one running {name} container")
            result[name] = ids[0]
        command = json.loads(output("docker", "inspect", "-f", "{{json .Config.Cmd}}",
                                    result["forgepilot"]))
        require(("-runner-socket" in command) == (self.mode == "live"),
                "Running mode differs from the requested deployment")
        mounts = output("docker", "inspect", "-f", "{{range .Mounts}}{{println .Destination}}{{end}}",
                        result["forgepilot"]).decode().splitlines()
        require(("/run/secrets/forgepilot" in mounts) == self.secrets,
                "Supply the same --secrets setting as the running deployment")
        return result

    def current(self):
        self.containers()
        return output(*self.compose, "exec", "-T", "forgepilot", "cat", f"{DATA}/{self.mode}.json")

    def offline(self, writable=False, image=None):
        require(not output(*self.compose, "ps", "-q", "forgepilot").strip(),
                "Stop ForgePilot before restoring data")
        # Avoid silently creating a new volume for a misspelled project.
        output("docker", "volume", "inspect", self.volume)
        return ["docker", "run", "--rm", "-i", "--network=none", "--read-only",
                "--pull=never", "--cap-drop=ALL", "--security-opt=no-new-privileges",
                "--user=10001:10001", "--entrypoint=/bin/sh",
                "--mount", f"type=volume,src={self.volume},dst={DATA}" + ("" if writable else ",readonly"),
                image or self.helper, "-ec"]

    def recovery_image(self, source):
        # The new image may be unusable after a failed switch. An exact
        # upgrade checkpoint can be restored with its pinned previous image.
        if not self.release.is_file():
            return None
        try:
            release = self.read_release()
        except (OSError, ValueError):
            # A stale rollback record must not block restoring a separate
            # backup using the installed image and its normal validation.
            print("Unusable rollback record. Using installed image for restore.", file=sys.stderr)
            return None
        if release.get("backup_sha256") != digest(source):
            return None
        image = pinned_image(release["images"]["forgepilot"])
        require(controller_hash(image) == release["controller_sha256"], "Previous controller changed")
        return image

    def restore(self, path):
        source, state = verified_snapshot(path, self.mode)
        image = self.recovery_image(source)
        raw = restore_bytes(state)
        if state.get("access") is not None:
            print("Delegated tokens cleared. Reissue credentials after verifying restored state.")
        previous = f"{self.mode}.json.before-restore-{secrets.token_hex(6)}"
        run(*self.offline(writable=True, image=image), RESTORE, "restore", self.mode, digest(raw), previous,
            str(state.get("schema_version", 0)), str(CURRENT_SCHEMA), data=raw)
        require(self.read_offline(image) == raw, "Restored bytes did not match")
        print("Restored and verified with scheduling paused. Check GitHub before resuming.")

    def read_offline(self, image=None):
        return output(*self.offline(image=image), 'cat "$1"', "read", f"{DATA}/{self.mode}.json")

    def upgrade(self):
        idle(snapshot(self.current(), self.mode))
        prior_config = self.config_bytes(mounted=True)
        images = {}
        containers = self.containers()
        for name, cid in containers.items():
            image = output("docker", "inspect", "-f", "{{.Image}}", cid).decode().strip()
            run("docker", "image", "tag", image, rollback_tag(image))
            images[name] = image
        # Keep the old process available during the build, then snapshot its
        # final state after graceful shutdown. No automatic schema downgrade.
        run(*self.compose, "build")
        candidate = image_id(self.helper)
        target = pinned_image(images["forgepilot"])
        controller = controller_hash(target)
        config = self.config_bytes()
        current = self.current()
        state = snapshot(current, self.mode)
        idle(state)
        validate_image(candidate, self.mode, current, state, config)
        require(self.containers() == containers, "Deployment changed during the build")
        require(image_id(self.helper) == candidate, "Candidate image changed")
        require(self.config_bytes() == config, "Deployment configuration changed during upgrade")
        run(*self.compose, "stop")
        raw = self.read_offline(target)
        state = snapshot(raw, self.mode)
        path = backup(raw, self.mode)
        release = {"images": images, "schema": state.get("schema_version", 0),
                   "backup": str(path), "secrets": self.secrets, "controller_sha256": controller,
                   "config_sha256": digest(prior_config), "backup_sha256": digest(raw)}
        write_private(self.release, json.dumps(release).encode())
        idle(state)
        require(self.config_bytes() == config, "Deployment configuration changed during upgrade")
        if raw != current:
            validate_image(candidate, self.mode, raw, state, config)
        require(image_id(self.helper) == candidate, "Candidate image changed")
        self.start(self.compose)
        print("Upgrade healthy. Scheduling remains paused until operator review.")

    def read_release(self):
        release = read_json(self.release.read_bytes())
        check_fields(release, "rollback")
        require(isinstance(release, dict) and isinstance(release.get("images"), dict)
                and type(release.get("schema")) is int and 0 <= release["schema"] <= CURRENT_SCHEMA
                and isinstance(release.get("backup"), str), "Invalid rollback metadata")
        require(release.get("secrets") is self.secrets, "Use the original --secrets setting")
        require(set(release["images"]) == set(SERVICES[self.mode]), "Rollback services differ")
        if any(k in release for k in PROOFS):
            require(all(isinstance(release.get(k), str) and re.fullmatch(r"[0-9a-f]{64}", release[k])
                        for k in PROOFS), "Invalid rollback evidence")
        return release

    def rollback(self):
        release = self.read_release()
        path = Path(release["backup"])
        require(path.parent == BACKUPS and path.name.startswith(self.mode + "-") and path.suffix == ".json"
                and not path.is_symlink() and not Path(str(path) + ".sha256").is_symlink(),
                "Invalid upgrade backup path")
        original, before = verified_snapshot(path, self.mode)
        require(before.get("schema_version", 0) == release["schema"], "Upgrade backup schema changed")
        known = "backup_sha256" in release
        if known:
            require(digest(original) == release["backup_sha256"], "Upgrade backup changed")
        def pinned_services():
            return {name: {"image": pinned_image(image)} for name, image in release["images"].items()}

        services = pinned_services()
        target = services["forgepilot"]["image"]
        config = self.config_bytes()
        if known:
            require(digest(config) == release["config_sha256"], "Restore the original deployment configuration")
            require(controller_hash(target) == release["controller_sha256"], "Previous controller changed")
        running = output(*self.compose, "ps", "-q", "forgepilot").decode().strip()
        same_binary = False
        if running and known:
            image = output("docker", "inspect", "-f", "{{.Image}}", running).decode().strip()
            same_binary = controller_hash(image) == release["controller_sha256"]

        def preflight(raw):
            state = self.check_rollback(raw, release)
            if not same_binary and raw != original and raw != restore_bytes(before):
                require(known, "Legacy rollback metadata. Restore the verified upgrade backup first.")
                compatible_state(state, before)
            validate_image(target, self.mode, raw, state, config)

        if running:
            preflight(self.current())
            pinned_services()
            require(self.config_bytes() == config, "Deployment configuration changed during rollback")
            run(*self.compose, "stop")
        raw = self.read_offline(target)
        require(self.config_bytes() == config, "Deployment configuration changed during rollback")
        preflight(raw)
        backup(raw, self.mode)
        pinned_services()
        self.start([*self.compose, "-f", "-"], json.dumps({"services": services}).encode())
        print("Previous images healthy. Review data and configuration before resuming.")

    def check_rollback(self, raw, release):
        state = snapshot(raw, self.mode)
        idle(state)
        require(type(release["schema"]) is int and state.get("schema_version", 0) == release["schema"],
                f"Schema mismatch. Back up current data and explicitly restore {release['backup']} "
                "before retrying rollback.")
        return state

    @staticmethod
    def start(command, data=None):
        run(*command, "up", "-d", "--no-build", "--pull", "never", "--force-recreate",
            "--wait", "--wait-timeout", "120", data=data)


def rollback_tag(image):
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", image), "Invalid image ID")
    return "forgepilot-rollback:" + image[7:]


def image_id(tag):
    value = output("docker", "image", "inspect", "-f", "{{.Id}}", tag).decode().strip()
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", value), "Invalid image ID")
    return value


def pinned_image(image):
    tag = rollback_tag(image)
    require(image_id(tag) == image, "Rollback image ID changed")
    return tag


def main(mode, action, path, *compose_args):
    os.umask(0o077)
    require(mode in SERVICES, "Invalid mode")
    if action == "verify":
        verify(Path(path), mode)
        print(f"Verified {mode} snapshot and checksum")
        return
    deployment = Deployment(mode, compose_args)
    if action == "backup":
        backup(deployment.current(), mode)
    elif action == "restore":
        deployment.restore(Path(path))
    elif action == "upgrade":
        deployment.upgrade()
    elif action == "rollback":
        deployment.rollback()
    else:
        raise ValueError("Unknown maintenance action")


if __name__ == "__main__":
    try:
        main(*sys.argv[1:])
    except subprocess.CalledProcessError as exc:
        sys.exit(f"Docker command failed (exit {exc.returncode}). Check status, logs and backups.")
    except (OSError, ValueError, KeyError, TypeError) as exc:
        sys.exit(f"Maintenance failed: {exc}")
