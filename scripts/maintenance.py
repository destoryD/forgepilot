"""Offline snapshots and reversible Compose image updates, called by deploy.sh."""
import copy
import hashlib
import json
import os
import posixpath
import re
import secrets
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timedelta
from pathlib import Path

BACKUPS = Path("backups")
DATA = "/var/lib/forgepilot"
CURRENT_SCHEMA = 10
CONFIG = "/etc/forgepilot/config.json"
CONFIG_CHECK = "umask 077; cat > /tmp/config.json; exec forgepilot -check -config /tmp/config.json"
CONFIRM_VOLUME = ("Cannot verify the original rollback volume. Check its contents and set "
                  "FORGEPILOT_ROLLBACK_VOLUME to the exact Docker volume name for this command.")
UNCONFIRMED_SWITCH = ("Unconfirmed image switch. Preserve the rollback checkpoint. Check status, logs, volume "
                      "and backups, then run rollback or independently verify the intended release and retry "
                      "a source-built up before any further upgrade.")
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


class RoundedToZero(float):
    """A nonzero JSON number that would lose its meaning in a limit or price."""


def read_float(raw):
    value = float(raw)
    if value == 0 and re.search("[1-9]", raw.lower().split("e", 1)[0]):
        return RoundedToZero(value)
    return value


def read_json(raw):
    try:
        value = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields, parse_float=read_float)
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
    records["rollback"] = dict.fromkeys(("images", "schema", "backup", "secrets", "volume", *PROOFS), "")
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


def valid_repo(name):
    return (isinstance(name, str) and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9_.-]+", name)
            and name.split("/")[1] not in (".", ".."))


def check_scope(entry):
    if entry.get("scope") == "all":
        require("repositories" not in entry, "Ambiguous global grant")
        return
    names = entry.get("repositories")
    require(entry.get("scope") == "selected" and isinstance(names, list) and 0 < len(names) <= 256
            and all(valid_repo(n) for n in names)
            and sorted(set(names)) == names, "Invalid repository grant")


def settings_overrides(state):
    # Presence matters. An explicit [] clears deployment defaults and must
    # not be confused with an absent field, even in an old history entry.
    settings = state.get("settings") or {}
    for entry in (settings, *(settings.get("history") or [])):
        yield (entry or {}).get("values") or {}


def policy_overrides(state):
    for values in settings_overrides(state):
        if "repo_policies" in values:
            yield values


def model_calls(state):
    # history[task][].calls is a total, not a list of individual requests.
    for task in state["tasks"] or []:
        for call in task.get("agent_calls") or []:
            if call:
                yield task, call
    for plan in state.get("goal_plans", []):
        yield None, plan["call"]


def check_plan_rejections(plans, version):
    for plan in plans:
        if "rejection" not in plan:
            continue
        call = plan["call"]
        usage = call.get("usage")
        costs = (call.get(k, 0) for k in ("cost_usd", "cache_read_usd", "cache_write_usd"))
        # The admission quote survives a refusal. Only settled amounts and
        # usage must be zero. Never infer a reason for an older failed call.
        require(version >= 10 and plan["rejection"] in ("binding", "request", "unavailable")
                and type(plan.get("estimate_usd")) in (int, float) and 0 < plan["estimate_usd"] <= sys.float_info.max
                and not plan.get("steps") and plan.get("estimated") is False
                and call.get("name") == "规划" and call.get("stage") == "goal" and call["status"] == "failed"
                and type(call.get("attempt")) is int and call["attempt"] == 1
                and call.get("fallback", False) is False and call.get("estimated", False) is False
                and "cost_usd" in call and all(type(cost) in (int, float) and cost == 0 for cost in costs)
                and isinstance(usage, dict) and "prompt_tokens" in usage and "completion_tokens" in usage
                and all(type(n) is int and n == 0 for n in usage.values()),
                "Invalid goal planning rejection")


def check_token_archive(state, version):
    if "token_archive" not in state:
        return
    archive = state["token_archive"]
    require(version == 10 and state["mode"] == "live" and isinstance(archive, dict)
            and archive.keys() <= {"rows", "incomplete_through"} and isinstance(archive.get("rows"), list)
            and len(archive["rows"]) <= 16384,
            "Invalid token archive")
    if not archive["rows"] and "incomplete_through" not in archive:
        # At exact capacity the marker distinguishes a complete tail from
        # legacy data whose oldest receipts may already have been lost.
        plans = state.get("goal_plans")
        tasks = state.get("tasks")
        require((isinstance(plans, list) and len(plans) >= 64) or isinstance(tasks, list) and any(
            isinstance(task, dict) and isinstance(task.get("agent_calls"), list) and len(task["agent_calls"]) >= 100
            for task in tasks), "Invalid empty token archive")

    def check_day(day):
        require(isinstance(day, str) and re.fullmatch(r"[0-9]{4}-[0-9]{2}-[0-9]{2}", day)
                and day <= state["day"], "Invalid token archive date")
        try:
            datetime.fromisoformat(day)
        except ValueError as exc:
            raise ValueError("Invalid token archive date") from exc

    # The controller, not the maintenance host's clock, expires older rows.
    check_day(state.get("day"))
    if "incomplete_through" in archive:
        check_day(archive["incomplete_through"])
    counters = {"calls", "missing", "estimated", "failed", "input", "output", "read", "write"}
    fields = counters | {"day", "repo", "kind", "cost_usd"}
    coverage_fields = fields | {"cache_coverage"}
    limit = 2**53 - 1
    seen = set()
    for row in archive["rows"]:
        require(isinstance(row, dict) and row.keys() in (fields, coverage_fields) and valid_repo(row["repo"])
                and row["kind"] in ("task", "planning"), "Invalid token archive row")
        check_day(row["day"])
        key = row["day"], row["repo"], row["kind"]
        require(key not in seen, "Duplicate token archive row")
        seen.add(key)
        require(all(type(row[k]) is int and 0 <= row[k] <= limit for k in counters)
                and type(row["cost_usd"]) in (int, float) and 0 <= row["cost_usd"] <= sys.float_info.max,
                "Invalid token archive amount")
        calls, missing = row["calls"], row["missing"]
        total = row["input"] + row["output"]
        require(calls > 0 and max(missing, row["estimated"], row["failed"]) <= calls
                and calls - missing <= total <= limit and (missing == calls) == (total == 0)
                and row["read"] + row["write"] <= row["input"], "Invalid token archive counts")
        if "cache_coverage" in row:
            coverage = row["cache_coverage"]
            require(isinstance(coverage, dict) and coverage.keys() == {"known", "reported"}
                    and all(type(n) is int for n in coverage.values()), "Invalid token archive cache coverage")
            known, reported = coverage["known"], coverage["reported"]
            # Legacy calls can contribute cache tokens without a report count.
            require(1 <= known <= calls - missing and 0 <= reported <= min(known, row["input"])
                    and (known < calls - missing or reported > 0 or row["read"] + row["write"] == 0),
                    "Invalid token archive cache counts")


def review_decisions(state):
    # Goal planning uses the same stored call type but cannot reject a patch.
    for task, call in model_calls(state):
        if "review_rejected" in call:
            yield task, call


def open_review_dispatch(state, task, calls):
    # The state probe validates that a final "reviewing" row is open.
    # An unpaid attempt number can be reused. Its call count bounds the
    # current dispatch, even when no feedback text has been saved yet.
    rows = (state.get("history") or {}).get(task["id"])
    if task["status"] != "reviewing" or not rows:
        return {}, ()
    row = rows[-1]
    count = row.get("calls", 0)
    if (row.get("status") != "reviewing" or row.get("attempt") != task.get("attempt")
            or type(count) is not int or not 0 < count <= len(calls)):
        return {}, ()
    return row, [c for c in calls[-count:] if c and c.get("attempt") == task.get("attempt")]


def interrupted_review_rejected(state, task, calls):
    _, current = open_review_dispatch(state, task, calls)
    return any(c.get("review_rejected") for c in current)


def has_review_feedback(state):
    # Keep in sync with pilot.CheckReviewFeedback. A journal only replays
    # publication. Existing PRs without a journal can still require a repair.
    if state["mode"] != "live":
        return False
    for task in state["tasks"] or []:
        if task["id"] in state.get("pending", {}) or task["status"] not in (
                "queued", "running", "testing", "reviewing", "failed", "cancelled"):
            continue
        feedback = task.get("feedback")
        size = len(feedback.encode("utf-8")) if isinstance(feedback, str) else 0
        # Older controllers clipped model inputs at 4096 bytes and could
        # substitute the 1500-byte failure summary on a manual retry.
        calls = task.get("agent_calls") or []
        if (size > 4096 or interrupted_review_rejected(state, task, calls)
                or size > 1500 and any(c and c.get("review_rejected") for c in calls)):
            return True
    return False


def has_review_completion(state):
    # Only the controller has the historical routing configuration. Require
    # support for checking completion whenever this dispatch could qualify.
    if state["mode"] != "live":
        return False
    inflight = {c["task_id"] for c in state.get("inflight_calls") or []}
    for task in state["tasks"] or []:
        if task["id"] in state.get("pending", {}) or task["id"] in inflight:
            continue
        row, calls = open_review_dispatch(state, task, task.get("agent_calls") or [])
        if not calls or any(row.get(key) for key in ("replay", "simulated", "failure", "decision")):
            continue
        if (not any(c.get("review_rejected") for c in calls)
                and any(c.get("stage") == "review" and c.get("status") == "ok" for c in calls)):
            return True
    return False


def has_attempt_settings(state):
    return any("settings_at_claim" in row for rows in (state.get("history") or {}).values() for row in rows or [])


def specialist_profiles(values):
    team = values.get("agents")
    roles = team.get("specialists") if isinstance(team, dict) else None
    if isinstance(roles, list):
        yield from (role for role in roles if isinstance(role, dict))


def builtin_profiles(values):
    team = values.get("agents") or {}
    if isinstance(team, dict):
        for name in ("main", "reviewer", "planner", "repair"):
            if isinstance(team.get(name), dict):
                yield team[name]


def role_profiles(values):
    yield from builtin_profiles(values)
    yield from specialist_profiles(values)


GLOBAL_RATES = ("input_per_million_usd", "output_per_million_usd")
MODEL_RATES = GLOBAL_RATES + ("cache_read_per_million_usd", "cache_write_per_million_usd")


def check_model_settings(values, version=CURRENT_SCHEMA):
    # Only inspect configuration paths. Old receipts and extensions can
    # contain the same keys without controlling pricing or model selection.
    def amount(row, key, kind="budget limit"):
        if key in row:
            number = row[key]
            require(type(number) in (int, float) and 0 <= number <= sys.float_info.max,
                    "Invalid " + kind + ": " + key)

    def nonnull(row, keys):
        for key in keys:
            require(key not in row or row[key] is not None, "Null model setting: " + key)

    def target(row, *, specialist=False):
        if isinstance(row, dict):
            if not specialist:
                fields = {key.translate(FIELD_FOLD) for key in row}
                require("advice_from" not in fields, "Invalid specialist advice placement")
                require("repositories" not in fields, "Invalid specialist repository placement")
            nonnull(row, ("model", "provider"))
            for key in MODEL_RATES:
                amount(row, key, "model price")

    def profile(role, *, specialist=False):
        amount(role, "daily_usd")
        amount(role, "attempt_usd")
        target(role, specialist=specialist)
        target(role.get("fallback"))

    amount(values, "daily_usd")
    for key in GLOBAL_RATES:
        amount(values, key, "model price")
    for role in builtin_profiles(values):
        profile(role)
    for role in specialist_profiles(values):
        profile(role, specialist=True)
        nonnull(role, ("when",))
        check_specialist_filters(role, version)
    if isinstance(values.get("repositories"), list):
        for repo in values["repositories"]:
            if isinstance(repo, dict):
                amount(repo, "daily_usd")
    if isinstance(values.get("model_routes"), list):
        for rule in values["model_routes"]:
            if isinstance(rule, dict):
                nonnull(rule, ("repo", "source", "complexity", "main", "reviewer"))
                amount(rule, "max_attempt_usd")
                target(rule.get("main"))
                target(rule.get("reviewer"))


def retry_records(state):
    # Profiles are embedded in optional roles and specialists. The workflow's
    # retry_delay_seconds controls task scheduling and has different bounds.
    for values in settings_overrides(state):
        for profile in role_profiles(values):
            if "rate_limit_retries" in profile or "retry_delay_seconds" in profile:
                yield "profile", profile
    for task, call in model_calls(state):
        if "rate_limit_retries" in call:
            yield "task" if task else "goal", call


def check_model_retries(state):
    for kind, item in retry_records(state):
        retries = item.get("rate_limit_retries", 0)
        require(type(retries) is int and 0 <= retries <= 2, "Invalid model retry count")
        if kind == "profile":
            delay = item.get("retry_delay_seconds", 0)
            require(type(delay) is int and 0 <= delay <= 60 and (retries or not delay),
                    "Invalid model retry delay")
        elif retries:
            require(kind == "task" and state["mode"] == "live" and item.get("fallback", False) is False
                    and item.get("stage") in ("plan", "code", "review") and item.get("status") in ("ok", "failed"),
                    "Unexpected model retry count")


# Schema 8 predates these fields. Its original controller accepts state
# containing them but rejects this configuration with unknown profile fields.
RETRY_PROBE = b'{"mode":"demo","agents":{"main":{"rate_limit_retries":1,"retry_delay_seconds":2}}}'


def goal_context_records(state):
    # Include explicit zeros. A same-schema rollback must not silently drop
    # an override or a recorded count, even if only a historical copy remains.
    for values in settings_overrides(state):
        workflow = values.get("workflow") or {}
        if "goal_context_files" in workflow:
            yield "workflow", workflow, None
    for task, call in model_calls(state):
        if "goal_context_files" in call:
            yield "call", call, task


def check_goal_context(state, version):
    for kind, item, task in goal_context_records(state):
        count = item["goal_context_files"]
        require(type(count) is int and 0 <= count <= 8, "Invalid goal context file count")
        if kind == "workflow":
            require(version >= 9, "Unexpected goal context setting")
        elif count:
            dependencies = task and task.get("depends_on")
            require(version >= 9 and state["mode"] == "live" and task and task.get("source") == "goal"
                    and dependencies and all(isinstance(dep, str) and dep for dep in dependencies)
                    and item.get("stage") in ("plan", "code")
                    and item.get("status") in ("ok", "failed"), "Unexpected goal context files")


# The first schema-9 controller accepts unknown state fields. Its strict
# config decoder can detect support without loading a historical workflow.
GOAL_CONTEXT_PROBE = b'{"mode":"demo","workflow":{"goal_context_files":1}}'

# Check the controller's two config readers without activating retired
# repositories or any of the actual settings from a historical version.
UNEXPLAINED_CI_PROBE = (b'{"mode":"demo","workflow":{"manual_unexplained_ci":true},'
                        b'"repo_policies":[{"repo":"demo/checkout","manual_unexplained_ci":true}]}')


def unexplained_ci_settings(values):
    workflow = values.get("workflow") or {}
    policies = values.get("repo_policies") or []
    return any(isinstance(row, dict) and "manual_unexplained_ci" in row
               for row in (workflow, *policies))


# Keep this set in sync with pilot.modelSources. The target's strict config
# reader can prove support even when only a retired settings version uses it.
SPECIALIST_SOURCES = {"manual", "goal", "issue", "ci", "todo", "fixme", "missing_doc", "duplicate", "missing_test"}
SPECIALIST_SOURCE_PROBE = (b'{"mode":"demo","agents":{"specialists":['
                           b'{"name":"Audit","stage":"review","enabled":false,"sources":["issue"]}]}}')
SPECIALIST_ADVICE_PROBE = (b'{"mode":"demo","agents":{"specialists":['
                           b'{"name":"Audit","stage":"review","enabled":false,"advice_from":[]}]}}')
SPECIALIST_REPOSITORY_PROBE = (b'{"mode":"demo","agents":{"specialists":['
                               b'{"name":"Audit","stage":"review","enabled":false,"repositories":["demo/checkout"]}]}}')
SPECIALIST_FILTER_PROBES = {
    "sources": ("task source", SPECIALIST_SOURCE_PROBE),
    "advice_from": ("advice", SPECIALIST_ADVICE_PROBE),
    "repositories": ("repository", SPECIALIST_REPOSITORY_PROBE),
}


def has_specialist_filter(state, key):
    # [] denies all advice. Test for the field, even on retired or disabled roles.
    return any(key in role for values in settings_overrides(state) for role in specialist_profiles(values))


def valid_advice_name(name):
    return (isinstance(name, str) and name == name.strip() and 0 < len(name.encode("utf-8")) <= 64
            and not re.search(r"[\x00-\x1f\x7f-\x9f]", name))


def check_specialist_filters(role, version):
    if "repositories" in role:
        # The actual deployment is checked by the target, never assumed for
        # a historical role that may reference a retired repository.
        names = role["repositories"]
        require(version >= 10 and role.get("stage") in ("plan", "review")
                and isinstance(names, list) and 0 < len(names) <= 256 and all(map(valid_repo, names))
                and len({name.lower() for name in names}) == len(names), "Invalid specialist repositories")
    if "sources" in role:
        sources = role["sources"]
        require(version >= 10 and isinstance(sources, list) and 0 < len(sources) <= len(SPECIALIST_SOURCES)
                and all(isinstance(name, str) and name in SPECIALIST_SOURCES for name in sources)
                and len(set(sources)) == len(sources), "Invalid specialist task sources")
    if "advice_from" in role:
        # The target checks graph order and applicable upstream roles in each
        # settings version. Do not apply historical profiles to today's deployment.
        names = role["advice_from"]
        require(version >= 10 and role.get("stage") in ("plan", "review")
                and isinstance(names, list) and len(names) <= 7 and all(map(valid_advice_name, names))
                and len(set(names)) == len(names), "Invalid specialist advice selection")


def check_repo_policies(rows):
    # Backups are portable. Only the actual target controller can validate
    # deployment membership, inheritance and effective template references.
    require(isinstance(rows, list) and len(rows) <= 256, "Invalid repository policy list")
    check_fields(rows, "[]pilot.RepoPolicy", strict=True)
    seen = set()
    for row in rows:
        require(isinstance(row, dict) and valid_repo(row.get("repo")) and row["repo"].lower() not in seen,
                "Invalid or duplicate repository policy")
        seen.add(row["repo"].lower())
        for key in ("require_approval", "manual_ci", "manual_unexplained_ci", "manual_review", "manual_conflict"):
            require(type(row.get(key, False)) is bool, "Invalid repository policy flag")
        for key, maximum in (("max_files", 50), ("max_lines", 5000), ("test_timeout_seconds", 900)):
            value = row.get(key, 0)
            require(type(value) is int and 0 <= value <= maximum, "Invalid repository policy limit")
        for key in ("code_prompt_template", "review_prompt_template"):
            value = row.get(key, "")
            require(isinstance(value, str) and (not value or re.fullmatch(r"[a-z][a-z0-9_-]{0,39}", value)),
                    "Invalid repository policy template ID")


def account_time(raw):
    # Preserve nanoseconds when comparing the 24-hour invitation deadline.
    match = isinstance(raw, str) and re.fullmatch(
        r"([0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2})(?:\.([0-9]{1,9}))?(Z|[+-][0-9]{2}:[0-9]{2})", raw)
    require(match, "Invalid account timestamp")
    try:
        value = datetime.fromisoformat(match[1] + match[3].replace("Z", "+00:00"))
    except ValueError as exc:
        raise ValueError("Invalid account timestamp") from exc
    return value, (match[2] or "").ljust(9, "0")


def check_accounts(registry, version):
    if "users" not in registry:
        return
    users = registry["users"]
    require(version >= 5 and isinstance(users, list) and len(users) <= 100, "Invalid account registry")
    ids = {t["id"] for t in registry.get("tokens") or [] if isinstance(t.get("id"), str)}
    names = set()
    for user in users:
        require(isinstance(user, dict), "Invalid account record")
        uid, username, name = user.get("id"), user.get("username"), user.get("name")
        require(isinstance(uid, str) and re.fullmatch("[0-9a-f]{24}", uid) and uid not in ids
                and isinstance(username, str) and re.fullmatch("[a-z][a-z0-9._-]{2,39}", username)
                and username not in ("root", "admin") and username not in names
                and isinstance(name, str) and name == name.strip() and name.isprintable()
                and "fp1_" not in name and 1 <= len(name) <= 48
                and user.get("role") in ("viewer", "operator", "approver")
                and type(user.get("revision")) is int and 0 < user["revision"] < 2**64,
                "Invalid account record")
        ids.add(uid)
        names.add(username)
        check_scope(user)
        created, updated = account_time(user.get("created_at")), account_time(user.get("updated_at"))
        require(created <= updated and created != account_time("0001-01-01T00:00:00Z"), "Invalid account dates")
        status = user.get("status")
        require(status in ("active", "invited", "disabled"), "Invalid account status")
        if status == "active":
            require(user.get("password_scheme") == "pbkdf2-sha256-v1"
                    and isinstance(user.get("password_digest"), str)
                    and re.fullmatch("[0-9a-f]{64}", user["password_digest"])
                    and isinstance(user.get("salt"), str) and re.fullmatch("[0-9a-f]{32}", user["salt"]),
                    "Invalid account credentials")
        else:
            require(all(user.get(k, "") == "" for k in ("password_scheme", "password_digest", "salt")),
                    "Unexpected account credentials")
        if status == "invited":
            expires = account_time(user.get("invite_expires_at"))
            require(isinstance(user.get("invite_digest"), str) and re.fullmatch("[0-9a-f]{64}", user["invite_digest"])
                    and expires[0] - updated[0] == timedelta(days=1) and expires[1] == updated[1],
                    "Invalid account invitation")
        else:
            require(user.get("invite_digest", "") == "" and user.get("invite_expires_at") is None,
                    "Unexpected account invitation")


def check_pull_identities(state, version, pending, by_id):
    # An old PR can be unclaimed. Never infer a binding from a PR number or
    # from a user-supplied URL, and never round GitHub IDs through floats.
    def positive(n):
        return type(n) is int and 0 < n < 2**63

    bindings = state.get("pr_bindings", {})
    if state["mode"] == "live":
        for task in by_id.values():
            number = task.get("pr_number", 0)
            head, url = task.get("head", ""), task.get("pr_url", "")
            require(isinstance(head, str) and isinstance(url, str) and type(number) is int and (
                    number == 0 and not head and not url and task["status"] != "pr_open" or
                    positive(number) and head and url and task.get("branch") != task.get("base")),
                    "Missing or inconsistent live PR fields")
    if "pr_bindings" in state:
        require(version >= 8 and state["mode"] == "live" and isinstance(bindings, dict),
                "PR bindings require a live schema-8 snapshot")
        check_fields(bindings, "*pilot.PullIdentity", strict=True)
        for key, identity in bindings.items():
            require(key in by_id and positive(by_id[key].get("pr_number")) and isinstance(identity, dict)
                    and positive(identity.get("repo_id")) and positive(identity.get("pr_id")),
                    "Invalid or orphaned PR binding")
    for key, journal in pending.items():
        require(isinstance(journal, dict), "Invalid publication journal")
        proof = state.get("publication_proofs", {}).get(key, {})
        binding = bindings.get(key)
        if binding and proof.get("pr_id"):
            require(binding["repo_id"] == proof["repo_id"] and binding["pr_id"] == proof["pr_id"],
                    "Publication proof differs from PR binding")
        if "ExpectedRepoID" in journal or "ExpectedPRID" in journal:
            repo, pr = journal.get("ExpectedRepoID"), journal.get("ExpectedPRID")
            require(positive(repo) and positive(pr) and positive(journal.get("ExpectedPR"))
                    and journal["ExpectedPR"] == by_id[key].get("pr_number")
                    and binding == {"repo_id": repo, "pr_id": pr},
                    "Publication target differs from the task's PR binding")
        elif binding:
            # Only an already-started, authenticated correction may retain a
            # pre-v8 journal digest when the task acquires a numeric binding.
            require(positive(proof.get("pr_id")) and journal.get("ExpectedPR") == by_id[key]["pr_number"],
                    "Bound correction lacks a numeric publication target")


def check_publication_proofs(state, version, pending, by_id):
    # Proofs authorize retries only for live, already-approved journals.
    # The target controller also recomputes the Go journal digest from the
    # original payload. Never infer approval or manufacture a missing proof.
    proofs = state.get("publication_proofs", {})
    required = set()
    if version >= 6 and state["mode"] == "live":
        required = {key for key in pending if by_id[key]["status"] != "awaiting_approval"}
    require(isinstance(proofs, dict) and proofs.keys() == required, "Missing or unexpected publication proof")
    check_fields(proofs, "*forge.PublicationProof", strict=True)
    for key, proof in proofs.items():
        journal = pending[key]
        require(isinstance(journal, dict) and isinstance(proof, dict), "Invalid publication proof")
        stage, checksum = proof.get("stage"), proof.get("publication_digest")
        require(isinstance(checksum, str) and re.fullmatch("[0-9a-f]{64}", checksum)
                and checksum == by_id[key].get("journal_digest"), "Publication digest mismatch")
        repo, author, pr = (proof.get(field, 0) for field in ("repo_id", "author_id", "pr_id"))
        head, tree, kind, marker = (proof.get(field, "") for field in
                                    ("head_sha", "tree_sha", "author_type", "marker"))
        require(all(type(n) is int and 0 <= n < 2**63 for n in (repo, author, pr))
                and all(isinstance(s, str) for s in (head, tree, kind, marker)), "Invalid publication proof fields")
        if stage in ("ready", "legacy"):
            require(not any((repo, author, pr, head, tree, kind, marker))
                    and (stage != "legacy" or by_id[key]["status"] == "failed"), "Invalid publication checkpoint")
            continue
        expected = journal.get("ExpectedPR", 0)
        prior = journal.get("ExpectedHead", "")
        require(stage in ("ref", "create", "patch") and repo and author and kind in ("User", "Bot")
                and re.fullmatch("[0-9a-f]{40}", head) and re.fullmatch("[0-9a-f]{40}", tree)
                and head not in (tree, prior, journal.get("BaseSHA"))
                and type(expected) is int and 0 <= expected < 2**63 and isinstance(prior, str)
                and bool(pr) == bool(expected) == bool(prior), "Invalid publication proof identity")
        if stage == "ref":
            require(not marker, "Unexpected publication marker")
        else:
            require((stage == "patch") == bool(pr) and re.fullmatch("[0-9a-f]{64}", marker),
                    "Invalid publication marker or operation")


def review_attempt(record):
    value = record.get("review_source_attempt", 0)
    require(type(value) is int and 0 <= value < 2**63, "Invalid review source attempt")
    return value


def check_review_candidates(state, version, pending, by_id, calls):
    # The controller validates exact patch digests and deployment-specific
    # path policy. Offline checks never print, apply or rewrite the patch.
    candidates = state.get("review_candidates", {})
    if "review_candidates" in state:
        require(state["mode"] == "live" and version >= 9 and isinstance(candidates, dict)
                and len(candidates) <= 32 and candidates.keys() <= by_id.keys(), "Invalid review candidate registry")
        check_fields(candidates, FIELD_SPECS["pilot.State"]["review_candidates"][1], strict=True)

    def sha(value, length=64):
        return isinstance(value, str) and re.fullmatch(f"[0-9a-f]{{{length}}}", value)

    def relative(name):
        return (0 < len(name.encode("utf-8")) <= 512 and not any(c in name for c in "\\:\x00\r\n\t")
                and all(part and not part.startswith(".") and not part.endswith(".") and part.strip() == part
                        for part in name.split("/")))

    def valid_changes(changes):
        limit = 512 << 10
        size = 0
        for name, text in changes.items():
            if not relative(name) or not isinstance(text, str) or not text.strip() or "\x00" in text:
                return False
            size += len(name.encode("utf-8")) + len(text.encode("utf-8"))
            if size > limit:
                return False
        # The controller also bounds the serialized map. Go JSON escapes
        # HTML delimiters and line separators even in otherwise UTF-8 text.
        raw = json.dumps(changes, ensure_ascii=False, separators=(",", ":"))
        size = len(raw.encode("utf-8")) + sum(5 * raw.count(c) for c in "<>&")
        return size + 3 * (raw.count("\u2028") + raw.count("\u2029")) <= limit

    inflight = {call["task_id"] for call in calls}
    for key, task in by_id.items():
        source = review_attempt(task)
        if "review_stop" in task:
            require(state["mode"] == "live" and version >= 10
                    and type(task.get("attempt")) is int and 0 < task["attempt"] < 2**63
                    and not source and key not in pending
                    and task.get("approval_id", "") == "" and task.get("journal_digest", "") == ""
                    and task.get("manual_repair", False) is False,
                    "Invalid review stop")
            if task["review_stop"] == "sdk":
                # A terminal SDK failure can settle before parallel calls
                # finish. The receipt is on the task even without history.
                stages = {"running": ("plan", "code"), "reviewing": ("review",)}.get(task["status"], ())
                require(task.get("error", "") == "" and any(
                    call and type(call.get("attempt")) is int and call["attempt"] == task["attempt"]
                    and call.get("status") == "failed" and call.get("stage") in stages
                    for call in task.get("agent_calls") or []), "Invalid SDK stop")
            else:
                require(task["review_stop"] in ("capacity", "service") and task["status"] == "failed"
                        and isinstance(task.get("error"), str) and task["error"], "Invalid review stop")
        if key not in candidates:
            require(not source, "Missing authorized review candidate")
            continue
        candidate = candidates[key]
        require(isinstance(candidate, dict), "Invalid review candidate")
        if "review_input_bytes" in candidate:
            size = candidate["review_input_bytes"]
            require(version >= 10 and type(size) is int and 1 <= size <= (256 << 10) + 1,
                    "Invalid saved review input size")
        attempt = candidate.get("source_attempt")
        info = task.get("path_info")
        require(type(attempt) is int and 0 < attempt < 2**63 and type(task.get("attempt")) is int
                and attempt == task["attempt"] and task.get("archived", False) is False
                and not task.get("pr_number") and not task.get("reserved_pr") and not task.get("manual_repair")
                and key not in pending and key not in inflight
                and not task.get("approval_id") and not task.get("journal_digest")
                and isinstance(task.get("summary"), str) and task["summary"].strip()
                and len(task["summary"].encode("utf-8")) <= 2048 and isinstance(task.get("diff"), str)
                and 0 < len(task["diff"].encode("utf-8")) <= 256 << 10
                and isinstance(info, dict) and sha(info.get("scope")), "Invalid review candidate task")
        base, changes = candidate.get("base_sha"), candidate.get("changes")
        require(sha(base, 40) and base != "0"*40 and sha(candidate.get("digest"))
                and isinstance(changes, dict) and 1 <= len(changes) <= 50 and sorted(changes) == task.get("files")
                and valid_changes(changes),
                "Invalid review candidate patch")
        if task["status"] == "failed":
            require(not source and "authorized_revision" not in candidate, "Unexpected review authorization")
        else:
            require(task["status"] == "queued" and source == attempt and sha(candidate.get("authorized_revision"))
                    and type(task.get("max_attempts")) is int and task["max_attempts"] == attempt + 1 < 2**63,
                    "Invalid queued review authorization")


def source_schema(state):
    return state.get("restore_source_schema", state.get("schema_version", 0))


def check_workflow_limits(workflow):
    # Older config decoders accepted null as an unlimited scan. Apply the
    # same rule to deployment files, active settings and inactive history.
    if isinstance(workflow, dict) and "scan_limit" in workflow:
        limit = workflow["scan_limit"]
        require(type(limit) is int and 0 <= limit <= 10000, "Invalid workflow scan limit")
    if isinstance(workflow, dict) and "manual_unexplained_ci" in workflow:
        require(type(workflow["manual_unexplained_ci"]) is bool, "Invalid workflow CI policy")


def check_scan_receipts(state, version, by_id):
    if "scan_receipts" not in state:
        return
    rows = state["scan_receipts"]
    require(version >= 10 and isinstance(rows, list) and 1 <= len(rows) <= 128, "Invalid scan receipt list")
    check_fields(rows, "[]pilot.scanReceipt", strict=True)

    def valid_hex(value, length):
        return isinstance(value, str) and re.fullmatch(f"[0-9a-f]{{{length}}}", value)

    keys, batches, tasks = set(), set(), set()
    for row in rows:
        require(isinstance(row, dict), "Invalid scan receipt")
        key, request, batch = row.get("key_digest"), row.get("request_digest"), row.get("batch_id")
        ids = row.get("task_ids")
        require(valid_hex(key, 64) and key not in keys and valid_hex(request, 64)
                and valid_hex(batch, 24) and batch not in batches
                and isinstance(ids, list) and 1 <= len(ids) <= 100, "Invalid scan receipt")
        keys.add(key)
        batches.add(batch)
        repo, seen = None, set()
        for i, uid in enumerate(ids):
            require(valid_hex(uid, 16) and uid not in tasks and uid in by_id, "Invalid scan receipt task")
            task = by_id[uid]
            source, task_key = task.get("source"), task.get("key")
            require(valid_repo(task.get("repo")) and (repo is None or task["repo"] == repo)
                    and valid_hex(task_key, 64) and task_key not in seen, "Invalid scan receipt binding")
            repo = task["repo"]
            number = task.get("issue_number", 0)
            if source == "issue":
                require(type(number) is int and 0 < number < 2**63
                        and task_key == digest(f"{repo}\0issue\0{number}".encode()), "Invalid scan receipt issue")
            else:
                require(type(number) is int and number == 0 and source in
                        ("ci", "todo", "fixme", "missing_doc", "missing_test", "duplicate"), "Invalid scan source")
            # Match scanTaskID's compact Go JSON. Every string here is ASCII
            # without HTML escapes. Bind the batch length and position too.
            binding = ["scan.selected", batch, key, request, len(ids), i, repo, source, task_key]
            require(uid == digest(json.dumps(binding, separators=(",", ":")).encode())[:16],
                    "Mismatched scan receipt task ID")
            seen.add(task_key)
            tasks.add(uid)


def check_schedule_limits(state, version):
    # A schema-9 controller would ignore a cap and might enqueue paid work.
    # Reject even a backdated zero. The count from an earlier run can be
    # higher than a subsequently lowered cap and must not be rewritten.
    schedules = state.get("schedules") or []
    require(len(schedules) <= 32, "Too many schedules")
    for plan in schedules:
        require(isinstance(plan, dict), "Invalid schedule")
        if "max_new_tasks" in plan:
            limit = plan["max_new_tasks"]
            require(version >= 10 and type(limit) is int and 0 <= limit <= 10000,
                    "Invalid schedule task limit")
        if "last_added_known" in plan:
            minute = plan.get("last_minute")
            added = plan.get("last_added")
            require(version == 10 and plan["last_added_known"] is True
                    and plan.get("last_status") in ("running", "interrupted")
                    and type(added) is int and added >= 0
                    and isinstance(minute, str) and minute.strip(), "Invalid schedule count marker")


def has_schedule_counts(state):
    return any(plan.get("last_added_known") is True for plan in state.get("schedules") or [])


def check_restore_review(state):
    # The envelope blocks pre-review controllers before the first startup.
    # After startup the controller only retains the review, not the envelope.
    envelope = state.get("schema_version")
    if "restore_source_schema" in state:
        version = state["restore_source_schema"]
        require("restore_review" in state and type(version) is int and type(envelope) is int and 0 <= version <= envelope,
                "Invalid restore source schema")
    if "restore_review" not in state:
        return
    review = state["restore_review"]
    require(state["mode"] == "live" and state.get("paused") is True and isinstance(review, dict)
            and type(envelope) is int and 7 <= envelope <= CURRENT_SCHEMA,
            "Restore review requires a paused live snapshot in schema 7 or later")
    check_fields(review, "pilot.RestoreReview", strict=True)
    for field, size in (("id", 32), ("source_sha256", 64)):
        value = review.get(field)
        require(isinstance(value, str) and re.fullmatch(f"[0-9a-f]{{{size}}}", value), "Invalid restore identifier")
    stamp = review.get("restored_at")
    require(isinstance(stamp, str) and re.fullmatch("[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z", stamp)
            and stamp != "0001-01-01T00:00:00Z", "Invalid restore time")
    try:
        datetime.strptime(stamp, "%Y-%m-%dT%H:%M:%SZ")
    except ValueError as exc:
        raise ValueError("Invalid restore time") from exc
    for field in ("webhooks", "interrupted_calls"):
        n = review.get(field)
        require(type(n) is int and 0 <= n < 2**63, "Invalid restore count")
    amount = review.get("spent_usd")
    require(type(amount) in (int, float) and 0 <= amount <= sys.float_info.max, "Invalid restore spend")


def snapshot(raw, mode):
    state = read_json(raw)
    require(isinstance(state, dict) and state.get("mode") == mode,
            "Invalid snapshot or mode mismatch")
    check_fields(state, "pilot.State")
    check_restore_review(state)
    for values in policy_overrides(state):
        check_repo_policies(values["repo_policies"])
    version = state.get("schema_version", 0)
    require(type(version) is int and 0 <= version <= CURRENT_SCHEMA, "Unsupported snapshot schema")
    # Enforce all versioned constraints on the original payload, not the
    # envelope. Retain the wire version for rollback and compatibility checks.
    version = source_schema(state)
    check_token_archive(state, version)
    check_schedule_limits(state, version)
    for values in settings_overrides(state):
        check_model_settings(values, version)
        workflow = values.get("workflow") or {}
        check_workflow_limits(workflow)
        if "pause_review_failure" in workflow:
            require(version >= 9 and type(workflow["pause_review_failure"]) is bool, "Invalid review failure policy")
    registry = state.get("access", {})
    require(isinstance(registry, dict), "Invalid access registry")
    entries = registry.get("tokens")
    require(entries is None or isinstance(entries, list), "Invalid token list")
    for entry in entries or []:
        require(isinstance(entry, dict), "Invalid token entry")
        if version < 3:
            require("scope" not in entry and "repositories" not in entry,
                    "Legacy snapshots cannot contain repository grants")
        else:
            check_scope(entry)
    check_accounts(registry, version)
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
    check_scan_receipts(state, version, by_id)
    pending = state.get("pending", {})
    require(isinstance(pending, dict) and pending.keys() <= by_id.keys(), "Invalid pending publications")
    check_publication_proofs(state, version, pending, by_id)
    check_pull_identities(state, version, pending, by_id)
    # A reconciled terminal PR is recorded directly on the completed
    # attempt starting in v6. Do not confuse this with settings history.
    for key, records in (state.get("history") or {}).items():
        for row in records or []:
            require(isinstance(row, dict), "Invalid task attempt")
            if "settings_at_claim" in row:
                claim, settings = row["settings_at_claim"], state.get("settings")
                require(mode == "live" and version >= 10 and key in by_id
                        and row.get("replay", False) is False and row.get("simulated", False) is False
                        and isinstance(settings, dict) and type(settings.get("version", 0)) is int
                        and isinstance(claim, dict) and set(claim) == {"version", "revision"}
                        and type(claim["version"]) is int and 0 <= claim["version"] <= settings.get("version", 0) < 2**64
                        and isinstance(claim["revision"], str) and re.fullmatch(r"[0-9a-f]{64}", claim["revision"]),
                        "Invalid dispatch settings reference")
            source = review_attempt(row)
            if source:
                require(mode == "live" and version >= 9 and key in by_id and type(row.get("attempt")) is int
                        and row["attempt"] == source + 1 < 2**63 and row.get("replay", False) is False
                        and row.get("simulated", False) is False, "Invalid review attempt history")
            if row.get("status") in ("merged", "closed"):
                task, pr = by_id.get(key), row.get("pr_number")
                require(version >= 6 and task and task["status"] == row["status"] and type(pr) is int
                        and 0 < pr < 2**63 and type(task.get("pr_number")) is int and task["pr_number"] == pr,
                        "Invalid terminal publication attempt")
    plans = state.get("goal_plans", [])
    require(isinstance(plans, list) and len(plans) <= 64 and (not plans or mode == "live" and version >= 3)
            and all(isinstance(plan, dict) and isinstance(plan.get("call"), dict)
                    and plan["call"].get("status") in ("running", "ok", "failed", "interrupted")
                    for plan in plans), "Invalid goal planning receipts")
    check_plan_rejections(plans, version)
    check_model_retries(state)
    check_goal_context(state, version)
    for task, call in review_decisions(state):
        require(task is not None and mode == "live" and version >= 10 and call["review_rejected"] is True
                and call.get("stage") == "review" and call.get("status") == "ok", "Invalid review decision")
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
    check_review_candidates(state, version, pending, by_id, calls)
    return state


def idle(state):
    require(state["paused"] and not any(t["status"] in ACTIVE for t in state["tasks"] or [])
            and not state.get("inflight_calls")
            and not any(plan.get("last_status") == "running" for plan in state.get("schedules") or [])
            and not any(plan["call"]["status"] == "running" for plan in state.get("goal_plans", [])),
            "Pause scheduling in the dashboard and wait for active tasks, scheduled scans and model calls to finish")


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


def output(*args, stderr=None):
    return subprocess.check_output(args, stderr=stderr)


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


def target_discards_settings(image, config, saved_base):
    # Only the target's config reader can prove it will clear overrides
    # before applying them. Keep the original bytes (including key order,
    # numbers and whitespace). The fingerprint never enters shell source.
    # None is inconclusive. An empty, successful reply confirms no change.
    if not isinstance(saved_base, str) or not re.fullmatch(r"[0-9a-f]{64}", saved_base):
        return None
    command = ('umask 077; IFS= read -r base; cat > /tmp/config.json; '
               'exec forgepilot -check -config /tmp/config.json -settings-base "$base"')
    try:
        reply = probe(image, command, saved_base.encode("ascii") + b"\n" + config)
    except ValueError:
        # An older binary, failed Docker launch or timeout proves nothing.
        return None
    if reply == b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n":
        return True
    return False if reply == b"" else None


def merged_config(base, values, mode):
    check_fields(values, "pilot.fields", strict=True)
    require(all(v is not None for v in values.values()), "Invalid online settings")
    effective = {**base, **values}
    require(effective.get("mode", "demo") == mode, "Invalid online settings")
    check_model_settings(effective)
    return json.dumps(effective, allow_nan=False).encode()


def verify_rollback_config(image, config, settings, checked=None):
    # Compare only the active policy, including JSON types. History is not
    # applied at startup. Recheck a late settings edit before saving a release.
    saved_base, values = settings.get("base"), settings.get("values") or {}
    policy = digest(json.dumps([saved_base, values], sort_keys=True, allow_nan=False).encode())
    if policy == checked:
        return checked
    try:
        base = read_json(config)
        require(isinstance(base, dict) and base.get("mode") == "live", "Configuration mode mismatch")
        check_workflow_limits(base.get("workflow"))
        check_model_settings(base)
    except ValueError:
        raise ValueError("Invalid original mounted configuration. Verify the running container's mount "
                         "and restore its exact original live configuration before upgrading.") from None

    # Only the original image can compare its loaded policy with the mounted
    # bytes. Candidate defaults and the replacement file may both differ.
    changed = target_discards_settings(image, config, saved_base)
    require(not changed, "Mounted configuration differs from the running policy. Upgrade stopped before shutdown. "
            "Restore and verify the exact original configuration in the running container's mount. "
            "Upgrade before editing, or prepare a separate file and use an atomic rename.")
    if changed is None:
        print("WARNING: -settings-base cannot confirm the running policy. Older images may not support it. "
              "Verify and preserve the original configuration. Passing ordinary checks cannot rule out "
              "an in-place edit.", file=sys.stderr)
        try:
            probe(image, CONFIG_CHECK, config)
            if values:
                probe(image, CONFIG_CHECK, merged_config(base, values, "live"))
        except ValueError:
            raise ValueError("Cannot verify the original mounted configuration and active online settings "
                             "with the previous image. Check Docker and restore the exact original "
                             "configuration before upgrading. Keep any existing rollback checkpoint.") from None
    return policy


def validate_image(image, mode, raw, state, config):
    # -check-state deliberately does not execute restoreSettings. Validate the
    # deployment and the effective settings separately with this exact image.
    base = read_json(config)
    require(isinstance(base, dict) and base.get("mode", "demo") == mode, "Configuration mode mismatch")
    check_workflow_limits(base.get("workflow"))
    check_model_settings(base)
    check_state = "-check-restore-review" if "restore_review" in state else "-check-state"
    probe(image, f"exec forgepilot {check_state} {mode}", raw)
    if has_schedule_counts(state):
        # Older schema-10 readers silently lose the interrupted run's count
        # marker on save, even after a successful generic state check.
        try:
            probe(image, f"exec forgepilot -check-schedule-counts {mode}", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify schedule count support in the target image") from exc
    if "token_archive" in state:
        # Older schema-10 readers can silently discard archived usage on save.
        try:
            probe(image, "exec forgepilot -check-token-archive live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify token archive support in the target image") from exc
    if mode == "live" and any("rejection" in plan for plan in state.get("goal_plans", [])):
        # Older schema-10 readers accept these receipts but lose the reason
        # on save, changing the result of an idempotent planning request.
        try:
            probe(image, "exec forgepilot -check-plan-rejections live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify plan rejection support in the target image") from exc
    if "scan_receipts" in state:
        # Earlier schema-10 images silently discard the receipt on save.
        # A successful generic state check alone cannot prove support.
        try:
            probe(image, f"exec forgepilot -check-scan-receipts {mode}", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify scan receipt support in the target image") from exc
    if any(review_decisions(state)):
        # A schema-10 reader can accept the state, then erase the distinction
        # between an approved review and a request for changes on startup.
        try:
            probe(image, "exec forgepilot -check-review-decisions live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify review decision support in the target image") from exc
    if has_review_feedback(state):
        # A previous image can recognize the verdict but lose its body, or
        # resume an interrupted review after only its verdict was saved.
        try:
            probe(image, "exec forgepilot -check-review-feedback live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify review feedback support in the target image") from exc
    if has_review_completion(state):
        # Earlier readers can requeue an interrupted review despite its
        # successful receipts, repeating work that may already be charged.
        try:
            probe(image, "exec forgepilot -check-review-completion live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify review completion support in the target image") from exc
    if mode == "live" and any("review_stop" in task for task in state["tasks"] or []):
        # Check the original bytes. A reader must understand both the
        # stopped phase and any SDK failure settled before a worker exited.
        try:
            probe(image, "exec forgepilot -check-review-stop live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify review stop support in the target image") from exc
    if has_attempt_settings(state):
        # A schema-10 binary can pass -check-state yet erase the dispatch's
        # settings reference on its first save. Require positive recognition.
        try:
            probe(image, "exec forgepilot -check-attempt-settings live", raw)
        except ValueError as exc:
            raise ValueError("Cannot verify dispatch settings support in the target image") from exc
    check = CONFIG_CHECK
    if any(retry_records(state)):
        # Check even when only old settings or task metrics use the feature.
        # Never activate an obsolete provider, role or template for a probe.
        try:
            probe(image, check, RETRY_PROBE)
        except ValueError as exc:
            raise ValueError("Cannot verify model retry support in the target image") from exc
    if any(goal_context_records(state)):
        try:
            probe(image, check, GOAL_CONTEXT_PROBE)
        except ValueError as exc:
            raise ValueError("Cannot verify goal context support in the target image") from exc
    if any(unexplained_ci_settings(values) for values in settings_overrides(state)):
        try:
            probe(image, check, UNEXPLAINED_CI_PROBE)
        except ValueError as exc:
            raise ValueError("Cannot verify manual CI diagnostics policy support in the target image") from exc
    for key, (label, sample) in SPECIALIST_FILTER_PROBES.items():
        if not has_specialist_filter(state, key):
            continue
        try:
            probe(image, check, sample)
        except ValueError as exc:
            raise ValueError(f"Cannot verify specialist {label} support in the target image") from exc
    probe(image, check, config)
    values = (state.get("settings") or {}).get("values") or {}
    if values:
        encoded = merged_config(base, values, mode)
        try:
            probe(image, check, encoded)
        except ValueError:
            # The original config, state and feature checks above are
            # mandatory. Only reconsider a failed check of merged values.
            if mode != "live" or not target_discards_settings(image, config, state["settings"].get("base")):
                raise
            print("The target will clear previous online settings and pause. Review the deployment before resuming.")
        else:
            if mode == "live":
                print("If the deployment fingerprint changes, startup clears online overrides and settings history "
                      "and pauses scheduling. Check approvals and budgets before resuming.")
    if "repo_policies" not in base and "repo_policies" not in values and any(policy_overrides(state)):
        # Older schema-5 binaries accept unknown settings in -check-state.
        # Verify support without activating stale repository or template IDs.
        probe(image, check, b'{"mode":"demo","repo_policies":[]}')


def restore_bytes(state, source=None, *, legacy=False):
    # Revocations since the backup are unknowable. Never restore delegated
    # authority. Keep the audit trail and the built-in admin's preferences.
    state = dict(state, paused=True)
    if "access" in state:
        state["access"] = dict(state["access"], tokens=[])
        state["access"].pop("users", None)
    inbox = state.pop("inbox", None)
    if inbox is not None and "root" in inbox:
        state["inbox"] = {"root": inbox["root"]}
    state.pop("inbox_paused_at", None)
    target = state.get("schema_version", 0) if legacy else CURRENT_SCHEMA
    if state["mode"] == "live" and target >= 7:
        # Bind to the exact source file, not a re-encoding of the JSON.
        require(isinstance(source, bytes), "Missing original restore bytes")
        # An old controller must reject even a pre-migration live restore.
        # Preserve the first source version across repeated offline restores.
        state["restore_source_schema"] = source_schema(state)
        state["schema_version"] = target
        webhooks = state.get("webhooks") or []
        require(all(isinstance(item, dict) for item in webhooks), "Invalid webhook record")
        state["restore_review"] = {
            "id": secrets.token_hex(16), "source_sha256": digest(source),
            "restored_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()),
            "webhooks": sum(item.get("status") in ("pending", "running") for item in webhooks),
            "interrupted_calls": len(state.get("inflight_calls", [])) +
                                 sum(p["call"]["status"] == "running" for p in state.get("goal_plans", [])),
            "spent_usd": state.get("spent_usd", 0),
        }
        check_restore_review(state)
        if state["tasks"]:
            state["tasks"] = [dict(task, approval_id=secrets.token_hex(32))
                              if task["status"] == "awaiting_approval" else task for task in state["tasks"]]
    return (json.dumps(state, ensure_ascii=False, allow_nan=False) + "\n").encode()


def matches_checkpoint(raw, state, original, before):
    """No container or recorded volume: accept only an exact backup or our clean restore."""
    if raw == original:
        return True
    legacy = state.get("schema_version", 0) == before.get("schema_version", 0)
    clean = restore_bytes(before, original, legacy=legacy)
    if "restore_source_schema" not in state:
        return raw == clean
    # A guarded restore regenerates only the timestamp and the nonces.
    # Keep the exact source digest, queue, accounting and review counts.
    expected = read_json(clean)
    if "restore_review" not in expected:
        return False
    for key in ("id", "restored_at"):
        expected["restore_review"][key] = state["restore_review"][key]
    for old, task, current in zip(before["tasks"] or [], expected["tasks"] or [], state["tasks"] or []):
        if task["status"] == "awaiting_approval":
            token = current.get("approval_id")
            if not isinstance(token, str) or not re.fullmatch("[0-9a-f]{64}", token) or token == old.get("approval_id"):
                return False
            task["approval_id"] = token
    return raw == (json.dumps(expected, ensure_ascii=False, allow_nan=False) + "\n").encode()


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
# Run this check in /bin/sh even when the rollback image predates the
# controller's commit marker. Never read an unconfirmed replacement as a
# backup, or mistake a marker without a main file for an unused volume.
READ_STATE = r"""
set -eu
file=$1
test -x "${file%/*}"
check_commit() {
    if [ -e "$file.precommit" ] || [ -L "$file.precommit" ]; then
        echo 'State write pending (.precommit). Retry after the write. If interrupted, stop services and restore a verified backup.' >&2
        exit 1
    fi
}
check_commit
if [ "$0" = initial ] && [ ! -e "$file" ] && [ ! -L "$file" ]; then exit 0; fi
test -f "$file" && test ! -L "$file" && test -s "$file" || exit 1
# A running controller holds the lock. Pin the file first, then check for
# both a pending write and a rollback that already removed its marker.
exec 8< "$file"
check_commit
test "$file" -ef /proc/self/fd/8 || { echo 'State changed during read. Retry.' >&2; exit 1; }
cat <&8
"""


RESTORE = r"""
set -eu
umask 077
cd /var/lib/forgepilot
file="$1.json"
exec 9>> "$1.lock"
flock -n 9 || { echo 'Data lock is held' >&2; exit 1; }
marker="$file.precommit"
interrupted=
if [ -e "$marker" ] || [ -L "$marker" ]; then
    test -f "$marker" && test ! -L "$marker" || { echo 'Invalid .precommit file. Preserve the volume.' >&2; exit 1; }
    if [ "$1" = live ] && [ "$4" != "-check-restore-review" ]; then
        echo 'Interrupted write (.precommit). Use restore with a controller supporting live restore review.' >&2
        exit 1
    fi
    interrupted=yes
fi
tmp=$(mktemp .restore-XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
test "$(sha256sum "$tmp" | cut -d ' ' -f 1)" = "$2"
forgepilot "$4" "$1" < "$tmp" >/dev/null 2>&1 || { echo 'Image rejected snapshot' >&2; exit 1; }
# Match the controller on volumes without hard links. Never overwrite an
# earlier archive. The private copy must compare equal before replacement.
preserve() {
    test ! -e "$2" && test ! -L "$2" || exit 1
    ln "$1" "$2" 2>/dev/null || (set -C; cat "$1" > "$2" && cmp -s "$1" "$2")
}
if [ -n "$interrupted" ]; then
    preserve "$marker" "$3.precommit"
    echo "Precommit snapshot preserved in the volume as $3.precommit"
fi
if [ -e "$file" ] || [ -L "$file" ]; then
    test -f "$file" && test ! -L "$file" || exit 1
    preserve "$file" "$3"
    echo "Previous snapshot preserved in the volume as $3"
fi
if [ "$4" != "-check-restore-review" ] && [ "$5" -lt "$6" ] && [ -e "$file.v$5.bak" ]; then
    # The next legacy migration must get its own exact copy.
    mv "$file.v$5.bak" "$3.v$5.bak"
fi
sync
mv "$tmp" "$file"
sync
if [ -n "$interrupted" ]; then
    # Keep blocking startup until the verified, paused restore is installed.
    test "$(sha256sum "$file" | cut -d ' ' -f 1)" = "$2"
    rm "$marker"
    sync
fi
"""


def covers_data(path):
    target = posixpath.normpath("/" + path.lstrip("/"))
    return target == DATA or target.startswith(DATA + "/")


class RestoreVolumeError(ValueError):
    """A failed inspect alone cannot distinguish a missing volume from a daemon error."""


class Deployment:
    restart_images = None

    def compose_config(self):
        # Errors from Compose may include an offending line of .env.
        return json.loads(output(*self.compose, "config", "--format", "json", stderr=subprocess.PIPE))

    @staticmethod
    def data_volume(config):
        # Compose resolves the service mount by logical key. Offline helpers
        # mount the entire named volume by its actual Docker name.
        service = config["services"]["forgepilot"]
        mounts = [v for v in service.get("volumes", []) if covers_data(v["target"])]
        require(len(mounts) == 1 and mounts[0]["target"] == DATA
                and mounts[0]["type"] == "volume" and mounts[0].get("source") == "data"
                and not mounts[0].get("read_only") and not (mounts[0].get("volume") or {}).get("subpath"),
                "Expected one writable data volume at " + DATA)
        require(not any(covers_data(v.split(":", 1)[0]) for v in service.get("tmpfs", []))
                and not any(covers_data(v.get("target", "")) for key in ("configs", "secrets")
                            for v in service.get(key, [])), "Unexpected data volume overlay")
        volume = config["volumes"]["data"]["name"]
        require(isinstance(volume, str) and re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", volume),
                "Invalid data volume name")
        return volume

    @staticmethod
    def live_config_path(config):
        paths = set()
        for name in SERVICES["live"]:
            service = config["services"].get(name, {})
            mounts = [v for v in service.get("volumes", []) if v["target"] == CONFIG]
            require(len(mounts) == 1 and mounts[0]["type"] == "bind" and mounts[0].get("read_only") is True
                    and isinstance(mounts[0].get("source"), str) and mounts[0]["source"],
                    "Expected one read-only configuration bind mount per service")
            paths.add(mounts[0]["source"])
        require(len(paths) == 1, "Controller and runner must bind the same configuration")
        return Path(paths.pop())

    def __init__(self, mode, compose_args):
        self.mode = mode
        self.secrets = "compose.secrets.yaml" in compose_args
        self.compose = ["docker", "compose", *compose_args]
        # Never log resolved environment values.
        config = self.compose_config()
        project = config["name"]
        require(re.fullmatch(r"[a-z0-9][a-z0-9_-]*", project), "Invalid Compose project")
        self.project = project
        self.volume = self.data_volume(config)
        service = config["services"]["forgepilot"]
        self.helper = service.get("image") or project + "-forgepilot"
        if self.mode == "live":
            self.runner_image = config["services"].get("runner", {}).get("image") or project + "-runner"
            self.config_path = self.live_config_path(config)
        self.release = BACKUPS / f"rollback-{project}-{mode}.json"

    def check_volume(self, config=None):
        # Each Compose command resolves its files and environment again.
        if config is None:
            config = self.compose_config()
        require(config["name"] == self.project and self.data_volume(config) == self.volume,
                "Compose project or data volume changed during maintenance")
        if self.mode == "live":
            require(self.live_config_path(config) == self.config_path,
                    "Deployment configuration path changed during maintenance")

    def config_bytes(self, mounted=False):
        if self.mode == "demo":
            return b'{"mode":"demo"}'
        if mounted:
            return output(*self.compose, "exec", "-T", "forgepilot", "cat", CONFIG)
        require(self.config_path.is_file(), "Missing deployment configuration")
        return self.config_path.read_bytes()

    def containers(self, *, created=False):
        result = {}
        for name in SERVICES[self.mode]:
            ids = output(*self.compose, "ps", *(["--all"] if created else []), "-q", name).decode().split()
            require(len(ids) == 1, f"Expected one {name} container")
            if created:
                require(output("docker", "inspect", "-f", "{{.State.Status}}", ids[0]).strip() == b"created",
                        "Expected newly created containers before starting the deployment")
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
        controller = self.containers()["forgepilot"]
        self.require_data_volume(controller)
        return output("docker", "exec", controller, "/bin/sh", "-ec", READ_STATE, "read", f"{DATA}/{self.mode}.json")

    def offline(self, writable=False, image=None):
        require(not output(*self.compose, "ps", "-q", "forgepilot", stderr=subprocess.PIPE).strip(),
                "Stop ForgePilot before restoring data")
        # Avoid silently creating a new volume for a misspelled project.
        try:
            output("docker", "volume", "inspect", self.volume, stderr=subprocess.PIPE)
        except subprocess.CalledProcessError:
            if not writable:
                raise
            raise RestoreVolumeError("Cannot inspect the restore volume. Check Docker access and the original "
                                     "Compose project and volume.") from None
        return ["docker", "run", "--rm", "-i", "--network=none", "--read-only",
                "--pull=never", "--cap-drop=ALL", "--security-opt=no-new-privileges",
                "--user=10001:10001", "--entrypoint=/bin/sh",
                "--mount", f"type=volume,src={self.volume},dst={DATA}" + ("" if writable else ",readonly"),
                image or self.helper, "-ec"]

    def restore_mount(self, image, raw, legacy):
        try:
            return self.offline(writable=True, image=image)
        except RestoreVolumeError as exc:
            if legacy:
                raise  # A downgrade must keep its original upgrade volume.
            # Docker name filters may also match a prefix or a similar name.
            # Only a successful listing without the exact name proves absence.
            try:
                names = output("docker", "volume", "ls", "--quiet", "--filter", "name=" + self.volume,
                               stderr=subprocess.PIPE).splitlines()
            except subprocess.CalledProcessError:
                raise exc from None
            if self.volume.encode() in names or any(not re.fullmatch(rb"[A-Za-z0-9][A-Za-z0-9_.-]*", n) for n in names):
                raise
            if self.mode == "demo":
                # Normally the locked restore helper checks these final bytes.
                probe(image or self.helper, "exec forgepilot -check-state demo", raw)
            flags = " --secrets" if self.secrets else ""
            raise ValueError("Restore data volume not found. Verify the original Compose project and volume. "
                             "Do not replace an existing deployment's volume. Only on a new host, after preparing "
                             "the matching local images, configuration and credentials, run "
                             f"'sh scripts/deploy.sh {self.mode} doctor --prebuilt{flags}' to prepare the volume. "
                             "Retry restore before starting any services.") from None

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

    def legacy_image(self, source, state):
        # Only an explicit, paused cross-version downgrade may omit review.
        # Check that the exact paired controller and runner are still usable
        # before replacing any volume bytes. Never infer this from a tag.
        require(self.mode == state["mode"] == "live" and state.get("schema_version", 0) < CURRENT_SCHEMA
                and "restore_review" not in state and not state.get("pending")
                and not any(t.get("manual_repair") for t in state["tasks"] or [])
                and all(isinstance(h, dict) and h.get("status") not in ("pending", "running")
                        for h in state.get("webhooks") or []),
                f"Legacy restore requires a pre-{CURRENT_SCHEMA} live checkpoint without pending publications, "
                "manual repairs, active webhooks or restore review")
        idle(state)
        release = self.read_release()
        require(release["schema"] == state.get("schema_version", 0)
                and release.get("backup_sha256") == digest(source),
                "Legacy restore requires the exact last upgrade checkpoint")
        known_volume = self.rollback_volume_known(release)
        original, before = self.upgrade_backup(release)
        require(original == source, "Upgrade checkpoint differs")
        config = self.config_bytes()
        require(digest(config) == release["config_sha256"], "Restore the original deployment configuration")
        for image in release["images"].values():
            pinned_image(image)
        image = release["images"]["forgepilot"]
        require(controller_hash(image) == release["controller_sha256"], "Previous controller changed")
        validate_image(image, self.mode, source, state, config)
        if not known_volume:
            try:
                raw = self.read_offline(image)
                current = snapshot(raw, self.mode)
            except (ValueError, subprocess.CalledProcessError):
                raise ValueError(CONFIRM_VOLUME) from None
            require(matches_checkpoint(raw, current, original, before), CONFIRM_VOLUME)
        return image

    def restore(self, path, *, legacy=False):
        source, state = verified_snapshot(path, self.mode)
        guarded = self.mode == "live" and (not legacy or state.get("schema_version", 0) >= 7)
        if legacy:
            image = self.legacy_image(source, state)
            if not guarded:
                print("WARNING: legacy restore has no recovery review. Check GitHub and provider bills manually.",
                      file=sys.stderr)
        elif guarded:
            # Even an older, empty checkpoint may be paired with a newer
            # deployment file. The state and review checks alone cannot prove
            # the installed controller can load that file and its overrides.
            image = image_id(self.helper)
            config = self.config_bytes()
            validate_image(image, self.mode, source, state, config)
        else:
            image = self.recovery_image(source)
            if ("scan_receipts" in state or has_schedule_counts(state) or any(policy_overrides(state))
                    or any(retry_records(state)) or any(goal_context_records(state))
                    or any(has_specialist_filter(state, key) for key in SPECIALIST_FILTER_PROBES)
                    or any(unexplained_ci_settings(values) for values in settings_overrides(state))):
                image = image_id(image or self.helper)
                validate_image(image, self.mode, source, state, self.config_bytes())
            elif ("users" in state.get("access", {})
                  or any("max_new_tasks" in row for row in state.get("schedules") or [])):
                # Validate schedule limits and accounts before sanitization.
                probe(image or self.helper, "exec forgepilot -check-state " + self.mode, source)
        raw = restore_bytes(state, source, legacy=legacy)
        checker = "-check-restore-review" if guarded else "-check-state"
        if guarded:
            # Old binaries can silently discard an unknown field even when
            # -check-state succeeds. Require the dedicated command by ID.
            try:
                probe(image, "exec forgepilot -check-restore-review live", raw)
            except ValueError as exc:
                raise ValueError("Live restore review check failed. Use a current image supporting "
                                 "-check-restore-review and verify the snapshot.") from exc
            # A tag changed during the probe could start an older controller
            # that accepts the original schema but silently drops the review.
            if legacy:
                pinned_image(image)
            else:
                require(image_id(self.helper) == image, "Controller image changed during live restore")
                require(self.config_bytes() == config, "Deployment configuration changed during live restore")
        if legacy:
            self.check_volume()
        previous = f"{self.mode}.json.before-restore-{secrets.token_hex(6)}"
        run(*self.restore_mount(image, raw, legacy), RESTORE, "restore", self.mode, digest(raw), previous,
            checker, str(source_schema(state)), str(CURRENT_SCHEMA), data=raw)
        require(self.read_offline(image) == raw, "Restored bytes did not match")
        if state.get("access") is not None:
            print("Delegated tokens, accounts and invitations cleared. Reissue access after verification.")
        if guarded:
            print("Live snapshot restored and paused. Review GitHub, approvals and billing as administrator "
                  "before resuming. Start only a controller supporting restore review.")
        else:
            print("Restored and verified with scheduling paused. Check GitHub before resuming.")

    def read_offline(self, image=None):
        return output(*self.offline(image=image), READ_STATE, "read", f"{DATA}/{self.mode}.json")

    def image_tags(self):
        tags = {"forgepilot": self.helper}
        if self.mode == "live":
            tags["runner"] = self.runner_image
        return tags

    @property
    def switch_path(self):
        # Keep the upgrade checkpoint byte-for-byte readable by older tools.
        return BACKUPS / f"active-rollback-{self.project}-{self.mode}.json"

    def switch_record(self):
        path = self.switch_path
        require(not path.is_symlink(), "Refusing symlinked rollback selection")
        if not path.exists():
            return None
        require(not BACKUPS.is_symlink() and path.is_file(), "Invalid rollback selection path")
        record = read_json(path.read_bytes())
        require(isinstance(record, dict) and record.keys() == {"project", "mode", "volume", "secrets", "images", "phase"}
                and record["phase"] in ("active", "switching") and record["project"] == self.project
                and record["mode"] == self.mode and record["volume"] == self.volume and record["secrets"] is self.secrets
                and isinstance(record["images"], dict) and set(record["images"]) == set(SERVICES[self.mode])
                and all(isinstance(i, str) and re.fullmatch(r"sha256:[0-9a-f]{64}", i) for i in record["images"].values()),
                "Invalid rollback selection. Check the original project, volume, mode and --secrets setting.")
        return record

    def mark_switch(self, phase, images):
        write_private(self.switch_path, json.dumps(dict(project=self.project, mode=self.mode, volume=self.volume,
                                                       secrets=self.secrets, images=images, phase=phase)).encode())

    def verify_switch(self, images, config, *, prepared=None):
        self.check_volume()
        running = self.containers()
        require(prepared is None or running == prepared, "Deployment changed during startup")
        require(self.attached_images(running) == images and self.config_bytes(mounted=True) == config,
                "Image switch not confirmed. Check status, mounted configuration, data volume and both image IDs.")

    def pinned_deployment(self, images):
        # Derive only content-addressed tags, never Compose instructions, from
        # the checkpoint or marker. Leave the staged project tags untouched.
        target = copy.copy(self)
        target.restart_images = images
        target.helper = pinned_image(images["forgepilot"])
        if self.mode == "live":
            target.runner_image = pinned_image(images["runner"])
        return target

    def restart_deployment(self, *, restore=False):
        record = self.switch_record()
        if record is None:
            return self
        if restore and record["phase"] == "switching":
            # An interrupted upgrade can require an explicit offline restore
            # before rollback is possible. Do not authorize an implicit start.
            print("Unconfirmed image switch. Using installed images for explicit offline recovery.")
            return self
        require(record["phase"] == "active", UNCONFIRMED_SWITCH)
        try:
            target = self.pinned_deployment(record["images"])
        except (ValueError, subprocess.CalledProcessError) as exc:
            raise ValueError("Active rollback image missing or changed. Restore the original forgepilot-rollback "
                             "tags by image ID before restarting. Project tags are reserved for upgrades.") from exc
        print("Using active rollback images. Project tags are unchanged. Use upgrade to switch versions.")
        return target

    def restart_command(self):
        if self.restart_images is None:
            return self.compose, {}
        services = {name: {"image": tag} for name, tag in self.image_tags().items()}
        return [*self.compose, "-f", "-"], {"data": json.dumps({"services": services}).encode()}

    def source_up(self):
        # The shell has already built and preflighted the local project tags.
        # Preserve ordinary source-up semantics for unrelated projects.
        active = self.switch_record()
        if active is None:
            run(*self.compose, "up", "-d", "--no-build", "--wait", "--wait-timeout", "120")
            return
        images, config = self.local_images(), self.config_bytes()
        running = [bool(output(*self.compose, "ps", "-q", name, stderr=subprocess.PIPE).strip())
                   for name in SERVICES[self.mode]]
        current = None
        if any(running):
            require(all(running), "Incomplete deployment. Check status and recover the original services first.")
            containers = self.containers()
            attached = self.attached_images(containers)
            require(attached == active["images"] or
                    active["phase"] == "switching" and attached == self.read_release()["images"],
                    "Running images differ from the expected release. Verify both images and recover with rollback.")
            current = self.current()
            state = snapshot(current, self.mode)
            idle(state)
            validate_image(images["forgepilot"], self.mode, current, state, config)
            require(self.containers() == containers and self.attached_images(containers) == attached
                    and self.current() == current and self.switch_record() == active
                    and self.local_images() == images and self.config_bytes() == config,
                    "Deployment changed before source switch. Check the running containers and state.")
            self.check_volume()
            run(*self.compose, "stop")
        # A one-off doctor can create an empty volume under the original
        # name. A rollback selection is never permission for a fresh install.
        raw = self.initial_state(images["forgepilot"])
        require(raw, "Rollback state missing. Check the original data volume or restore a verified backup.")
        require(current is None or raw == current, "State changed during source switch. Check the stopped volume.")
        state = snapshot(raw, self.mode)
        idle(state)
        if current is None:
            validate_image(images["forgepilot"], self.mode, raw, state, config)
        require(self.switch_record() == active and self.local_images() == images and self.config_bytes() == config,
                "Deployment changed before source switch")
        self.check_volume()
        self.mark_switch("switching", images)
        self.start_checked(images, config, raw, upgrade=True)
        self.switch_path.unlink()

    def local_images(self):
        images = {}
        for name, tag in self.image_tags().items():
            try:
                images[name] = image_id(tag)
            except subprocess.CalledProcessError as exc:
                raise ValueError(f"Local {name} image missing or inaccessible. Check docker load and project tags.") from exc
        require(self.restart_images is None or images == self.restart_images, "Rollback image ID changed")
        return images

    def doctor_overlay(self):
        # 'compose run --pull never' by itself can still build a missing
        # image. Remove every build target for these one-off checks. Pass
        # only image tags via stdin, never the rendered environment.
        tags = self.image_tags()
        overlay = "services:\n"
        for name, tag in tags.items():
            require(re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_./:@-]*", tag), "Invalid local image name")
            overlay += (f"  {name}:\n    image: {json.dumps(tag)}\n"
                        "    build: !reset null\n    pull_policy: never\n")
        data = overlay.encode()
        result = subprocess.run([*self.compose, "-f", "-", "config", "--format", "json"],
                                input=data, capture_output=True)
        require(result.returncode == 0, "Compose must support !reset to run prebuilt images")
        config = read_json(result.stdout)
        services = config["services"]
        require(set(services) == tags.keys()
                and all(services[name].get("build") is None and services[name].get("image") == tag
                        and services[name].get("pull_policy") == "never" for name, tag in tags.items()),
                "Compose did not resolve the expected prebuilt images, volume and no-build policy")
        self.check_volume(config)
        return data

    def preflight(self, *, prebuilt_images=None):
        # Unlike the offline state probes, these one-off services need the
        # deployment's real mounts and environment. Doctor never opens state.
        # Do not restart dependencies or fetch replacements for built images.
        prebuilt = prebuilt_images is not None
        if self.mode == "live" and not prebuilt:
            self.check_volume()
        opts = {"data": self.doctor_overlay()} if prebuilt else {}
        once = [*self.compose, *(["-f", "-"] if prebuilt else []), "run", "--rm", "--no-deps", "-T", "--pull", "never"]
        control = ["forgepilot", "-doctor", "-listen", ":8080"]
        if self.mode == "live":
            control += ["-config", CONFIG, "-runner-socket", "/run/forgepilot/runner.sock"]

        def doctor(*command):
            # Compose can resolve project tags again for each one-off service.
            if prebuilt:
                require(self.local_images() == prebuilt_images, "Local images changed before preflight")
            run(*once, *command, **opts)

        doctor(*control)
        if self.mode == "live":
            doctor("runner", "-doctor", "-config", CONFIG)

    def require_data_volume(self, controller):
        # One inspect. Effective mounts cover legacy Binds. A volume subpath
        # may only appear in the corresponding HostConfig mount options.
        fields = ('{{range .Mounts}}{{if eq .Destination "/var/lib/forgepilot"}}'
                  '{{println .Type .Name .RW}}{{else}}{{println (json .Destination)}}{{end}}{{end}}'
                  '{{range .HostConfig.Mounts}}{{if eq .Target "/var/lib/forgepilot"}}'
                  '{{with .VolumeOptions}}{{println (json .)}}{{end}}'
                  '{{else}}{{println (json .Target)}}{{end}}{{end}}'
                  '{{range $path, $_ := .HostConfig.Tmpfs}}{{println (json $path)}}{{end}}')
        rows = output("docker", "inspect", "-f", fields, controller, stderr=subprocess.PIPE).strip().split(b"\n")
        expected = f"volume {self.volume} true".encode()
        require(rows.count(expected) == 1, "Unexpected data volume")
        for row in rows:
            if row == expected:
                continue
            try:
                value = json.loads(row)
            except ValueError:
                raise ValueError("Unexpected data volume inspection") from None
            require((isinstance(value, dict) and not value.get("Subpath"))
                    or (isinstance(value, str) and not covers_data(value)), "Unexpected data volume overlay")

    def rollback_volume_known(self, release, *, running=False):
        # Older release records have no volume name. A stopped container can
        # still identify its original data; compose down leaves no container.
        supplied = os.environ.get("FORGEPILOT_ROLLBACK_VOLUME")
        if "volume" not in release and supplied is not None:
            require(supplied == self.volume, "FORGEPILOT_ROLLBACK_VOLUME does not match the Compose data volume")
        if running:
            return True  # current() inspects the online controller before stop.
        ids = output(*self.compose, "ps", "--all", "-q", "forgepilot").decode().split()
        require(len(ids) <= 1, "Expected at most one stopped controller")
        if ids:
            self.require_data_volume(ids[0])
            return True
        return "volume" in release or supplied is not None

    def attached_images(self, containers):
        self.require_data_volume(containers["forgepilot"])
        return {name: output("docker", "inspect", "-f", "{{.Image}}", cid).decode().strip()
                for name, cid in containers.items()}

    def start_checked(self, images, config, raw, *, upgrade=False, guard_upgrade=False):
        # A successful local build does not freeze project tags or bind mounts.
        # Create without starting, check the selected images and stopped data,
        # then start only the prepared containers and confirm the running pair.
        require(self.local_images() == images and self.config_bytes() == config,
                "Local images or configuration changed before container creation")
        self.check_volume()
        command, overlay = self.restart_command()
        run(*command, "create", "--no-build", "--pull", "never",
            "--force-recreate" if upgrade else "--no-recreate", **overlay)
        prepared = self.containers(created=True)
        require(self.attached_images(prepared) == images, "Prepared service images changed")
        require(self.initial_state(images["forgepilot"]) == raw, "Deployment data changed before startup")
        # Reading a large stopped volume can take time. Check mutable tags and
        # host configuration after that probe, immediately before starting.
        self.check_volume()
        require(self.local_images() == images, "Local service images changed before startup")
        require(self.config_bytes() == config, "Deployment configuration changed before startup")
        if guard_upgrade:
            # Even a failed or interrupted 'up --wait' can leave a running
            # candidate. A second upgrade must not save it as the old pair.
            require(self.switch_record() is None, "Rollback selection changed after shutdown")
            self.mark_switch("switching", images)
        self.start(command, recreate=False, **overlay)
        self.verify_switch(images, config, prepared=prepared)

    def initial_state(self, image):
        # The doctor has created a named volume. An absent mode file is a
        # clean install, but an empty file, symlink or read failure is not.
        return output(*self.offline(image=image), READ_STATE, "initial", f"{DATA}/{self.mode}.json")

    def require_unused_project(self):
        # Only inspect the IDs from this Compose project. Never include the
        # environment, health logs, State.Error or raw Docker diagnostics.
        fields = ('{{index .Config.Labels "com.docker.compose.service"}}|'
                  '{{index .Config.Labels "com.docker.compose.oneoff"}}|'
                  '{{.State.Status}}|{{.State.StartedAt}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|'
                  '{{range .Config.Cmd}}{{if eq . "-runner-socket"}}live{{end}}{{end}}|'
                  '{{range .Mounts}}{{if eq .Destination "/run/secrets/forgepilot"}}files{{end}}{{end}}|'
                  '{{range .Mounts}}{{if eq .Destination "/var/lib/forgepilot"}}{{.Name}}{{end}}{{end}}')
        live = self.mode == "live"
        compose = "docker compose -f compose.yaml" + (" -f compose.live.yaml" if live else "")
        if self.secrets:
            compose += " -f compose.secrets.yaml"
        deploy = f"sh scripts/deploy.sh {self.mode}"
        flags = " --secrets" if self.secrets else ""
        inspect = f"Check all containers in the original project with '{deploy} status{flags}'. Preserve its data volume."
        unknown = f"Existing deployment status could not be confirmed. {inspect}"
        services = SERVICES[self.mode]
        states = {}
        try:
            ids = output(*self.compose, "ps", "--all", "-q", stderr=subprocess.PIPE).split()
            if not ids:
                return
            require(len(ids) <= len(services) and len(set(ids)) == len(ids) and
                    all(re.fullmatch(rb"[0-9a-f]{12}|[0-9a-f]{64}", cid) for cid in ids), unknown)
            rows = output("docker", "inspect", "--type", "container", "-f", fields,
                          *(cid.decode() for cid in ids), stderr=subprocess.PIPE).decode().splitlines()
            require(len(rows) == len(ids), unknown)
            for row in rows:
                name, oneoff, status, started, health, socket, files, volume = row.split("|")
                require(name in services and name not in states and oneoff.lower() == "false", unknown)
                if name == "forgepilot":
                    require(socket == ("live" if live else "") and files == ("files" if self.secrets else "")
                            and volume == self.volume, unknown)
                require(status in ("created", "running", "exited") and
                        re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?Z", started) and
                        (status == "created") == (started == "0001-01-01T00:00:00Z"), unknown)
                states[name] = "unready" if status == "running" and health != "healthy" else status
        except (OSError, subprocess.CalledProcessError, ValueError):
            raise ValueError(unknown) from None

        complete = len(states) == len(services)
        if complete and all(s == "running" for s in states.values()):
            advice = ("All services are running and healthy. To change images, pause scheduling, wait for idle, "
                      f"back up and run '{deploy} upgrade --prebuilt{flags}'.")
        elif complete and states["forgepilot"] == "created":
            # A port collision can leave a live runner running before the
            # controller starts. Created containers prove nothing about data.
            runner = "Runner is running. " if states.get("runner") in ("running", "unready") else ""
            advice = (f"Controller created but never started. {runner}{inspect} Check FORGEPILOT_PORT. "
                      f"Only for a confirmed fresh install without prior data, run '{deploy} down{flags}', "
                      f"correct the port or startup error and retry '{deploy} up --prebuilt{flags}'.")
        elif complete and all(s == "exited" for s in states.values()):
            group = " Set FORGEPILOT_DOCKER_GID to the original socket group before invoking Compose directly." if live else ""
            advice = (f"Services are stopped. {inspect}{group} To resume the original containers after reviewing logs "
                      f"and pending work, run '{compose} start'.")
        else:
            active = sum(s in ("running", "unready") for s in states.values())
            reason = ("Only part of the deployment is running." if 0 < active < len(services)
                      else "Services are incomplete or not all healthy.")
            advice = (f"{reason} {inspect} Review '{deploy} logs{flags}' "
                      "and recover the original services first.")
        raise ValueError(f"Existing deployment. {advice}")

    def prebuilt(self, action):
        require(action in ("doctor", "up", "upgrade"), "Unknown prebuilt action")
        if action == "upgrade":
            return self.upgrade(prebuilt=True)
        return self.restart_deployment().prebuilt_start(action)

    def prebuilt_start(self, action):
        if action == "up":
            self.require_unused_project()
        images = self.local_images()
        check_prebuilt_release(images)
        config = self.config_bytes()
        self.preflight(prebuilt_images=images)
        require(self.local_images() == images and self.config_bytes() == config,
                "Local images or configuration changed during preflight")
        if action == "doctor":
            return
        raw = self.initial_state(images["forgepilot"])
        require(raw or self.restart_images is None, "Active rollback state missing. Check the original data volume.")
        if raw:
            state = snapshot(raw, self.mode)
            require(state["paused"], "Existing data must be paused before a prebuilt start")
            validate_image(images["forgepilot"], self.mode, raw, state, config)
        self.require_unused_project()
        self.start_checked(images, config, raw)

    def reload(self):
        return self.restart_deployment().reload_running()

    def reload_running(self):
        # File contents are not part of Compose's service hash. Recreate
        # deliberately without building code or replacing an upgrade checkpoint.
        tags = self.image_tags()
        containers = self.containers()
        images = self.attached_images(containers)
        require(self.restart_images is None or images == self.restart_images,
                "Running images differ from the active rollback. Check status and the original release.")

        def unchanged():
            for name, tag in tags.items():
                require(image_id(tag) == images[name], "Running image differs from local tag. Use upgrade instead.")

        unchanged()
        raw = self.current()
        state = snapshot(raw, self.mode)
        idle(state)
        config = self.config_bytes()
        self.preflight(prebuilt_images=self.restart_images)
        validate_image(images["forgepilot"], self.mode, raw, state, config)
        require(self.current() == raw and self.containers() == containers,
                "Running deployment or state changed during preflight. Recheck pause and retry.")
        require(self.config_bytes() == config, "Deployment configuration changed during preflight")
        unchanged()
        # A last-minute resume can race the final online snapshot. Check the
        # quiescent volume before replacing any service. Create without
        # starting so a renamed volume or retagged image cannot process work.
        def check_stopped():
            final = self.read_offline(images["forgepilot"])
            idle(snapshot(final, self.mode))
            require(final == raw, "State changed during reload. Review the stopped deployment.")
            require(self.config_bytes() == config, "Deployment configuration changed during reload")
            unchanged()
            self.check_volume()

        self.check_volume()
        run(*self.compose, "stop")
        check_stopped()
        command, overlay = self.restart_command()
        run(*command, "create", "--no-build", "--pull", "never", "--force-recreate", **overlay)
        prepared = self.containers(created=True)
        require(all(prepared[name] != cid for name, cid in containers.items()), "Compose reused a running container")
        require(self.attached_images(prepared) == images, "Prepared images changed during reload")
        check_stopped()
        self.start(command, recreate=False, **overlay)
        require(self.containers() == prepared, "Deployment changed during reload")
        require(self.config_bytes(mounted=True) == config, "Mounted configuration differs after reload")
        print("Running images recreated. Verify credentials before resuming scheduling.")

    def upgrade(self, *, prebuilt=False):
        active = self.switch_record()
        require(active is None or active["phase"] == "active", UNCONFIRMED_SWITCH)
        initial = snapshot(self.current(), self.mode)
        idle(initial)
        original_settings = initial.get("settings") or {}
        del initial
        prior_config = self.config_bytes(mounted=True)
        containers = self.containers()
        if prebuilt:
            local = self.local_images()
            check_prebuilt_release(local)
        if prebuilt or active is not None:
            images = self.attached_images(containers)
            require(active is None or images == active["images"],
                    "Running images differ from the active rollback. Verify both images before upgrading.")
        else:
            images = {name: output("docker", "inspect", "-f", "{{.Image}}", cid).decode().strip()
                      for name, cid in containers.items()}
        pins = [(image, rollback_tag(image)) for image in images.values()]
        if self.mode == "live":
            checked = verify_rollback_config(images["forgepilot"], prior_config, original_settings)
        del original_settings
        for image, tag in pins:
            run("docker", "image", "tag", image, tag)
        # Keep the old process available during the build, then snapshot its
        # final state after graceful shutdown. No automatic schema downgrade.
        if not prebuilt:
            run(*self.compose, "build")
            local = self.local_images()
        candidate, runner = local["forgepilot"], local.get("runner")

        def check_candidates():
            require(image_id(self.helper) == candidate, "Candidate image changed")
            if runner is not None:
                require(image_id(self.runner_image) == runner, "Candidate runner image changed")

        target = pinned_image(images["forgepilot"])
        controller = controller_hash(target)
        config = self.config_bytes()
        self.preflight(prebuilt_images=local if prebuilt else None)
        current = self.current()
        state = snapshot(current, self.mode)
        idle(state)
        if self.mode == "live":
            checked = verify_rollback_config(images["forgepilot"], prior_config, state.get("settings") or {}, checked)
        validate_image(candidate, self.mode, current, state, config)
        require(self.containers() == containers, "Deployment changed during the build")
        if active is not None:
            require(self.switch_record() == active and self.attached_images(containers) == active["images"],
                    "Active rollback changed during the build. Verify both images before upgrading.")
        check_candidates()
        require(self.config_bytes() == config, "Deployment configuration changed during upgrade")
        self.check_volume()
        run(*self.compose, "stop")
        raw = self.read_offline(target)
        state = snapshot(raw, self.mode)
        path = backup(raw, self.mode)
        if self.mode == "live" and raw != current:
            try:
                verify_rollback_config(images["forgepilot"], prior_config, state.get("settings") or {}, checked)
            except ValueError:
                raise ValueError("Services are stopped. Cannot verify the original mounted configuration with "
                                 "the final online settings. Preserve the final backup and previous rollback "
                                 "checkpoint. Verify the original deployment before restarting.") from None
        release = {"images": images, "schema": state.get("schema_version", 0), "volume": self.volume,
                   "backup": str(path), "secrets": self.secrets, "controller_sha256": controller,
                   "config_sha256": digest(prior_config), "backup_sha256": digest(raw)}
        if active is None:
            write_private(self.release, json.dumps(release).encode())
        idle(state)
        require(self.config_bytes() == config, "Deployment configuration changed during upgrade")
        if raw != current:
            validate_image(candidate, self.mode, raw, state, config)
        check_candidates()
        if active is not None:
            # Never replace the rollback evidence before the durable switch
            # guard exists. A crash on either side of this write leaves a
            # checkpoint for A and forbids a mixed B from overwriting it.
            require(self.switch_record() == active, "Rollback selection changed after shutdown")
            self.mark_switch("switching", local)
            write_private(self.release, json.dumps(release).encode())
        # With no active rollback, keep the ordinary recovery path until
        # the prepared containers pass all checks and can actually start.
        self.start_checked(local, config, raw, upgrade=True, guard_upgrade=active is None)
        self.switch_path.unlink()
        print("Upgrade healthy. Scheduling remains paused until operator review.")

    def read_release(self):
        release = read_json(self.release.read_bytes())
        check_fields(release, "rollback")
        require(isinstance(release, dict) and isinstance(release.get("images"), dict)
                and type(release.get("schema")) is int and 0 <= release["schema"] <= CURRENT_SCHEMA
                and isinstance(release.get("backup"), str), "Invalid rollback metadata")
        require(release.get("secrets") is self.secrets, "Use the original --secrets setting")
        require("volume" not in release or release["volume"] == self.volume, "Rollback data volume changed")
        require(set(release["images"]) == set(SERVICES[self.mode]), "Rollback services differ")
        if any(k in release for k in PROOFS):
            require(all(isinstance(release.get(k), str) and re.fullmatch(r"[0-9a-f]{64}", release[k])
                        for k in PROOFS), "Invalid rollback evidence")
        return release

    def upgrade_backup(self, release):
        path = Path(release["backup"])
        require(path.parent == BACKUPS and path.name.startswith(self.mode + "-") and path.suffix == ".json"
                and not path.is_symlink() and not Path(str(path) + ".sha256").is_symlink(),
                "Invalid upgrade backup path")
        original, before = verified_snapshot(path, self.mode)
        require(before.get("schema_version", 0) == release["schema"], "Upgrade backup schema changed")
        if "backup_sha256" in release:
            require(digest(original) == release["backup_sha256"], "Upgrade backup changed")
        return original, before

    def rollback(self):
        release = self.read_release()
        original, before = self.upgrade_backup(release)
        known = "backup_sha256" in release
        previous = self.pinned_deployment(release["images"])
        target = previous.helper
        config = self.config_bytes()
        if known:
            require(digest(config) == release["config_sha256"], "Restore the original deployment configuration")
            require(controller_hash(target) == release["controller_sha256"], "Previous controller changed")
        running = output(*self.compose, "ps", "-q", "forgepilot").decode().strip()
        known_volume = self.rollback_volume_known(release, running=bool(running))
        same_binary = False
        if running and known:
            image = output("docker", "inspect", "-f", "{{.Image}}", running).decode().strip()
            same_binary = controller_hash(image) == release["controller_sha256"]

        def preflight(raw):
            state = self.check_rollback(raw, release)
            # A downgrade to v7 or later creates a fresh review. Check the original
            # digest and settings instead of regenerating its nonce and time.
            guarded = self.mode == "live" and release["schema"] >= 7
            if guarded and release["schema"] < CURRENT_SCHEMA and "restore_source_schema" in state:
                require(known and state["restore_source_schema"] == release["schema"]
                        and state["restore_review"]["source_sha256"] == release["backup_sha256"],
                        "Restore review does not match the upgrade backup")
            if not known_volume:
                require(matches_checkpoint(raw, state, original, before), CONFIRM_VOLUME)
            if not same_binary and raw != original and (guarded or raw != restore_bytes(before, legacy=True)):
                require(known, "Legacy rollback metadata. Restore the verified upgrade backup first.")
                compatible_state(state, before)
            validate_image(target, self.mode, raw, state, config)

        if running:
            preflight(self.current())
            previous.local_images()
            require(self.containers()["forgepilot"] == running, "Deployment changed during rollback")
            require(self.config_bytes() == config, "Deployment configuration changed during rollback")
            self.check_volume()
            run(*self.compose, "stop")
        raw = self.read_offline(target)
        require(self.config_bytes() == config, "Deployment configuration changed during rollback")
        preflight(raw)
        backup(raw, self.mode)
        previous.local_images()
        self.check_volume()
        self.mark_switch("switching", release["images"])
        previous.start_checked(release["images"], config, raw, upgrade=True)
        self.mark_switch("active", release["images"])
        print("Previous images healthy. Review data and configuration before resuming. "
              "doctor --prebuilt, up --prebuilt and reload use these rollback images. "
              "Plain up switches to a source build. upgrade --prebuilt switches to the project tags. "
              "Preserve the active rollback record and tags.")

    def check_rollback(self, raw, release):
        state = snapshot(raw, self.mode)
        idle(state)
        if type(release["schema"]) is not int or state.get("schema_version", 0) != release["schema"]:
            advice = ("Review GitHub and billing before restoring the exact upgrade backup with --legacy-restore. "
                      "Pending publications, manual repairs and active webhooks require the current controller."
                      if self.mode == "live" and type(release["schema"]) is int and release["schema"] < CURRENT_SCHEMA
                      else f"Explicitly restore {release['backup']} before retrying rollback.")
            raise ValueError("Schema mismatch. Back up current data. " + advice)
        if self.mode == "live" and release["schema"] < 7:
            require("restore_review" not in state, "Older controllers cannot enforce live restore review")
            if release["schema"] < 6:
                pending = state.get("pending", {})
                require(not any(t["id"] in pending and t["status"] != "awaiting_approval"
                                for t in state["tasks"] or []),
                        "Older controllers cannot safely replay unverified pending publications")
        return state

    @staticmethod
    def start(command, data=None, *, recreate=True):
        run(*command, "up", "-d", "--no-build", "--pull", "never", "--force-recreate" if recreate else "--no-recreate",
            "--wait", "--wait-timeout", "120", data=data)


def rollback_tag(image):
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", image), "Invalid image ID")
    return "forgepilot-rollback:" + image[7:]


def image_id(tag):
    value = output("docker", "image", "inspect", "-f", "{{.Id}}", tag).decode().strip()
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", value), "Invalid image ID")
    return value


COMPONENT = "io.forgepilot.component"
SOURCE = "org.opencontainers.image.source"
VERSION = "org.opencontainers.image.version"
REVISION = "org.opencontainers.image.revision"
RELEASE_LABELS = (COMPONENT, SOURCE, VERSION, REVISION)
# Emit only the immutable ID and the four known labels. A missing component
# is a legacy build, whereas an explicitly empty component is malformed.
# Docker can omit Labels on an unlabelled image. Using index avoids a
# missing-key template failure without suppressing real inspect errors.
RELEASE_FORMAT = ('{"id":{{json .Id}}{{range $k, $v := (index .Config "Labels")}}{{if eq $k '
                  + " ".join(json.dumps(k) for k in RELEASE_LABELS)
                  + '}},{{json $k}}:{{json $v}}{{end}}{{end}}}')


def release_labels(image):
    require(re.fullmatch(r"sha256:[0-9a-f]{64}", image), "Invalid image ID")
    message = "Cannot verify local image release labels. Check Docker access and the imported images."
    try:
        fields = read_json(output("docker", "image", "inspect", "-f", RELEASE_FORMAT, image, stderr=subprocess.PIPE))
    except (subprocess.CalledProcessError, ValueError):
        raise ValueError(message) from None
    require(isinstance(fields, dict) and fields.pop("id", None) == image and
            all(k in RELEASE_LABELS and isinstance(v, str) for k, v in fields.items()), message)
    return fields


def check_prebuilt_release(images):
    """Detect accidental cross-release pairing, not image authenticity."""
    server = release_labels(images["forgepilot"])
    if "runner" not in images:
        require(COMPONENT not in server or server[COMPONENT] == "server",
                "Expected a ForgePilot server image. Check the demo project tag.")
        return
    runner = release_labels(images["runner"])
    if COMPONENT in server or COMPONENT in runner:
        require(server.get(COMPONENT) == "server" and runner.get(COMPONENT) == "runner",
                "Expected matching ForgePilot server and runner components. Check both project tags.")
    elif not any(labels.get(SOURCE, "").lower() == "https://github.com/destoryd/forgepilot"
                 for labels in (server, runner)):
        # Untagged local builds may inherit unrelated base image metadata.
        return

    source = server.get(SOURCE, "").lower()
    version, revision = server.get(VERSION, ""), server.get(REVISION, "")
    require(images["forgepilot"] != images["runner"] and
            re.fullmatch(r"https://github\.com/[a-z0-9][a-z0-9-]*/[a-z0-9_.-]+", source) and
            source.rsplit("/", 1)[1] not in (".", "..") and re.fullmatch(r"[0-9]+\.[0-9]+\.[0-9]+", version) and
            re.fullmatch(r"[0-9a-f]{40}", revision) and revision != "0" * 40 and
            (source, version, revision) == (runner.get(SOURCE, "").lower(), runner.get(VERSION), runner.get(REVISION)),
            "Server and runner must be distinct images from the same repository, version and commit. "
            "Import both images from one release and check the project tags.")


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
    if action in ("prebuilt-doctor", "prebuilt-up", "prebuilt-upgrade"):
        deployment.prebuilt(action.split("-", 1)[1])
    elif action == "source-up":
        deployment.source_up()
    elif action == "backup":
        backup(deployment.current(), mode)
    elif action in ("restore", "legacy-restore"):
        if action == "restore":
            deployment = deployment.restart_deployment(restore=True)
        deployment.restore(Path(path), legacy=action == "legacy-restore")
    elif action == "reload":
        deployment.reload()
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
