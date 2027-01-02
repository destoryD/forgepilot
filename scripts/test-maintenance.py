"""Exercises backup and upgrade failure boundaries without a Docker daemon."""
import importlib.util
import json
import os
import shutil
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, call, patch

spec = importlib.util.spec_from_file_location("maintenance", Path(__file__).with_name("maintenance.py"))
ops = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ops)

STATE = {"schema_version": 1, "mode": "demo", "paused": True,
         "tasks": [{"id": "abc", "status": "queued", "title": "待审批"}]}
RAW = json.dumps(STATE).encode()
DATA_MOUNT = {"type": "volume", "source": "data", "target": ops.DATA}
CONFIG_MOUNT = {"type": "bind", "source": "/tmp/example.json", "target": ops.CONFIG, "read_only": True}
REPO_POLICY = {"repo": "demo/checkout", "require_approval": True, "manual_ci": False,
               "manual_review": True, "manual_conflict": False, "max_files": 50, "max_lines": 5000,
               "test_timeout_seconds": 900, "code_prompt_template": "style_1", "review_prompt_template": "check-2"}


def inflight_snapshot():
    """A synthetic live snapshot also used by the image's -check-state test."""
    started = "2026-01-01T00:00:00Z"
    task = {"id": "abc", "repo": "test/checkout", "branch": "fp/abc", "base": "main",
            "status": "running", "attempt": 1, "max_attempts": 3}
    call = {"task_id": task["id"], "repo": task["repo"], "attempt": 1, "attempt_started_at": started,
            "started_at": started, "name": "主 Agent", "stage": "code", "slot": "main",
            "provider": "default", "model": "test", "estimate_usd": 0.25}
    history = {task["id"]: [{"status": "running", "attempt": 1, "started_at": started}]}
    return dict(STATE, schema_version=4, mode="live", history=history, tasks=[task], inflight_calls=[call])


def schedule_snapshot(mode="live", version=10, **fields):
    """One previous run with a limit that can be lowered after that run."""
    plan = {"id": "1"*16, "repo": "demo/checkout" if mode == "demo" else "sample/offline",
            "base": "main", "source": "todo", "cron": "0 9 * * *", "enabled": True,
            "created_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-01T12:00:00Z",
            "last_minute": "2026-01-01T09:00:00Z", "last_status": "ok", "last_added": 9, **fields}
    return dict(STATE, schema_version=version, mode=mode, tasks=[], schedules=[plan])


def invalid_schedule_snapshots():
    for version in range(10):
        yield schedule_snapshot(version=version, max_new_tasks=0)
    for mode in ("demo", "live"):
        yield schedule_snapshot(mode, 9, max_new_tasks=1)
        for bad in (None, False, True, 1.0, "1", -1, 10001):
            yield schedule_snapshot(mode, max_new_tasks=bad)
        yield schedule_snapshot(mode, enabled=False, max_new_tasks=0, MAX_NEW_TASKS=1)
        yield schedule_snapshot(mode, **{"max_new_ta\u017fks": 2})
        for bad in (None, False, 0, 1, 1.0, "true", {}, []):
            yield schedule_snapshot(mode, last_status="running", last_added_known=bad)
        for bad in (None, False, True, -1, 1.0, "0", [], {}):
            yield schedule_snapshot(mode, last_status="interrupted", last_added_known=True, last_added=bad)
        missing = schedule_snapshot(mode, last_status="interrupted", last_added_known=True)
        del missing["schedules"][0]["last_added"]
        yield missing
        for status in ("ok", "failed", "coalesced", "cancelled", "unavailable", ""):
            yield schedule_snapshot(mode, last_status=status, last_added_known=True)
        for minute in (None, "", " ", 1):
            yield schedule_snapshot(mode, last_status="interrupted", last_added_known=True, last_minute=minute)
        yield schedule_snapshot(mode, 9, last_status="interrupted", last_added_known=True)
        yield schedule_snapshot(mode, last_status="running", LAST_ADDED_KNOWN=True)
    # Check the payload's version even inside a current restore envelope.
    for version in (0, 7, 8, 9):
        old = schedule_snapshot(version=version)
        wrapped = json.loads(ops.restore_bytes(old, json.dumps(old).encode()))
        plan, = wrapped["schedules"]
        yield dict(wrapped, schedules=[dict(plan, max_new_tasks=1)])
        yield dict(wrapped, schedules=[dict(plan, last_status="interrupted", last_added_known=True)])


def invalid_scan_limit_snapshots():
    for version in (9, 10):
        for bad in (None, False, True, -1, 10001, 3.0, "1"):
            entry = {"values": {"workflow": {"scan_limit": bad}}}
            yield dict(schedule_snapshot("demo", version), settings=entry)
            yield dict(schedule_snapshot("live", version), settings={"history": [entry]})


def scan_receipt_snapshot(mode="demo", batches=1, sources=("todo", "issue")):
    """Private selection receipts, without an upstream preview or any API keys."""
    state = dict(STATE, schema_version=10, mode=mode, tasks=[], scan_receipts=[])
    for n in range(batches):
        row = {"batch_id": f"{n+1:024x}", "key_digest": f"{n+1:064x}", "request_digest": "c"*64, "task_ids": []}
        state["scan_receipts"].append(row)
        for i, source in enumerate(sources):
            repo = "demo/checkout"
            issue = 21+i if source == "issue" else 0
            key = ops.digest(f"{repo}\0{source}\0{issue or i}".encode())
            data = ["scan.selected", row["batch_id"], row["key_digest"], row["request_digest"],
                    len(sources), i, repo, source, key]
            uid = ops.digest(json.dumps(data, separators=(",", ":")).encode())[:16]
            row["task_ids"].append(uid)
            task = dict(id=uid, repo=repo, source=source, key=key, status="queued", max_attempts=2,
                        branch="fp/" + uid, base="main", title="Selected")
            if issue:
                task["issue_number"] = issue
            state["tasks"].append(task)
    return state


def invalid_scan_receipt_snapshots():
    state = scan_receipt_snapshot()
    row, = state["scan_receipts"]
    for rows in (None, [], {}, [None], [{}], [row]*129):
        yield dict(state, scan_receipts=rows)
    yield dict(state, schema_version=9)
    wrapped = json.loads(ops.restore_bytes(dict(state, mode="live"), b"wrapped"))
    yield dict(wrapped, restore_source_schema=9)
    yield dict(state, SCAN_RECEIPTS=[])
    for prop in row:
        yield dict(state, scan_receipts=[{k: v for k, v in row.items() if k != prop}])
    for bad in ({"extra": 1}, {"Batch_id": "0"*24}, {"key_digest": "A"*64}, {"key_digest": "a"*64},
                {"request_digest": "d"*64}, {"request_digest": False}, {"batch_id": "0"*23},
                {"batch_id": "a"*24}, {"task_ids": None}, {"task_ids": []}, {"task_ids": [None]},
                {"task_ids": row["task_ids"][:1]}, {"task_ids": row["task_ids"][::-1]},
                {"task_ids": row["task_ids"][:1]*2}):
        yield dict(state, scan_receipts=[dict(row, **bad)])
    yield dict(state, tasks=state["tasks"][:1])
    for field in ("batch_id", "key_digest"):
        multiple = scan_receipt_snapshot(batches=2)
        first, second = multiple["scan_receipts"]
        second[field] = first[field]
        yield multiple
    yield scan_receipt_snapshot(sources=["todo"]*101)
    yield scan_receipt_snapshot(sources=["manual"])
    for changed in ({"repo": "other/repo"}, {"source": "ci"}, {"key": "b"*64}, {"issue_number": 1}, {"issue_number": None}):
        copy = scan_receipt_snapshot()
        copy["tasks"][0].update(changed)
        yield copy
    for number in (True, None, -1, 0, 21, 22.0, 2**63):
        copy = scan_receipt_snapshot()
        copy["tasks"][1]["issue_number"] = number
        yield copy


def retry_snapshot():
    """One logical call, two retries. Attempt history still counts one call."""
    at = "2026-01-01T00:00:00Z"
    call = {"time": at, "attempt": 1, "provider": "default", "name": "Writer", "model": "offline",
            "stage": "code", "status": "failed", "rate_limit_retries": 2}
    task = {"id": "abc", "repo": "sample/offline", "branch": "fp/abc", "base": "main",
            "status": "failed", "attempt": 1, "max_attempts": 3, "agent_calls": [call]}
    attempt = {"attempt": 1, "calls": 1, "status": "failed", "started_at": at, "finished_at": at}
    return dict(STATE, mode="live", schema_version=8, tasks=[task], history={"abc": [attempt]})


def retry_settings(role, options, history=False):
    team = {role: options}
    if role == "specialists":
        team = {role: [{"name": "Audit", "stage": "review", "enabled": False, **options}]}
    entry = {"values": {"agents": team}}
    return {"history": [entry]} if history else entry


def advice_settings(names, history=False, stage="review"):
    team = {"planner": {"enabled": True}, "specialists": [
        {"name": "分析", "stage": "plan", "enabled": True},
        {"name": "Audit", "stage": stage, "enabled": bool(names), "advice_from": names}]}
    entry = {"values": {"agents": team}}
    return {"history": [entry]} if history else entry


def model_targets(options):
    for role in ("main", "reviewer", "planner", "repair", "specialists"):
        yield retry_settings(role, options)["values"]
        yield retry_settings(role, {"fallback": options})["values"]
    for slot in ("main", "reviewer"):
        yield {"model_routes": [{"source": "issue", slot: options}]}


def retry_plan():
    return {"key_digest": "1"*64, "request_digest": "2"*64, "repo": "sample/offline", "estimate_usd": 0.5,
            "call": {"name": "规划", "stage": "goal", "status": "failed", "time": "2026-01-01T00:00:00Z",
                     "provider": "default", "model": "offline", "attempt": 1, "rate_limit_retries": 0}}


def plan_rejection_snapshot(reason="request"):
    plan = retry_plan()
    del plan["call"]["rate_limit_retries"]
    plan.update(rejection=reason, estimated=False)
    plan["call"].update(cost_usd=0, usage={"prompt_tokens": 0, "completion_tokens": 0})
    return dict(STATE, mode="live", schema_version=10, tasks=[], goal_plans=[plan])


def token_archive_snapshot():
    row = {"day": "2026-12-01", "repo": "demo/checkout", "kind": "task", "calls": 1,
           "missing": 0, "estimated": 0, "failed": 0, "input": 3, "output": 2,
           "read": 1, "write": 0, "cost_usd": 0.005}
    return dict(STATE, mode="live", schema_version=10, tasks=[], day=row["day"], token_archive={"rows": [row]})


def invalid_token_archives():
    state = token_archive_snapshot()
    archive = state["token_archive"]
    row, = archive["rows"]
    yield dict(state, mode="demo")
    yield dict(state, schema_version=9)
    yield dict(json.loads(ops.restore_bytes(state, b"wrapped")), restore_source_schema=9)
    yield {k: v for k, v in state.items() if k != "day"}
    for bad in (None, [], {}, {"incomplete_through": state["day"]}, {"rows": None}, {"rows": {}},
                {"rows": []}, {"rows": [None]}, {"rows": [row, dict(row, cost_usd=0)]}, dict(archive, extra=0)):
        yield dict(state, token_archive=bad)
    for day in (None, True, [], "", "0000-01-01", "2025-02-29", "2026-12-1", "20261201", "2026-12-01T00:00:00Z"):
        yield dict(state, day=day)
        yield dict(state, token_archive=dict(archive, incomplete_through=day))
        yield dict(state, token_archive={"rows": [dict(row, day=day)]})
    yield dict(state, day="2026-11-30")
    yield dict(state, token_archive=dict(archive, incomplete_through="2026-12-02"))
    for field in row:
        yield dict(state, token_archive={"rows": [{k: v for k, v in row.items() if k != field}]})
        for value in (None, False, -1, "1"):
            yield dict(state, token_archive={"rows": [dict(row, **{field: value})]})
        if field not in ("day", "repo", "kind", "cost_usd"):
            for value in (float(row[field]), 2**53):
                yield dict(state, token_archive={"rows": [dict(row, **{field: value})]})
    for change in ({"extra": 0}, {"repo": "demo/.."}, {"repo": "missing"}, {"repo": []},
                   {"kind": "Task"}, {"kind": "goal"}, {"kind": []}, {"calls": 0}, {"missing": 2},
                   {"estimated": 2}, {"failed": 2}, {"calls": 6}, {"missing": 1},
                   {"input": 0, "output": 0, "read": 0}, {"input": 2**53-2}, {"write": 3},
                   {"cost_usd": 10**400}, {"cost_usd": float("inf")}):
        yield dict(state, token_archive={"rows": [dict(row, **change)]})
    metered = dict(row, calls=3, missing=1, read=0)
    for coverage in (None, [], {}, {"known": 1}, {"reported": 0}, {"known": 1, "reported": 0, "extra": 0},
                     {"known": 0, "reported": 0}, {"known": 3, "reported": 0}, {"known": 1, "reported": 2},
                     *[{"known": n, "reported": 0} for n in (None, True, 1.0, "1", -1)],
                     *[{"known": 1, "reported": n} for n in (None, False, 0.0, "0", -1)]):
        yield dict(state, token_archive={"rows": [dict(metered, cache_coverage=coverage)]})
    for change in ({"input": 1, "cache_coverage": {"known": 2, "reported": 2}},
                   {"read": 1, "cache_coverage": {"known": 2, "reported": 0}},
                   {"write": 1, "cache_coverage": {"known": 2, "reported": 0}}):
        yield dict(state, token_archive={"rows": [dict(metered, **change)]})


def invalid_plan_rejections():
    state = plan_rejection_snapshot()
    plan, = state["goal_plans"]
    call = plan["call"]
    yield dict(state, mode="demo")
    yield dict(state, schema_version=9)
    yield dict(json.loads(ops.restore_bytes(state, b"wrapped")), restore_source_schema=9)
    for reason in ("", "other", "Binding", None, False, 1, {}):
        yield plan_rejection_snapshot(reason)
    for field in ("estimated", "call.cost_usd", "call.usage", "call.usage.prompt_tokens", "call.usage.completion_tokens"):
        incomplete = plan_rejection_snapshot()
        target = incomplete["goal_plans"][0]
        parts = field.split(".")
        for part in parts[:-1]:
            target = target[part]
        del target[parts[-1]]
        yield incomplete
        target[parts[-1]] = None
        yield incomplete
    for change in ({"estimated": True}, {"estimated": 0}, {"Rejection": "binding"}, {"estimate_usd": 0},
                   {"steps": [{"title": "unexpected"}]}):
        yield dict(state, goal_plans=[dict(plan, **change)])
    for change in ({"status": "running"}, {"status": "ok"}, {"status": "interrupted"}, {"stage": "code"},
                   {"name": "Review"}, {"attempt": 2}, {"fallback": True}, {"estimated": True},
                   {"cost_usd": 0.001}, {"cache_read_usd": 0.00001},
                   {"cache_write_usd": 0.001}, {"cost_usd": False}, {"usage": None}):
        yield dict(state, goal_plans=[dict(plan, call=dict(call, **change))])
    for field in ("prompt_tokens", "completion_tokens", "cache_read_tokens", "cache_write_tokens"):
        for value in (1, False, 0.0, None):
            yield dict(state, goal_plans=[dict(plan, call=dict(call, usage=dict(call["usage"], **{field: value})))])


def review_decision_snapshot():
    """The provider succeeded, but the reviewer requested changes."""
    state = dict(retry_snapshot(), schema_version=10)
    call = state["tasks"][0]["agent_calls"][0]
    del call["rate_limit_retries"]
    call.update(name="Reviewer", stage="review", status="ok", review_rejected=True)
    return state


def review_feedback_snapshot(status="queued"):
    """Two reviewers returned 8081 UTF-8 bytes including labels."""
    state = review_decision_snapshot()
    task, = state["tasks"]
    task.update(status=status, pr_number=7, head="2"*40, pr_url="https://github.com/sample/offline/pull/7")
    state["pr_bindings"] = {"abc": {"repo_id": 8, "pr_id": 10}}
    task["agent_calls"].append(dict(task["agent_calls"][0], name="接口复核"))
    row, = state["history"]["abc"]
    row.update(calls=2, status="retry" if status == "queued" else status)
    if status == "reviewing":
        # Both calls settled before the worker could save their joined text.
        del row["finished_at"]
    else:
        task["feedback"] = "审查: 审查要求修改: " + "甲"*1333 + "1\n接口复核: 审查要求修改: " + "乙"*1337 + "LAST_OK"
        if status == "failed":
            task["error"] = task["feedback"].encode()[:1500].decode(errors="ignore") + "…"
    return state


def review_completion_snapshot():
    state = review_feedback_snapshot("reviewing")
    for call in state["tasks"][0]["agent_calls"]:
        del call["review_rejected"]
    return state


def review_stop_snapshot(reason="capacity"):
    task = {"id": "abc", "repo": "sample/offline", "base": "main", "branch": "fp/abc",
            "status": "failed", "attempt": 1, "max_attempts": 2, "error": "stopped", "review_stop": reason}
    return dict(STATE, mode="live", schema_version=10, tasks=[task])


def sdk_stop_snapshot(stage="review", *, sibling=False, charged=False):
    """A terminal SDK receipt was saved before the worker finished the attempt."""
    state = dict(inflight_snapshot(), schema_version=10)
    task, = state["tasks"]
    intent, = state["inflight_calls"]
    row, = state["history"]["abc"]
    status = "reviewing" if stage == "review" else "running"
    cost = 0.00002 if charged else 0
    role = {"plan": "规划", "code": "主 Agent", "review": "QA"}[stage]
    receipt = {"time": intent["started_at"], "attempt": 1, "name": role,
               "provider": "default", "model": "alias@" + "a"*64, "stage": stage, "status": "failed",
               "cost_usd": cost, "usage": {"prompt_tokens": 20 if charged else 0, "completion_tokens": 0}}
    task.update(status=status, review_stop="sdk", error="", agent_calls=[receipt], cost_usd=cost)
    state["spent_usd"] = cost
    if sibling:
        row.update(status=status, calls=1, cost_usd=cost)
        intent.update(name="审查", stage="review", slot="reviewer")
    else:
        del state["inflight_calls"], state["history"]
    return state


def invalid_sdk_stop_snapshots():
    state = sdk_stop_snapshot()
    task, = state["tasks"]
    call, = task["agent_calls"]
    yield dict(state, mode="demo")
    yield dict(state, schema_version=9)
    yield dict(json.loads(ops.restore_bytes(state, b"wrapped")), restore_source_schema=9)
    yield dict(state, pending={"abc": {}})
    for change in ({"status": "failed", "error": "stopped"}, {"status": "queued"}, {"status": "running"},
                   {"status": "testing"}, {"review_stop": "service"}, {"review_stop": "capacity"},
                   {"attempt": 0}, {"attempt": True}, {"error": "stopped"}, {"error": None},
                   {"approval_id": "abc"}, {"journal_digest": "a"*64}, {"review_source_attempt": 1},
                   {"manual_repair": True}, {"agent_calls": []}, {"agent_calls": [None]}):
        yield dict(state, tasks=[dict(task, **change)])
    for change in ({"attempt": 2}, {"attempt": True}, {"status": "ok"}, {"status": "interrupted"},
                   {"stage": "code"}, {"stage": "plan"}, {"stage": "goal"}):
        yield dict(state, tasks=[dict(task, agent_calls=[dict(call, **change)])])


def invalid_review_decision_snapshots():
    state = review_decision_snapshot()
    yield dict(state, mode="demo")
    old = dict(state, schema_version=9)
    yield old
    yield json.loads(ops.restore_bytes(old, json.dumps(old).encode()))
    task, = state["tasks"]
    call, = task["agent_calls"]
    for change in ({"stage": "code"}, {"stage": "plan"}, {"status": "failed"}, {"status": "interrupted"},
                   {"REVIEW_REJECTED": True}, {"goal_context_files": 1},
                   *[{"review_rejected": x} for x in (False, None, 1, 0, "true")]):
        yield dict(state, tasks=[dict(task, agent_calls=[dict(call, **change)])])
    plan = retry_plan()
    plan["call"].update(review_rejected=True)
    yield dict(state, goal_plans=[plan])


def invalid_retry_snapshots():
    state = retry_snapshot()
    for role in ("main", "reviewer", "repair", "planner", "specialists"):
        for history in (False, True):
            yield dict(state, settings=retry_settings(role, {"rate_limit_retries": None}, history))
            yield dict(state, settings=retry_settings(role, {"retry_delay_seconds": 1}, history))
    for bad in (-1, 3, 1.0, True, "1"):
        yield dict(state, settings=retry_settings("planner", {"rate_limit_retries": bad}))
    for bad in (-1, 61, 0.0, False, None, "2"):
        yield dict(state, settings=retry_settings("specialists", {"rate_limit_retries": 1, "retry_delay_seconds": bad}, True))
    yield dict(state, settings=retry_settings("repair", {"rate_limit_retries": 0, "retry_delay_seconds": 1}))
    yield dict(state, mode="demo")
    task, = state["tasks"]
    call, = task["agent_calls"]
    for change in ({"fallback": True}, {"status": "simulated"}, {"status": "interrupted"}, {"stage": "goal"},
                   {"stage": "other"}, {"RATE_LIMIT_RETRIES": 2},
                   *[{"rate_limit_retries": x} for x in (False, None, 1.0, -1, 3, "2")]):
        yield dict(state, tasks=[dict(task, agent_calls=[dict(call, **change)])])
    for bad in (None, 1):
        receipt = retry_plan()
        receipt["call"]["rate_limit_retries"] = bad
        yield dict(state, goal_plans=[receipt])


def goal_context_snapshot():
    """A dependent goal step after a merged PR. IDs mirror Go's JSON field order."""
    def digest(value):
        return ops.digest(json.dumps(value, separators=(",", ":")).encode())

    at = "2026-01-01T00:00:00Z"
    plan = {"repo": "sample/offline", "title": "Example",
            "steps": [{"title": "Library"}, {"title": "Client", "depends_on": [1]}]}
    goal = dict(plan, base="main", created_at=at, id=digest(["goal", "main", plan])[:16])
    tasks = []
    for i, step in enumerate(plan["steps"]):
        key = digest(["goal-task", goal["id"], i])
        tasks.append({"id": key[:16], "key": key, "repo": goal["repo"], "base": "main", "branch": "fp/"+key[:16],
                      "source": "goal", "goal_id": goal["id"], "title": step["title"], "attempt": 1, "max_attempts": 3,
                      "description": f"长期目标 · Example\n本次只完成任务 {i+1}/2 · {step['title']}"})
    parent, child = tasks
    parent.update(status="merged", pr_number=7, pr_url="https://github.com/sample/offline/pull/7", head="a"*40)
    child.update(status="failed", depends_on=[parent["id"]],
                 agent_calls=[{"time": at, "attempt": 1, "provider": "default", "name": "Writer", "model": "offline",
                               "stage": "code", "status": "failed", "goal_context_files": 8}])
    return dict(STATE, mode="live", schema_version=9, tasks=tasks, goals=[goal])


def context_settings(count, history=False):
    entry = {"values": {"workflow": {"goal_context_files": count}}}
    return {"history": [entry]} if history else entry


def context_plan(count):
    receipt = retry_plan()
    del receipt["call"]["rate_limit_retries"]
    receipt["call"]["goal_context_files"] = count
    return receipt


def invalid_goal_context_snapshots():
    state = goal_context_snapshot()
    parent, child = state["tasks"]
    call, = child["agent_calls"]
    blank = dict(STATE, schema_version=9, tasks=[])
    for history in (False, True):
        yield dict(blank, schema_version=8, settings=context_settings(0, history))
        for bad in (None, True, 1.0, "1", -1, 9):
            yield dict(blank, settings=context_settings(bad, history))
    yield dict(state, schema_version=8)
    yield dict(state, mode="demo")
    for dependencies in ([], [None], [""]):
        yield dict(state, tasks=[parent, dict(child, depends_on=dependencies)])
    yield dict(state, tasks=[parent, dict(child, source="manual")])
    # A first step is a valid goal task but cannot have inherited context.
    yield dict(state, tasks=[dict(parent, agent_calls=[call]), dict(child, agent_calls=[])])
    for override in ({"stage": "review"}, {"stage": "goal"}, {"status": "simulated"}, {"status": "interrupted"},
                     {"GOAL_CONTEXT_FILES": 1}, *[{"goal_context_files": n} for n in (None, False, 0.0, "2", -1, 9)]):
        yield dict(state, tasks=[parent, dict(child, agent_calls=[dict(call, **override)])])
    for bad in (None, True, 0.0, "0", -1, 1, 9):
        yield dict(blank, mode="live", goal_plans=[context_plan(bad)])


def publication_snapshot(stage="create", correction=False):
    """ASCII-only fixture in forge.Publication field order, shared with -check-state."""
    correction = correction or stage == "patch"
    journal = {"Repo": "test/checkout", "Base": "main", "BaseSHA": "1"*40,
               "Branch": "forgepilot/abc", "Title": "Offline fixture", "Body": "Test publication",
               "ExpectedHead": "2"*40 if correction else "", "ExpectedPR": 7 if correction else 0,
               "PreparedAt": "2026-01-01T00:00:00Z", "Original": {"readme.md": "before\n"},
               "Changes": {"readme.md": "after\n"}}
    checksum = ops.digest(json.dumps(journal, separators=(",", ":")).encode())
    task = {"id": "abc", "repo": journal["Repo"], "branch": journal["Branch"], "base": journal["Base"],
            "head": journal["ExpectedHead"], "pr_number": journal["ExpectedPR"], "journal_digest": checksum,
            "pr_url": "https://github.com/test/checkout/pull/7" if correction else "",
            "status": "queued", "attempt": 1, "max_attempts": 3}
    state = dict(STATE, schema_version=6, mode="live", tasks=[task], pending={"abc": journal})
    if stage == "awaiting_approval":
        task.update(status=stage, approval_id="review")
        return state
    proof = {"stage": stage, "publication_digest": checksum}
    if stage == "legacy":
        task["status"] = "failed"
        proof.update(repo_id=0, author_id=0, author_type="", head_sha="", tree_sha="")
    elif stage != "ready":
        proof.update(repo_id=8, author_id=9, author_type="Bot", head_sha="3"*40, tree_sha="4"*40)
        if correction:
            proof["pr_id"] = 10
        if stage != "ref":
            proof["marker"] = "5"*64
    state["publication_proofs"] = {"abc": proof}
    return state


def bound_snapshot(stage="patch", *, pin_journal=True):
    # Above JS's safe integer range. The journal order mirrors Go's wire
    # format exactly, including the two new optional fields at the end.
    repo, pr = 2**53 + 1, 2**63 - 1
    state = publication_snapshot(stage, correction=True)
    state.update(schema_version=8, pr_bindings={"abc": {"repo_id": repo, "pr_id": pr}})
    journal = state["pending"]["abc"]
    if pin_journal:
        journal.update(ExpectedRepoID=repo, ExpectedPRID=pr)
    checksum = ops.digest(json.dumps(journal, separators=(",", ":")).encode())
    state["tasks"][0]["journal_digest"] = checksum
    if "publication_proofs" in state:
        proof = state["publication_proofs"]["abc"]
        proof["publication_digest"] = checksum
        if proof.get("pr_id"):
            proof.update(repo_id=repo, pr_id=pr)
    return state


def invalid_binding_snapshots():
    state = bound_snapshot()
    pin = state["pr_bindings"]["abc"]
    for version in range(8):
        yield dict(STATE, mode="live", tasks=[], schema_version=version, pr_bindings={})
    yield dict(STATE, mode="demo", tasks=[], schema_version=8, pr_bindings={})
    yield dict(state, schema_version=7)
    yield {k: v for k, v in state.items() if k != "pr_bindings"}
    yield dict(state, PR_Bindings={})
    for bindings in (None, [], {}, {"abc": None}, {"abc": {}}, {"abc": pin, "other": pin},
                     {"ABC": pin}, {"abc": dict(pin, extra=42)}, {"abc": dict(pin, PR_ID=1)}):
        yield dict(state, pr_bindings=bindings)
    for field in ("repo_id", "pr_id"):
        yield dict(state, pr_bindings={"abc": {k: v for k, v in pin.items() if k != field}})
        for value in (0, -1, True, "1", 1.0, None, 2**63, pin[field] - 1):
            yield dict(state, pr_bindings={"abc": dict(pin, **{field: value})})
        # A legacy correction with an unchanged journal can only use its
        # proof when both numeric IDs match the durable task binding.
        bad = bound_snapshot(pin_journal=False)
        bad["publication_proofs"]["abc"][field] -= 1
        yield bad
    ordinary = dict(live_upgrade_snapshot(manual_repair=False), schema_version=8, pr_bindings=state["pr_bindings"])
    for number in (0, -1, True, None):
        yield dict(ordinary, tasks=[dict(ordinary["tasks"][0], pr_number=number)])
    for stage in ("ready", "awaiting_approval"):
        yield bound_snapshot(stage, pin_journal=False)
        bad = bound_snapshot(stage)
        bad["pending"]["abc"]["ExpectedPR"] = 0
        yield bad
    for field in ("ExpectedRepoID", "ExpectedPRID"):
        bad = bound_snapshot()
        del bad["pending"]["abc"][field]
        yield bad
        for value in (0, -1, None, False, 1.0, "1", 2**63, 1):
            bad = bound_snapshot("awaiting_approval")
            bad["pending"]["abc"][field] = value
            yield bad
    # With omitempty these would otherwise hash to the old journal and pass.
    for version in (6, 7, 8):
        for changes in ({"ExpectedRepoID": None}, {"ExpectedPRID": 0},
                        {"ExpectedRepoID": 0, "ExpectedPRID": 0}, {"ExpectedPRID": None, "ExpectedRepoID": None}):
            bad = dict(publication_snapshot("patch"), schema_version=version)
            bad["pending"]["abc"].update(changes)
            yield bad


def review_snapshot(queued=False):
    """Offline candidate shared by Python, the Go CLI and restore checks."""
    task = {"id": "abc", "repo": "sample/offline", "base": "main", "branch": "forgepilot/abc",
            "attempt": 1, "max_attempts": 2, "status": "failed", "files": ["src/a.txt"],
            "summary": "Repair sample", "diff": "+after\n", "path_info": {"scope": "a"*64}}
    candidate = {"source_attempt": 1, "base_sha": "b"*40, "changes": {"src/a.txt": "after\n"},
                 "digest": "6b978aa7ea64eae0f1c73ed666c099d540f517c63aeb6016fe182607841d4da1"}
    if queued:
        task.update(status="queued", review_source_attempt=1)
        candidate["authorized_revision"] = "d"*64
    return dict(STATE, mode="live", schema_version=9, tasks=[task], review_candidates={"abc": candidate})


def review_history_snapshot():
    task = {"id": "abc", "repo": "sample/offline", "base": "main", "branch": "forgepilot/abc",
            "status": "failed", "attempt": 2, "max_attempts": 2}
    row = {"attempt": 2, "status": "failed", "started_at": "2026-01-01T00:00:00Z",
           "finished_at": "2026-01-01T00:00:01Z", "review_source_attempt": 1}
    return dict(STATE, mode="live", schema_version=9, tasks=[task], history={"abc": [row]})


def attempt_settings_snapshot():
    state = dict(review_history_snapshot(), schema_version=10, settings={"version": 0})
    row, = state["history"]["abc"]
    del row["review_source_attempt"]
    row["settings_at_claim"] = {"version": 0, "revision": "a" * 64}
    return state


def invalid_attempt_settings_snapshots():
    state = attempt_settings_snapshot()
    yield dict(state, mode="demo")
    old = dict(state, schema_version=9)
    yield old
    yield json.loads(ops.restore_bytes(old, json.dumps(old).encode()))
    yield dict(state, settings=None)
    yield dict(state, settings={"version": None})
    row, = state["history"]["abc"]
    claim = row["settings_at_claim"]
    for invalid in (None, False, 1, [], {}, {"version": 0}, {"revision": "a" * 64},
                    *[dict(claim, version=v) for v in (None, False, -1, 1, "0", 2**64)],
                    *[dict(claim, revision=v) for v in (None, 0, "", "a" * 63, "A" * 64, "a" * 65)]):
        yield dict(state, history={"abc": [dict(row, settings_at_claim=invalid)]})
    for change in ({"simulated": True}, {"replay": True}, {"simulated": None}, {"replay": None},
                   {"Settings_At_Claim": claim}):
        yield dict(state, history={"abc": [dict(row, **change)]})


def invalid_review_snapshots():
    failed, queued = review_snapshot(), review_snapshot(True)
    task, = failed["tasks"]
    candidate = failed["review_candidates"]["abc"]
    for version in range(9):
        yield dict(failed, schema_version=version, review_candidates={})
    yield dict(failed, mode="demo", review_candidates={})
    yield dict(failed, schema_version=8)
    yield dict(failed, Review_Candidates={})
    for registry in (None, [], {"abc": None}, {"abc": {}}, {"ABC": candidate}, {"abc": candidate, "extra": candidate}):
        yield dict(failed, review_candidates=registry)
    for change in ({"source_attempt": 0}, {"source_attempt": True}, {"source_attempt": 2},
                   {"digest": "a"*63}, {"digest": "A"*64}, {"base_sha": "0"*40}, {"base_sha": "A"*40},
                   {"base_sha": "a"*39}, {"changes": None}, {"changes": {}}, {"changes": {"src/a.txt": None}},
                   {"changes": {"src/b.txt": "new"}}, {"authorized_revision": "d"*64},
                   {"Source_Attempt": 1}, {"authorized_revision": None}, {"authorized_revision": ""},
                   {"changes": {"src/a.txt": "\x00"}}, {"changes": {"src/a.txt": " \n"}}):
        yield dict(failed, review_candidates={"abc": dict(candidate, **change)})
    for path in ("../file", "/abs", "src//b", "src/./b", "src/a/", "C:/a", "src\\b", "src/.hidden"):
        row = dict(candidate, changes={path: "new"})
        yield dict(failed, tasks=[dict(task, files=[path])], review_candidates={"abc": row})
    for changes in ({"src/b": "x", "src/a": "y"}, {f"src/{i:02}": "x" for i in range(51)}):
        yield dict(failed, tasks=[dict(task, files=list(changes))],
                   review_candidates={"abc": dict(candidate, changes=changes)})
    for change in ({"status": "running"}, {"status": "queued"}, {"archived": True}, {"approval_id": "old"},
                   {"reserved_pr": True}, {"manual_repair": True}, {"diff": ""}, {"summary": " "},
                   {"path_info": {}}, {"files": []}, {"attempt": True},
                   {"pr_number": 7, "head": "e"*40, "pr_url": "https://github.com/sample/offline/pull/7"},
                   {"review_source_attempt": 1}, {"review_source_attempt": None}):
        yield dict(failed, tasks=[dict(task, **change)])
    yield dict(failed, pending={"abc": {}})
    yield dict(failed, inflight_calls=inflight_snapshot()["inflight_calls"])
    yield dict(queued, review_candidates={})
    yield dict(queued, review_candidates={"abc": candidate})
    for revision in ("", None, "a"*63, "A"*64):
        yield dict(queued, review_candidates={"abc": dict(candidate, authorized_revision=revision)})
    for change in ({"review_source_attempt": 0}, {"review_source_attempt": 2}, {"max_attempts": 3}):
        yield dict(queued, tasks=[dict(queued["tasks"][0], **change)])
    history = review_history_snapshot()
    yield dict(history, mode="demo")
    yield dict(history, schema_version=8)
    row, = history["history"]["abc"]
    for change in ({"review_source_attempt": 2}, {"review_source_attempt": True}, {"review_source_attempt": None},
                   {"review_source_attempt": -1}, {"simulated": True}, {"replay": True}):
        yield dict(history, history={"abc": [dict(row, **change)]})
    for version, value in ((8, False), (8, True), (9, 1), (9, "true"), (9, None)):
        entry = {"values": {"workflow": {"pause_review_failure": value}}}
        for settings in (entry, {"history": [entry]}):
            yield dict(STATE, schema_version=version, tasks=[], settings=settings)


def invalid_publication_snapshots():
    state = publication_snapshot()
    proof = state["publication_proofs"]["abc"]
    for version in range(6):
        yield dict(state, schema_version=version)
    yield dict(state, mode="demo")
    yield dict(state, pending={})
    yield dict(publication_snapshot("legacy"), tasks=state["tasks"])
    yield dict(publication_snapshot("awaiting_approval"), publication_proofs={"abc": proof})
    yield {k: v for k, v in state.items() if k != "publication_proofs"}
    for registry in (None, [], {}, {"abc": None}, {"ABC": proof}, {"abc": proof, "other": proof}):
        yield dict(state, publication_proofs=registry)
    for change in ({"stage": ""}, {"stage": "ready"}, {"stage": "legacy"}, {"stage": "ref"},
                   {"stage": "patch"}, {"publication_digest": "a"*64}, {"repo_id": 0},
                   {"author_id": True}, {"pr_id": 2**63}, {"pr_id": 7}, {"author_type": "App"},
                   {"tree_sha": "3"*40}, {"head_sha": "1"*40}, {"head_sha": "A"*40},
                   {"marker": "A"*64}, {"marker": ""}, {"marker": None}, {"stage_extra": 1},
                   {"STAGE": "ready"}):
        yield dict(state, publication_proofs={"abc": dict(proof, **change)})
    for value in ("", "A"*64, "a"*63):
        yield dict(state, tasks=[dict(state["tasks"][0], journal_digest=value)],
                   publication_proofs={"abc": dict(proof, publication_digest=value)})
    for change in ({"pr_id": 0}, {"stage": "create"}, {"head_sha": "2"*40}, {"marker": ""}):
        update = publication_snapshot("patch")
        update["publication_proofs"]["abc"].update(change)
        yield update


def terminal_snapshot(status):
    task = {"id": "abc", "repo": "test/checkout", "base": "main", "branch": "forgepilot/abc",
            "head": "2"*40, "pr_url": "https://github.com/test/checkout/pull/7",
            "status": status, "pr_number": 7, "attempt": 1, "max_attempts": 3}
    row = {"status": status, "pr_number": 7, "attempt": 1, "started_at": "2026-01-01T00:00:00Z",
           "finished_at": "2026-01-01T00:00:01Z"}
    return dict(STATE, schema_version=6, mode="live", tasks=[task], history={"abc": [row]})


def account_snapshot():
    """Only dummy digests. The same fixture is validated by the image in CI."""
    at = "2026-05-10T12:00:00.123456789Z"
    account = {"name": "Observer", "role": "viewer", "scope": "all", "revision": 1,
               "created_at": at, "updated_at": at}
    active = dict(account, id="a"*24, username="tester", status="active", scope="selected",
                  repositories=["demo/checkout"], password_scheme="pbkdf2-sha256-v1",
                  password_digest="1"*64, salt="2"*32)
    invited = dict(account, id="b"*24, username="next", status="invited", invite_digest="3"*64,
                   invite_expires_at="2026-05-11T12:00:00.123456789Z")
    disabled = dict(account, id="c"*24, username="former", status="disabled")
    token = {"id": "d"*24, "scope": "all", "name": "Test", "role": "viewer", "digest": "4"*64,
             "created_at": at, "expires_at": "2026-05-11T12:00:00Z"}
    audit = [{"at": at, "actor_id": "root", "role": "admin", "name": "Admin",
              "action": "account.invite", "target_id": invited["id"]}]
    inbox = {"root": {"muted": ["paused"]}, active["id"]: {"muted": ["budget"]},
             token["id"]: {"muted": ["failed"]}}
    return dict(STATE, schema_version=5, tasks=[], inbox=inbox,
                access={"users": [active, invited, disabled], "tokens": [token], "audit": audit})


def goal_queue_audit_snapshot(mode="live", *, legacy=False):
    """Same schema, goal, tasks and credentials. Only the audit differs."""
    state = dict(goal_context_snapshot(), mode=mode, schema_version=10, access=account_snapshot()["access"])
    parent, child = state["tasks"]
    for field in ("pr_number", "pr_url", "head"):
        del parent[field]
    del child["agent_calls"]
    for task in state["tasks"]:
        task.update(status="queued", attempt=0, prioritized=True)
    token, = state["access"]["tokens"]
    token.update(role="operator", name="Operator")
    if not legacy:
        target = state["goals"][0]["id"]
        admin = dict(at=token["created_at"], actor_id="root", name="Admin", role="admin", target_id=target)
        operator = dict(admin, actor_id=token["id"], name=token["name"], role=token["role"])
        state["access"]["audit"][:0] = [
            dict(operator, action="goals.prioritize"), dict(admin, action="goals.resume"),
            dict(operator, action="goals.pause")]
    return state


def invalid_goal_queue_audits():
    # Keep exactly one suspect event so an unrelated failure cannot mask it.
    for change in ({"target_id": ""}, {"target_id": "a"*24}, {"target_id": "A"*16},
                   {"role": "viewer"}, {"role": "approver"}, {"action": "tasks.pause"}):
        state = goal_queue_audit_snapshot()
        audit = state["access"]["audit"]
        audit[:] = [dict(audit[0], **change)]
        yield state


def live_upgrade_snapshot(*, manual_repair=True):
    # 1.17 introduced these two fields within schema 6. Preserve the source
    # through preflight. Startup is responsible for isolating a manual repair.
    state = dict(account_snapshot(), mode="live", schema_version=6)
    state["tasks"] = [{"id": "abc", "repo": "sample/offline", "base": "main", "branch": "forgepilot/abc",
                       "status": "queued", "manual_repair": True, "attempt": 1, "max_attempts": 3,
                       "pr_number": 7, "pr_url": "https://github.com/sample/offline/pull/7", "head": "a"*40}]
    if not manual_repair:
        del state["tasks"][0]["manual_repair"]
    state["history"] = {"abc": [{"attempt": 1, "pr_number": 7, "pr_rechecked": True, "status": "pr_open",
                                 "started_at": "2026-01-01T00:00:00Z", "finished_at": "2026-01-01T00:00:01Z"}]}
    return state


def invalid_account_snapshots():
    state = account_snapshot()
    access = state["access"]
    active, invited, disabled = access["users"]
    for version in range(5):
        for users in (None, [], [disabled]):
            yield dict(state, schema_version=version, access={"users": users}, inbox={})
    for users in (None, {}, [None], [active, active], [dict(disabled, username="tester"), active],
                  [dict(disabled, id=access["tokens"][0]["id"])], [dict(disabled, username="root")],
                  [dict(disabled, role="admin")], [dict(disabled, invite_digest="3"*64)],
                  [dict(disabled, revision=True)], [dict(disabled, updated_at="2025-01-01T00:00:00Z")],
                  [dict(invited, invite_expires_at="2026-05-11T12:00:00.123456780Z")],
                  [dict(invited, password_digest="1"*64)], [dict(invited, invite_digest="")],
                  [dict(active, repositories=[])], [dict(active, repositories=["demo/.."])],
                  [dict(active, password_digest="a")], [dict(active, password_scheme="unknown")],
                  [dict(active, salt="")], [dict(active, invite_digest="a"*64)]):
        yield dict(state, access=dict(access, users=users), inbox={})


@unittest.skipUnless(shutil.which("sh"), "requires a local POSIX shell")
class StateFiles(unittest.TestCase):
    """Exercise the actual helper scripts in a temporary directory, without Docker."""

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.file = self.root / "live.json"
        self.marker = self.root / "live.json.precommit"
        self.archive = self.root / "live.json.before-restore-test"
        self.previous = self.root / (self.archive.name + ".precommit")
        self.file.write_bytes(b"candidate")
        self.d = object.__new__(ops.Deployment)
        self.d.mode = "live"
        self.d.offline = Mock(return_value=["/bin/sh", "-ec"])
        self.d.containers = Mock(return_value={"forgepilot": "controller"})
        self.d.require_data_volume = Mock()
        self.readers = (self.d.current, self.d.read_offline, lambda: self.d.initial_state("old-image"))

        def local(*args):
            if args[:3] == ("docker", "exec", "controller"):
                args = args[3:]
            self.assertEqual(args[:2], ("/bin/sh", "-ec"))
            return ops.subprocess.check_output(["sh", "-ec", args[2].replace(ops.DATA, "."), *args[3:-1],
                                                args[-1].replace(ops.DATA, ".")], cwd=self.root, stderr=ops.subprocess.PIPE)

        fake = patch.object(ops, "output", local)
        fake.start()
        self.addCleanup(fake.stop)

    def test_unmarked_old_and_empty_volumes(self):
        (self.root / "demo.json.precommit").write_bytes(b"other mode")
        for read in self.readers:
            self.assertEqual(read(), b"candidate")
        self.file.unlink()
        self.assertEqual(self.d.initial_state("old-image"), b"")
        with self.assertRaises(ops.subprocess.CalledProcessError):
            self.d.read_offline()
        self.file.touch()
        with self.assertRaises(ops.subprocess.CalledProcessError):
            self.d.initial_state("old-image")

    def test_interrupted_write_blocks_all_readers_even_without_main_file(self):
        os.link(self.file, self.marker)
        for phase in ("linked", "replaced", "missing"):
            if phase != "linked":
                self.file.unlink()
                if phase == "replaced":
                    self.file.write_bytes(b"replacement")
            for read in self.readers:
                with self.subTest(phase=phase, reader=read.__name__):
                    with self.assertRaises(ops.subprocess.CalledProcessError) as err:
                        read()
                    self.assertIn(b"precommit", err.exception.stderr)
                    self.assertEqual(err.exception.output, b"")
            self.assertEqual(self.marker.read_bytes(), b"candidate")

    def test_online_read_rechecks_marker_and_open_file(self):
        opened = 'exec 8< "$file"'
        for hook, reason in (('ln "$file" "$file.precommit"', b"precommit"),
                             ('echo prior > old; mv old "$file"', b"State changed")):
            script = ops.READ_STATE.replace(opened, opened + "\n" + hook)
            with self.subTest(hook=hook), patch.object(ops, "READ_STATE", script):
                with self.assertRaises(ops.subprocess.CalledProcessError) as err:
                    self.d.current()
                self.assertIn(reason, err.exception.stderr)
                self.assertEqual(err.exception.output, b"")
            self.marker.unlink(missing_ok=True)

    def restore(self, *, checker="-check-restore-review", hooks=""):
        # Only stub the image's validator, the kernel lock and host-wide sync.
        stubs = 'flock() { test "$*" = "-n 9"; }\nforgepilot() { cat >/dev/null; }\nsync() { :; }\n'
        script = stubs + hooks + "\n" + ops.RESTORE.replace("cd " + ops.DATA, "cd .")
        raw = b'{"mode":"live","paused":true}\n'
        return ops.subprocess.run(["sh", "-ec", script, "restore", "live", ops.digest(raw), self.archive.name,
                                   checker, "5", str(ops.CURRENT_SCHEMA)], cwd=self.root, input=raw, capture_output=True)

    def test_explicit_recovery_preserves_both_files(self):
        self.marker.write_bytes(b"previous")
        result = self.restore()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.archive.read_bytes(), b"candidate")
        self.assertEqual(self.previous.read_bytes(), b"previous")
        self.assertFalse(self.marker.exists())
        self.assertEqual(self.d.read_offline(), b'{"mode":"live","paused":true}\n')

    def test_recovery_without_hard_links_preserves_private_copies(self):
        self.marker.write_bytes(b"previous")
        result = self.restore(hooks="ln() { return 1; }")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.archive.read_bytes(), b"candidate")
        self.assertEqual(self.previous.read_bytes(), b"previous")
        self.assertFalse(self.marker.exists())
        if os.name == "posix":
            for path in (self.archive, self.previous):
                self.assertEqual(path.stat().st_mode & 0o777, 0o600)

    def test_recovery_with_missing_main_file_never_overwrites_evidence(self):
        self.file.rename(self.marker)
        self.previous.write_bytes(b"existing archive")
        self.assertNotEqual(self.restore().returncode, 0)
        self.assertEqual(self.previous.read_bytes(), b"existing archive")
        self.assertEqual(self.marker.read_bytes(), b"candidate")
        self.assertFalse(self.file.exists())
        self.previous.unlink()
        self.assertEqual(self.restore().returncode, 0)
        self.assertEqual(self.previous.read_bytes(), b"candidate")
        self.assertFalse(self.marker.exists())
        self.assertTrue(json.loads(self.d.read_offline())["paused"])

    def test_legacy_controller_allowed_only_without_marker(self):
        self.marker.write_bytes(b"previous")
        result = self.restore(checker="-check-state")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"precommit", result.stderr)
        self.assertEqual(self.file.read_bytes(), b"candidate")
        self.assertEqual(self.marker.read_bytes(), b"previous")
        self.assertFalse(self.archive.exists())
        self.marker.unlink()
        self.assertEqual(self.restore(checker="-check-state").returncode, 0)
        self.assertEqual(self.archive.read_bytes(), b"candidate")

    def test_failed_restore_cannot_clear_a_marker(self):
        self.marker.write_bytes(b"previous")
        self.assertNotEqual(self.restore(hooks="forgepilot() { return 1; }").returncode, 0)
        self.assertEqual(self.file.read_bytes(), b"candidate")
        self.assertFalse(self.archive.exists())
        # Force an error after replacement but before confirming the new bytes.
        result = self.restore(hooks='sync() { if [ -e "$tmp" ]; then return 0; fi; return 1; }')
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.archive.read_bytes(), b"candidate")
        self.assertEqual(self.marker.read_bytes(), b"previous")
        with self.assertRaises(ops.subprocess.CalledProcessError):
            self.d.read_offline()

    def test_recovery_rejects_an_invalid_marker(self):
        self.marker.mkdir()
        self.assertNotEqual(self.restore().returncode, 0)
        self.assertTrue(self.marker.is_dir())
        self.assertEqual(self.file.read_bytes(), b"candidate")
        if os.name == "posix":
            self.marker.rmdir()
            self.marker.symlink_to("missing")
            with self.assertRaises(ops.subprocess.CalledProcessError):
                self.d.initial_state("old-image")
            self.assertNotEqual(self.restore().returncode, 0)
            self.assertTrue(self.marker.is_symlink())


class Snapshots(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "backups"
        target = patch.object(ops, "BACKUPS", self.path)
        target.start()
        self.addCleanup(target.stop)

    def external_snapshot(self, raw):
        # Simulate an imported file with a valid checksum, bypassing backup().
        path = self.path.parent / "incoming.json"
        path.write_bytes(raw)
        Path(str(path) + ".sha256").write_text(ops.digest(raw), encoding="ascii")
        return path

    def test_roundtrip_and_integrity(self):
        path = ops.backup(RAW, "demo")
        self.assertEqual(path.read_bytes(), RAW)
        self.assertEqual(ops.verify(path, "demo"), STATE)
        self.assertNotEqual(ops.backup(RAW, "demo"), path)
        if os.name == "posix":
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(self.path.stat().st_mode & 0o777, 0o700)
        with self.assertRaisesRegex(ValueError, "mode"):
            ops.verify(path, "live")
        path.write_bytes(RAW + b"\n")
        with self.assertRaisesRegex(ValueError, "Checksum"):
            ops.verify(path, "demo")

    def test_reject_invalid_backups(self):
        for raw in [b"{", b"{}", b'{"mode":"live","mode":"demo","tasks":null,"paused":true}',
                    *[json.dumps(dict(STATE, **fields)).encode() for fields in [
                        {"schema_version": 11}, {"schema_version": True}, {"paused": 0},
                        {"Schema_Version": 4}, {"Inflight_Calls": []}, {"schema_version": -1},
                        {"tasks": [dict(STATE["tasks"][0], Status="running")]},
                        {"schema_version": 2, "tasks": [{"id":"x","status":"running","paused":True}]},
                        {"schema_version": 1, "tasks": [{"id":"x","status":"queued","paused":True}]},
                        {"tasks": [None]}, {"tasks": STATE["tasks"] * 2},
                        {"Paused": False}, {"pending": {"orphan": {}}}, {"spent_usd": float("nan")}]]]:
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                ops.backup(raw, "demo")
        self.assertFalse(self.path.exists())
        self.assertIsNone(ops.snapshot(b'{"mode":"demo","tasks":null,"paused":false}', "demo")["tasks"])

    def test_schema_two_preserves_individual_pause_and_rejects_downgrade(self):
        raw = json.dumps(dict(STATE, schema_version=2,
                              tasks=[{"id":"x","status":"queued","paused":True}])).encode()
        self.assertTrue(ops.snapshot(raw, "demo")["tasks"][0]["paused"])
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        with self.assertRaisesRegex(ValueError, "Schema mismatch"):
            deployment.check_rollback(raw, {"schema":1,"backup":"before.json"})
        deployment.check_rollback(raw, {"schema":2,"backup":"before.json"})

    def test_ambiguous_json_never_reaches_backup_restore_upgrade_or_rollback(self):
        deployment = object.__new__(ops.Deployment)
        deployment.project = "project"
        deployment.mode = "live"
        deployment.offline = Mock()
        deployment.containers = Mock()
        state = inflight_snapshot()
        raw = json.dumps(state).encode()
        malformed = [
            raw.replace(b'"schema_version": 4', rb'"schema_version": 3, "schema_\u0076ersion": 4'),
            raw.replace(b'"schema_version"', rb'"\u017fchema_version"'),
            raw.replace(b'"inflight_calls"', rb'"inflight_calls": [], "inflight_\u0063alls"'),
            raw.replace(b'"inflight_calls"', rb'"INFLIGHT_CALLS": [], "inflight_calls"'),
            raw.replace(b'"slot"', rb'"\u017flot": "planner", "slot"'),
            raw.replace(b'"task_id"', rb'"tas\u212a_id": "other", "task_id"'),
            raw.replace(b'"estimate_usd"', rb'"estimate_usd": 7, "estimate_\u0075sd"'),
            raw[:-1] + rb', "future": {"path": 1, "\u0070ath": 2}}',
        ]
        for bad in malformed:
            self.assertNotEqual(raw, bad)
            deployment.current = Mock(return_value=bad)
            path = self.external_snapshot(bad)
            for action, args in [(ops.backup, (bad, "live")), (ops.verify, (path, "live")),
                                 (deployment.restore, (path,)), (deployment.upgrade, ()),
                                 (deployment.check_rollback, (bad, {"schema": 4, "backup": "previous.json"}))]:
                with self.subTest(action=action.__name__, bad=bad), self.assertRaisesRegex(
                        ValueError, "Duplicate JSON fields|Noncanonical JSON field"):
                    action(*args)
        deployment.offline.assert_not_called()
        deployment.containers.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_nested_record_names_must_match_go_tags(self):
        state = inflight_snapshot()
        call, = state["inflight_calls"]
        for key in call:
            bad = dict(state, inflight_calls=[dict(call, **{key.upper(): None})])
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "Noncanonical"):
                ops.snapshot(json.dumps(bad).encode(), "live")
        for fields in [
            {"access": {"ToKens": []}},
            {"access": {"Uſers": []}},
            {"access": {"users": [{"Password_Digest": "x"}]}},
            {"access": {"users": [{"Invite_digest": "x"}]}},
            {"access": {"tokens": [{"scope": "all", "Scope": "selected"}]}},
            {"access": {"tokens": [{"scope": "all", "Repoſitories": ["test/other"]}]}},
            {"access": {"tokens": [{"scope": "all", "Digest": "x"}]}},
            {"inbox": {"root": {"Read": []}}},
            {"history": {"abc": [{"status": "failed", "STATUS": "running"}]}},
            {"tasks": [dict(state["tasks"][0], agent_calls=[{"Estimated": True}])]},
            {"goal_plans": [{"call": {"status": "ok", "usage": {"Prompt_Tokens": 1}}}]},
            {"pending": {"abc": {"Changes": {}, "changes": {}}}},
            {"settings": {"values": {"agents": {"main": {"fallback": {"Provider": "other"}}}}}},
            {"settings": {"history": [{"values": {"model_routes": [{"Source": "ci"}]}}]}},
            {"settings": {"values": {"Repo_Policies": []}}},
            {"settings": {"history": [{"values": {"repo_policies": [{"Manual_CI": True}]}}]}},
            {"bulk_receipts": [{"result": {"items": [{"Task_id": "other"}]}}]},
            {"schedules": [{"Enabled": True}]}, {"goals": [{"steps": [{"Depends_on": [1]}]}]},
        ]:
            with self.subTest(fields=fields), self.assertRaisesRegex(ValueError, "Noncanonical"):
                ops.snapshot(json.dumps(dict(state, **fields)).encode(), "live")

    def test_case_sensitive_map_keys_and_unknown_extensions_survive_restore(self):
        files = {"README": "upper", "readme": "lower", "Title": "one", "title": "two"}
        extension = {"status": 1, "Status": 2, "Schema_Version": 5, "payload": "🚀"}
        state = dict(STATE, schema_version=4, tasks=[*STATE["tasks"], {"id": "ABC", "status": "queued"}],
                     history={"abc": [{"status": "failed"}], "ABC": [{"status": "cancelled"}]},
                     pending={"abc": {"Original": files, "Changes": files, "Extension": extension}},
                     repo_spend={"test/checkout": 1, "test/Checkout": 2},
                     future=extension, Future=files, **{"acceß": extension})
        raw = json.dumps(state).encode()  # Includes a valid escaped surrogate pair.
        path = ops.backup(raw, "demo")
        self.assertEqual(ops.verify(path, "demo"), state)
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        deployment.release = self.path / "rollback.json"
        deployment.offline = Mock(return_value=["mock"])
        deployment.read_offline = Mock()
        with patch.object(ops, "run") as run:
            run.side_effect = lambda *args, data: setattr(deployment.read_offline, "return_value", data)
            deployment.restore(path)
            self.assertEqual(json.loads(run.call_args.kwargs["data"]), state)

    def test_no_lossy_unicode_or_key_collisions(self):
        for suffix in [rb'"\ud800": 1, "\ufffd": 2', rb'"future": "\udc00"', b'"future": "\xff"']:
            with self.subTest(suffix=suffix), self.assertRaisesRegex(ValueError, "encoding"):
                ops.backup(RAW[:-1] + b", " + suffix + b"}", "demo")
        self.assertFalse(self.path.exists())

    def test_rollback_metadata_rejects_duplicate_or_ambiguous_keys_before_docker(self):
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        deployment.secrets = False
        deployment.release = self.path.parent / "rollback.json"
        with patch.object(ops, "output") as output, patch.object(ops, "run") as run:
            for override in [rb'"schema": 3', rb'"\u0073chema": 3', rb'"Schema": 3', rb'"Secrets": true',
                             rb'"Volume": "other"', rb'"future": {"value": 1, "value": 2}']:
                deployment.release.write_bytes(
                    b'{"schema": 4, "images": {}, "backup": "before", "secrets": false, ' + override + b'}')
                with self.subTest(override=override), self.assertRaisesRegex(ValueError, "Duplicate|Noncanonical"):
                    deployment.rollback()
            output.assert_not_called()
            run.assert_not_called()

    def test_repository_grants_require_version_three_and_survive_preflight(self):
        def raw(version, grant):
            return json.dumps(dict(STATE, schema_version=version, access={"tokens":[grant]})).encode()
        grant = {"scope":"selected", "repositories":["demo/one","demo/two"]}
        self.assertEqual(ops.snapshot(raw(3, grant), "demo")["access"]["tokens"], [grant])
        self.assertTrue(ops.snapshot(raw(3, {"scope":"all"}), "demo"))
        for version, data in [(2, grant), (3, {}), (3, {"scope":"selected"}),
                              (3, dict(grant, scope="all")), (3, dict(grant, repositories=[])),
                              (3, dict(grant, repositories=["demo/one","demo/one"]))]:
            with self.subTest(data=data), self.assertRaises(ValueError):
                ops.snapshot(raw(version, data), "demo")
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        with self.assertRaisesRegex(ValueError, "Schema mismatch"):
            deployment.check_rollback(raw(3, grant), {"schema":2,"backup":"before.json"})

    def test_restore_requires_valid_data_and_pauses_before_install(self):
        path = ops.backup(json.dumps(dict(STATE, paused=False)).encode(), "demo")
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        deployment.release = self.path / "rollback.json"
        deployment.offline = Mock(return_value=["mock"])
        deployment.read_offline = Mock(return_value=RAW)
        with patch.object(ops, "run") as run:
            # Validate the actual bytes handed to the locked container.
            run.side_effect = lambda *args, data: setattr(deployment.read_offline, "return_value", data)
            deployment.restore(path)
            self.assertEqual(json.loads(run.call_args.kwargs["data"]), STATE)
            self.assertIn(ops.digest(run.call_args.kwargs["data"]), run.call_args.args)
            path.write_bytes(b"invalid")
            with self.assertRaisesRegex(ValueError, "Checksum"):
                deployment.restore(path)
            self.assertEqual(run.call_count, 1)

    def test_all_schemas_roundtrip_and_block_cross_schema_rollback(self):
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        for version in range(ops.CURRENT_SCHEMA + 1):
            state = dict(STATE, schema_version=version)
            raw = json.dumps(state).encode()
            with self.subTest(version=version):
                path = ops.backup(raw, "demo")
                self.assertEqual(ops.verify(path, "demo"), state)
                deployment.check_rollback(raw, {"schema": version, "backup": str(path)})
                with self.assertRaisesRegex(ValueError, "Schema mismatch"):
                    deployment.check_rollback(raw, {"schema": (version - 1) % (ops.CURRENT_SCHEMA + 1),
                                                    "backup": str(path)})

    def test_schedule_limits_survive_backup_and_restore_without_changing_prior_runs(self):
        for mode in ("demo", "live"):
            for version, fields in [(9, {}), (10, {}), (10, {"max_new_tasks": 0}),
                                    (10, {"last_status": "running", "last_added_known": True, "last_added": 0}),
                                    (10, {"last_status": "interrupted", "last_added_known": True}),
                                    (10, {"max_new_tasks": 1}), (10, {"max_new_tasks": 10000, "enabled": False})]:
                state = schedule_snapshot(mode, version, **fields)
                raw = json.dumps(state).encode()
                path = ops.backup(raw, mode)
                saved = ops.verify(path, mode)
                restored = ops.snapshot(ops.restore_bytes(saved, raw), mode)
                self.assertEqual(restored["schedules"], state["schedules"])
                self.assertEqual(path.read_bytes(), raw)
                if mode == "live":
                    self.assertEqual((restored["schema_version"], restored["restore_source_schema"]), (10, version))
                    self.assertEqual(restored["restore_review"]["source_sha256"], ops.digest(raw))
                else:
                    self.assertEqual(restored, state)

    def test_invalid_schedule_limits_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_schedule_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_schedule_limit_is_not_an_unrelated_extension_or_a_global_cap(self):
        state = schedule_snapshot(version=9)
        state["extra"] = {"max_new_tasks": "unknown extension"}
        self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
        for schedules in ([None], [{}]*33):
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(state, schedules=schedules)).encode(), "live")

    def test_scan_receipts_preserved_through_backup_and_restore(self):
        cases = [scan_receipt_snapshot("demo", 128), scan_receipt_snapshot("live", sources=["todo"]*100),
                 scan_receipt_snapshot("live", sources=["ci", "fixme", "missing_doc", "missing_test", "duplicate"])]
        for state in cases:
            # History order, completion and archival may change independently.
            mode = state["mode"]
            state["tasks"].reverse()
            state["tasks"][0].update(status="cancelled", archived=True)
            raw = json.dumps(state).encode()
            path = ops.backup(raw, mode)
            self.assertEqual(ops.verify(path, mode), state)
            restored = ops.snapshot(ops.restore_bytes(state, raw), mode)
            self.assertEqual(restored["scan_receipts"], state["scan_receipts"])
            self.assertEqual(restored["tasks"], state["tasks"])
            self.assertEqual("restore_review" in restored, mode == "live")

    def test_invalid_scan_receipts_rejected_before_backup_and_writable_mount(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_scan_receipt_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_invalid_attempt_settings_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_attempt_settings_snapshots()):
            d.mode = state["mode"]
            raw = json.dumps(state).encode()
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_sdk_stop_backup_and_restore_preserve_current_failed_call(self):
        for stage in ("plan", "code", "review"):
            with self.subTest(stage=stage):
                state = sdk_stop_snapshot(stage, charged=stage == "code")
                self.assertNotIn("history", state)
                raw = json.dumps(state).encode()
                path = ops.backup(raw, "live")
                self.assertEqual(ops.verify(path, "live"), state)
                restored = ops.snapshot(ops.restore_bytes(state, raw), "live")
                self.assertEqual(restored["tasks"], state["tasks"])
                self.assertEqual(restored["spent_usd"], state["spent_usd"])
                self.assertEqual(restored["restore_review"]["interrupted_calls"], 0)
                with self.assertRaisesRegex(ValueError, "active tasks"):
                    ops.idle(restored)

    def test_invalid_review_stops_rejected_before_backup_or_restore(self):
        state = review_stop_snapshot()
        task, = state["tasks"]
        invalid = [dict(state, mode="demo"), dict(state, schema_version=9)]
        invalid.extend(invalid_sdk_stop_snapshots())
        invalid.extend(dict(state, tasks=[dict(task, review_stop=code)]) for code in ("", "unknown", False, None))
        for change in ({"status": "queued"}, {"attempt": 0}, {"attempt": True}, {"error": ""},
                       {"approval_id": "abc"}, {"journal_digest": "a"*64}, {"review_source_attempt": 1},
                       {"manual_repair": True}):
            invalid.append(dict(state, tasks=[dict(task, **change)]))
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, item in enumerate(invalid):
            d.mode = item["mode"]
            raw = json.dumps(item).encode()
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_invalid_review_decisions_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_review_decision_snapshots()):
            d.mode = state["mode"]
            raw = json.dumps(state).encode()
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_workflow_scan_limits_preserved_across_versions_and_restore(self):
        for version in range(ops.CURRENT_SCHEMA + 1):
            for workflow in ({}, {"scan_limit": 0}, {"scan_limit": 1}, {"scan_limit": 10000}):
                entry = {"values": {"workflow": workflow}}
                fields = {"max_new_tasks": 3} if version >= 10 else {}
                state = dict(schedule_snapshot(version=version, **fields), settings=dict(entry, history=[entry]))
                raw = json.dumps(state).encode()
                restored = ops.snapshot(ops.restore_bytes(ops.snapshot(raw, "live"), raw), "live")
                self.assertEqual(restored["settings"], state["settings"])
                self.assertEqual(restored["schedules"], state["schedules"])

    def test_invalid_scan_limit_in_active_settings_or_history_prevents_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_scan_limit_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(index=index), self.assertRaisesRegex(ValueError, "workflow scan limit"):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaisesRegex(ValueError, "workflow scan limit"):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_invalid_accounts_are_rejected_before_sanitization(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        d.offline = Mock()
        for index, state in enumerate(invalid_account_snapshots()):
            raw = json.dumps(state).encode()
            with self.subTest(index=index):
                with self.assertRaises(ValueError):
                    ops.backup(raw, "demo")
                with self.assertRaises(ValueError):
                    d.restore(self.external_snapshot(raw))
        d.offline.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_restored_backup_checks_the_source_and_removes_all_delegated_identities(self):
        state = account_snapshot()
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "demo")
        d = object.__new__(ops.Deployment)
        d.mode, d.helper = "demo", "project-forgepilot"
        d.release = self.path / "rollback.json"
        d.offline = Mock(return_value=["mock"])
        d.read_offline = Mock(return_value=ops.restore_bytes(state))
        with patch.object(ops, "probe", side_effect=ValueError("invalid source")) as probe, \
                patch.object(ops, "run") as run:
            with self.assertRaisesRegex(ValueError, "invalid source"):
                d.restore(path)
            probe.assert_called_once_with(d.helper, "exec forgepilot -check-state demo", raw)
            run.assert_not_called()
            probe.side_effect = None
            d.restore(path)
            restored = json.loads(run.call_args.kwargs["data"])
            self.assertEqual(restored["access"], {"tokens": [], "audit": state["access"]["audit"]})
            self.assertEqual(restored["inbox"], {"root": state["inbox"]["root"]})
            self.assertEqual(ops.verify(path, "demo"), state)
            self.assertEqual(run.call_args.args[-2:], ("5", str(ops.CURRENT_SCHEMA)))

    def test_goal_queue_audit_survives_backup_and_sanitized_restore(self):
        for mode in ("demo", "live"):
            state = goal_queue_audit_snapshot(mode)
            raw = json.dumps(state).encode()
            path = ops.backup(raw, mode)
            restored = ops.snapshot(ops.restore_bytes(ops.verify(path, mode), raw), mode)
            self.assertEqual(path.read_bytes(), raw)
            self.assertEqual(restored["access"], {"tokens": [], "audit": state["access"]["audit"]})
            self.assertEqual(restored["goals"], state["goals"])
            self.assertEqual(restored["tasks"], state["tasks"])
            self.assertTrue(restored["paused"])
            self.assertEqual("restore_review" in restored, mode == "live")

    def test_restore_preserves_inflight_calls_without_allowing_an_upgrade(self):
        state = inflight_snapshot()
        # A cancelled task can still have an outstanding billable request.
        state["tasks"][0]["status"] = "cancelled"
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "live")
        deployment = object.__new__(ops.Deployment)
        deployment.project = "project"
        deployment.mode, deployment.helper = "live", "test-helper"
        deployment.config_bytes = Mock(return_value=b'{"mode":"live"}')
        deployment.release = self.path / "rollback.json"
        deployment.current = Mock(return_value=raw)
        deployment.offline = Mock(return_value=["mock"])
        deployment.read_offline = Mock()
        with patch.object(ops, "run") as run, patch.object(ops, "probe"), \
                patch.object(ops, "image_id", return_value="sha256:" + "a"*64):
            with self.assertRaisesRegex(ValueError, "model calls"):
                deployment.upgrade()
            with self.assertRaisesRegex(ValueError, "model calls"):
                deployment.check_rollback(raw, {"schema": 4, "backup": str(path)})
            run.assert_not_called()
            run.side_effect = lambda *args, data: setattr(deployment.read_offline, "return_value", data)
            deployment.restore(path)
            restored = json.loads(run.call_args.kwargs["data"])
            self.assertEqual(restored.pop("restore_review")["interrupted_calls"], 1)
            self.assertEqual(restored, dict(state, schema_version=ops.CURRENT_SCHEMA, restore_source_schema=4))
            self.assertEqual(run.call_args.args[-3:], ("-check-restore-review", "4", str(ops.CURRENT_SCHEMA)))

    def test_live_restores_bind_original_bytes_and_rotate_approval_ids_and_reviews(self):
        state = publication_snapshot("awaiting_approval")
        state.update(paused=False, spent_usd=2.125, goal_plans=[{"call": {"status": "running"}}],
                     webhooks=[{"status": s} for s in ("ok", "running", "pending", "failed")])
        source = json.dumps(state, indent=2).encode() + b"\n"
        review_ids, approvals = set(), set()
        for _ in range(2):
            raw = ops.restore_bytes(state, source)
            restored = ops.snapshot(raw, "live")
            self.assertTrue(restored["paused"])
            self.assertEqual(restored["webhooks"], state["webhooks"])
            self.assertEqual(restored["pending"], state["pending"])
            review = restored["restore_review"]
            self.assertEqual(review["source_sha256"], ops.digest(source))
            self.assertEqual((review["webhooks"], review["interrupted_calls"], review["spent_usd"]), (2, 1, 2.125))
            self.assertRegex(review["id"], "^[0-9a-f]{32}$")
            self.assertRegex(review["restored_at"], "^[0-9-]{10}T[0-9:]{8}Z$")
            review_ids.add(review["id"])
            approvals.add(restored["tasks"][0]["approval_id"])
        self.assertEqual(len(review_ids), 2)
        self.assertEqual(len(approvals), 2)
        self.assertEqual(json.loads(source), state)
        again = ops.snapshot(ops.restore_bytes(restored, raw), "live")
        self.assertNotIn(again["restore_review"]["id"], review_ids)
        self.assertNotIn(again["tasks"][0]["approval_id"], approvals)
        self.assertEqual(again["restore_review"]["source_sha256"], ops.digest(raw))
        self.assertEqual(again["restore_source_schema"], state["schema_version"])

    def test_review_is_live_and_paused_even_before_migration(self):
        for version in range(ops.CURRENT_SCHEMA + 1):
            state = dict(STATE, mode="live", paused=False, schema_version=version)
            raw = json.dumps(state).encode()
            restored = ops.snapshot(ops.restore_bytes(state, raw), "live")
            self.assertTrue(restored["paused"])
            self.assertEqual(restored["schema_version"], ops.CURRENT_SCHEMA)
            self.assertEqual(restored["restore_source_schema"], version)
            self.assertEqual(restored["restore_review"]["source_sha256"], ops.digest(raw))
        review = {"id": "a"*32, "source_sha256": "b"*64, "restored_at": "2026-05-10T12:00:00Z",
                  "webhooks": 0, "interrupted_calls": 0, "spent_usd": 0}
        state = dict(STATE, mode="live", schema_version=7, restore_review=review)
        self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
        for key in review:
            missing = {k: v for k, v in review.items() if k != key}
            with self.subTest(missing=key), self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(state, restore_review=missing)).encode(), "live")
        for bad in (None, [], {}, *[dict(review, **change) for change in (
                {"ID": "a"*32}, {"extra": True}, {"id": "a"*33}, {"source_sha256": "A"*64},
                {"restored_at": "2026-02-29T00:00:00Z"}, {"restored_at": "0001-01-01T00:00:00Z"},
                {"webhooks": True}, {"interrupted_calls": -1}, {"spent_usd": -1}, {"spent_usd": None})]):
            with self.subTest(review=bad), self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(state, restore_review=bad)).encode(), "live")
        for bad in (dict(state, mode="demo"), dict(state, paused=False), dict(state, Restore_Review=review),
                    dict(state, schema_version=6), dict(state, schema_version=6, restore_source_schema=5),
                    dict(state, Restore_Source_Schema=6), dict(STATE, schema_version=7, restore_source_schema=0),
                    *[dict(state, restore_source_schema=v) for v in (None, "6", True, 0.0, -1, 8)]):
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(bad).encode(), bad["mode"])

    def test_restore_envelope_preserves_original_migration_checks(self):
        original = b'{"mode":"live","tasks":[],"paused":true}'
        wrapped = ops.snapshot(ops.restore_bytes(ops.snapshot(original, "live"), original), "live")
        self.assertEqual((wrapped["schema_version"], wrapped["restore_source_schema"]), (ops.CURRENT_SCHEMA, 0))
        review = wrapped["restore_review"]
        before = dict(publication_snapshot("ready"), schema_version=5)
        del before["publication_proofs"]
        # A v5 journal must be migrated, not held to v6 proof requirements.
        state = dict(before, schema_version=7, restore_review=review, restore_source_schema=5)
        self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
        for origin, data in ((6, before), (5, publication_snapshot("patch")), (5, terminal_snapshot("merged")),
                             (4, account_snapshot()), (3, inflight_snapshot())):
            bad = dict(data, mode="live", schema_version=7, restore_review=review, restore_source_schema=origin)
            with self.subTest(origin=origin), self.assertRaises(ValueError):
                ops.snapshot(json.dumps(bad).encode(), "live")

    def test_legacy_rollback_cannot_clear_review_or_run_unverified_publications(self):
        d = object.__new__(ops.Deployment)
        d.mode = "live"
        for version in (0, 3, 5, 6):
            state = dict(STATE, mode="live", schema_version=version)
            raw = json.dumps(state).encode()
            release = {"schema": version, "backup": "source"}
            d.check_rollback(raw, release)
            with self.assertRaisesRegex(ValueError, "Schema mismatch"):
                d.check_rollback(ops.restore_bytes(state, raw), release)
        for stage in ("ready", "awaiting_approval"):
            state = dict(publication_snapshot(stage), schema_version=5)
            state.pop("publication_proofs", None)
            raw = json.dumps(state).encode()
            release = {"schema": 5, "backup": "source"}
            if stage == "ready":
                with self.assertRaisesRegex(ValueError, "pending publications"):
                    d.check_rollback(raw, release)
            else:
                d.check_rollback(raw, release)
            with self.assertRaisesRegex(ValueError, "Legacy restore"):
                d.restore(self.external_snapshot(raw), legacy=True)

    def test_live_pr_bindings_keep_exact_ids_and_old_proof_journals(self):
        for state in (bound_snapshot(), bound_snapshot("ready"), bound_snapshot("awaiting_approval"),
                      bound_snapshot("ref"), bound_snapshot(pin_journal=False),
                      dict(publication_snapshot("patch"), schema_version=8),
                      dict(live_upgrade_snapshot(), schema_version=8, pr_bindings={})):
            raw = json.dumps(state).encode()
            path = ops.backup(raw, "live")
            self.assertEqual(ops.verify(path, "live"), state)
            restored = ops.snapshot(ops.restore_bytes(state, raw), "live")
            self.assertEqual((restored["schema_version"], restored["restore_source_schema"]), (ops.CURRENT_SCHEMA, 8))
            for field in ("pr_bindings", "pending", "publication_proofs"):
                self.assertEqual(restored.get(field), state.get(field))

    def test_invalid_pr_bindings_fail_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.mode = "live"
        for index, state in enumerate(invalid_binding_snapshots()):
            raw = json.dumps(state).encode()
            with self.subTest(case=index), self.assertRaises(ValueError):
                ops.backup(raw, state["mode"])
            d.mode = state["mode"]
            with self.subTest(case=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))

    def test_review_envelopes_retain_source_version_and_reject_backdated_bindings(self):
        for envelope, version in ((s, v) for s in (7, 8, 9) for v in range(s + 1)):
            old = dict(STATE, mode="live", schema_version=version, tasks=[])
            raw = json.dumps(old).encode()
            prior = dict(json.loads(ops.restore_bytes(old, raw)), schema_version=envelope)
            packet = json.dumps(prior).encode()
            restored = ops.snapshot(ops.restore_bytes(ops.snapshot(packet, "live"), packet), "live")
            self.assertEqual((restored["schema_version"], restored["restore_source_schema"]), (ops.CURRENT_SCHEMA, version))
            self.assertNotEqual(restored["restore_review"]["id"], prior["restore_review"]["id"])
            self.assertEqual(restored["restore_review"]["source_sha256"], ops.digest(packet))
        for outer, origin in ((7, 8), (8, 9), (9, 10), (10, 11), (8, -1), (8, None), (8, False)):
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(prior, schema_version=outer, restore_source_schema=origin)).encode(), "live")
        with self.assertRaises(ValueError):
            ops.snapshot(json.dumps(dict(bound_snapshot(), restore_source_schema=7,
                                         restore_review=prior["restore_review"])).encode(), "live")

    def test_review_candidates_survive_offline_restore_until_controller_revocation(self):
        for state in (review_snapshot(), review_snapshot(True), review_history_snapshot()):
            raw = json.dumps(state).encode()
            path = ops.backup(raw, "live")
            restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
            self.assertTrue(restored["paused"])
            self.assertEqual(restored["restore_review"]["source_sha256"], ops.digest(raw))
            self.assertEqual((restored["schema_version"], restored["restore_source_schema"]), (ops.CURRENT_SCHEMA, 9))
            for key in ("tasks", "review_candidates", "history"):
                self.assertEqual(restored.get(key), state.get(key))
            # A newer envelope cannot authorize v9-only fields on v8 data.
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(restored, restore_source_schema=8)).encode(), "live")
            self.assertEqual(path.read_bytes(), raw)
        for value in (False, True):
            entry = {"values": {"workflow": {"pause_review_failure": value}}}
            settings = dict(entry, history=[entry])
            state = dict(STATE, schema_version=9, settings=settings)
            self.assertEqual(ops.snapshot(json.dumps(state).encode(), "demo"), state)

    def test_review_input_measurement_survives_restore(self):
        for queued in (False, True):
            state = dict(review_snapshot(queued), schema_version=10)
            for size in (1, 8192, 262144, 262145):
                state["review_candidates"]["abc"]["review_input_bytes"] = size
                raw = json.dumps(state).encode()
                original = ops.snapshot(raw, "live")
                restored = ops.snapshot(ops.restore_bytes(original, raw), "live")
                self.assertEqual(restored["review_candidates"], state["review_candidates"])
                for invalid in (dict(restored, restore_source_schema=9), dict(state, schema_version=9)):
                    with self.assertRaises(ValueError):
                        ops.snapshot(json.dumps(invalid).encode(), "live")
            for size in (None, True, "1024", 0, -1, 1.5, 262146):
                state["review_candidates"]["abc"]["review_input_bytes"] = size
                with self.assertRaises(ValueError):
                    ops.snapshot(json.dumps(state).encode(), "live")

    def test_review_candidate_count_and_sorted_paths(self):
        state = review_snapshot()
        row = state["review_candidates"]["abc"]
        row["changes"] = {f"src/{i:02}.txt": "text" for i in reversed(range(50))}
        task = dict(state["tasks"][0], files=sorted(row["changes"]))
        for count in (32, 33):
            state["tasks"] = [dict(task, id=f"task-{i}") for i in range(count)]
            state["review_candidates"] = {t["id"]: row for t in state["tasks"]}
            raw = json.dumps(state).encode()
            if count == 32:
                self.assertEqual(ops.snapshot(raw, "live"), state)
            else:
                with self.assertRaisesRegex(ValueError, "candidate registry"):
                    ops.snapshot(raw, "live")

    def test_review_candidate_size_limits_use_utf8_and_serialized_bytes(self):
        for key, text in (("diff", "x" * (256*1024+1)), ("summary", "界"*683),
                          ("patch", "x" * (512 << 10)), ("patch", "&" * 90000)):
            state = review_snapshot()
            if key == "patch":
                state["review_candidates"]["abc"]["changes"]["src/a.txt"] = text
            else:
                state["tasks"][0][key] = text
            with self.subTest(field=key), self.assertRaises(ValueError):
                ops.snapshot(json.dumps(state).encode(), "live")

    def test_invalid_review_authority_fails_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        for index, state in enumerate(invalid_review_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_publication_proofs_match_only_live_approved_journals(self):
        for stage in ("ready", "legacy", "ref", "create", "patch", "awaiting_approval"):
            with self.subTest(stage=stage):
                state = publication_snapshot(stage)
                raw = json.dumps(state).encode()
                self.assertEqual(ops.verify(ops.backup(raw, "live"), "live"), state)
                restored = json.loads(ops.restore_bytes(state, raw))
                self.assertEqual(restored.pop("restore_review")["source_sha256"], ops.digest(raw))
                if stage == "awaiting_approval":
                    rotated = restored["tasks"][0].pop("approval_id")
                    self.assertRegex(rotated, "^[a-f0-9]{64}$")
                    self.assertNotEqual(rotated, state["tasks"][0]["approval_id"])
                    restored["tasks"][0]["approval_id"] = state["tasks"][0]["approval_id"]
                self.assertEqual(restored, dict(state, schema_version=ops.CURRENT_SCHEMA, restore_source_schema=6))
        state = publication_snapshot("ref", correction=True)
        self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
        del state["publication_proofs"]
        for version in range(6):
            for old in (dict(state, schema_version=version), dict(state, schema_version=version, publication_proofs={})):
                self.assertEqual(ops.snapshot(json.dumps(old).encode(), "live"), old)

    def test_invalid_publication_proofs_rejected_before_docker(self):
        d = object.__new__(ops.Deployment)
        d.project = "project"
        d.offline, d.containers = Mock(), Mock()
        for index, state in enumerate(invalid_publication_snapshots()):
            d.mode = state["mode"]
            raw = json.dumps(state).encode()
            d.current = Mock(return_value=raw)
            with self.subTest(index=index):
                for action, args in ((ops.backup, (raw, d.mode)), (d.restore, (self.external_snapshot(raw),)),
                                     (d.upgrade, ()), (d.check_rollback, (raw, {"schema": 6, "backup": "old"}))):
                    with self.assertRaises(ValueError):
                        action(*args)
        d.offline.assert_not_called()
        d.containers.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_terminal_publication_attempts_require_matching_tasks_and_schema_six(self):
        for status in ("closed", "merged"):
            state = terminal_snapshot(status)
            self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
            task, = state["tasks"]
            row, = state["history"]["abc"]
            for change in ({"schema_version": 5}, {"tasks": []}, {"tasks": [dict(task, status="queued")]},
                           {"tasks": [dict(task, pr_number=8)]}, {"history": {"abc": [dict(row, pr_number=True)]}},
                           {"history": {"abc": [dict(row, pr_number=0)]}}):
                with self.subTest(status=status, change=change), self.assertRaises(ValueError):
                    ops.snapshot(json.dumps(dict(state, **change)).encode(), "live")

    def test_proof_restore_pins_and_checks_original_before_writable_mount(self):
        state = publication_snapshot("patch")
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "live")
        d = object.__new__(ops.Deployment)
        d.mode, d.helper = "live", "project-forgepilot"
        d.config_bytes = Mock(return_value=b'{"mode":"live"}')
        d.release = self.path / "rollback.json"
        d.offline = Mock(return_value=["mock"])
        d.read_offline = Mock()
        image = "sha256:" + "1"*64
        with patch.object(ops, "image_id", return_value=image), patch.object(ops, "run") as run, \
                patch.object(ops, "probe", side_effect=ValueError("journal changed")) as probe:
            with self.assertRaisesRegex(ValueError, "journal changed"):
                d.restore(path)
            probe.assert_called_once_with(image, "exec forgepilot -check-state live", raw)
            d.offline.assert_not_called()
            run.assert_not_called()
            probe.side_effect = None
            run.side_effect = lambda *args, data: setattr(d.read_offline, "return_value", data)
            d.restore(path)
            d.offline.assert_called_once_with(writable=True, image=image)
            d.read_offline.assert_called_once_with(image)
            out = run.call_args.kwargs["data"]
            probe.assert_called_with(image, "exec forgepilot -check-restore-review live", out)
            restored = json.loads(out)
            self.assertEqual(restored.pop("restore_review")["source_sha256"], ops.digest(raw))
            self.assertEqual(restored, dict(state, schema_version=ops.CURRENT_SCHEMA, restore_source_schema=6))
            self.assertEqual(run.call_args.args[-3:], ("-check-restore-review", "6", str(ops.CURRENT_SCHEMA)))
            with self.assertRaisesRegex(ValueError, "Schema mismatch"):
                d.check_rollback(raw, {"schema": 5, "backup": str(path)})

    def test_inflight_calls_cannot_be_hidden_in_a_legacy_or_mismatched_snapshot(self):
        state = inflight_snapshot()
        call, = state["inflight_calls"]
        for bad in [dict(state, mode="demo"), dict(state, schema_version=3), dict(state, pending={"abc": {}}),
                    dict(state, inflight_calls=[call, call]), dict(state, inflight_calls={}),
                    *[dict(state, inflight_calls=[dict(call, **change)]) for change in [
                        {"task_id": "orphan"}, {"attempt": 2}, {"repo": "test/other"}, {"slot": ""},
                        {"estimate_usd": True}, {"estimate_usd": 0}, {"fallback": 1}]]]:
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                ops.snapshot(json.dumps(bad).encode(), bad["mode"])

    def test_plan_rejections_preserved_on_backup_and_restore(self):
        for reason in ("binding", "request", "unavailable"):
            state = plan_rejection_snapshot(reason)
            raw = json.dumps(state).encode()
            path = ops.backup(raw, "live")
            self.assertEqual(ops.verify(path, "live"), state)
            restored = ops.snapshot(ops.restore_bytes(state, raw), "live")
            self.assertEqual(restored["goal_plans"], state["goal_plans"])
            self.assertEqual(restored["restore_review"]["interrupted_calls"], 0)
            ops.idle(restored)

    def test_invalid_plan_rejections_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_plan_rejections()):
            d.mode = state["mode"]
            raw = json.dumps(state).encode()
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()

    def test_token_archive_preserved_on_backup_and_restore(self):
        state = token_archive_snapshot()
        row, = state["token_archive"]["rows"]
        limit = 2**53-1
        for archive in ({"rows": [], "incomplete_through": state["day"]},
                        {"rows": [row,
                                  dict(row, kind="planning", calls=3, missing=1,
                                       cache_coverage={"known": 1, "reported": 0}),
                                  dict(row, repo="demo/no-split", read=0, cache_coverage={"known": 1, "reported": 0}),
                                  dict(row, repo="demo/zero", read=0, cache_coverage={"known": 1, "reported": 1}),
                                  dict(row, repo="demo/full", input=limit, output=0, calls=limit,
                                       cache_coverage={"known": limit, "reported": limit})]},
                        {"rows": [row, dict(row, kind="planning", calls=6, missing=1, failed=6, write=2),
                                  dict(row, day="2024-02-29", calls=limit, missing=limit, estimated=limit,
                                       input=0, output=0, read=0, cost_usd=0),
                                  dict(row, repo="demo/Checkout", input=limit-2)],
                         "incomplete_through": "0001-01-01"}):
            state["token_archive"] = archive
            raw = json.dumps(state).encode()
            path = ops.backup(raw, "live")
            self.assertEqual(ops.verify(path, "live"), state)
            restored = ops.snapshot(ops.restore_bytes(state, raw), "live")
            self.assertEqual(restored["token_archive"], archive)
            ops.idle(restored)

    def test_token_archive_row_limit(self):
        state = token_archive_snapshot()
        row, = state["token_archive"]["rows"]
        rows = [dict(row, repo=f"demo/checkout-{i}") for i in range(16384)]
        state["token_archive"]["rows"] = rows
        self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)
        rows.append(row)
        with self.assertRaises(ValueError):
            ops.snapshot(json.dumps(state).encode(), "live")

    def test_invalid_token_archive_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.offline = Mock()
        for index, state in enumerate(invalid_token_archives()):
            d.mode = state["mode"]
            raw = json.dumps(state).encode()
            with self.subTest(index=index), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(index=index), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())
        d.offline.assert_not_called()
        raw = json.dumps(token_archive_snapshot()).encode()
        with self.assertRaises(ValueError):
            ops.snapshot(raw.replace(b"0.005", b"1e-800"), "live")

    def test_wait_for_planning_calls_on_all_supported_live_schemas(self):
        for version in range(3, ops.CURRENT_SCHEMA + 1):
            state = dict(STATE, schema_version=version, mode="live", goal_plans=[{"call": {"status": "running"}}])
            with self.assertRaisesRegex(ValueError, "model calls"):
                ops.idle(ops.snapshot(json.dumps(state).encode(), "live"))
            state["goal_plans"][0]["call"]["status"] = "interrupted"
            ops.idle(ops.snapshot(json.dumps(state).encode(), "live"))

    def test_manifest_and_unknown_nesting(self):
        self.assertIn("rejection", ops.FIELD_SPECS["pilot.planReceipt"])
        self.assertIn("inflight_calls", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("publication_proofs", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("publication_digest", ops.FIELD_SPECS["forge.PublicationProof"])
        self.assertIn("restore_review", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("restore_source_schema", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("pr_bindings", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("review_candidates", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("review_source_attempt", ops.FIELD_SPECS["pilot.Task"])
        self.assertIn("review_source_attempt", ops.FIELD_SPECS["pilot.AttemptRecord"])
        self.assertIn("pause_review_failure", ops.FIELD_SPECS["pilot.Workflow"])
        self.assertIn("goal_context_files", ops.FIELD_SPECS["pilot.Workflow"])
        self.assertIn("goal_context_files", ops.FIELD_SPECS["pilot.CallRecord"])
        self.assertEqual(ops.FIELD_SPECS["pilot.Specialist"]["sources"], ("sources", "[]"))
        self.assertEqual(ops.FIELD_SPECS["pilot.Specialist"]["repositories"], ("repositories", "[]"))
        self.assertEqual(ops.FIELD_SPECS["pilot.Specialist"]["advice_from"], ("advice_from", "[]"))
        self.assertIn("max_new_tasks", ops.FIELD_SPECS["pilot.Schedule"])
        self.assertIn("scan_limit", ops.FIELD_SPECS["pilot.Workflow"])
        self.assertEqual(set(ops.FIELD_SPECS["pilot.PullIdentity"]), {"repo_id", "pr_id"})
        self.assertTrue({"expectedrepoid", "expectedprid"} <= ops.FIELD_SPECS["forge.Publication"].keys())
        self.assertEqual(set(ops.FIELD_SPECS["pilot.RestoreReview"]),
                         {"id", "source_sha256", "restored_at", "webhooks", "interrupted_calls", "spent_usd"})
        self.assertIn("manual_repair", ops.FIELD_SPECS["pilot.Task"])
        self.assertIn("pr_rechecked", ops.FIELD_SPECS["pilot.AttemptRecord"])
        self.assertIn("model_routes", ops.FIELD_SPECS["pilot.fields"])
        self.assertIn("repo_policies", ops.FIELD_SPECS["pilot.fields"])
        for kind in ("agent.Profile", "pilot.OptionalAgent", "pilot.Specialist"):
            self.assertTrue({"rate_limit_retries", "retry_delay_seconds"} <= ops.FIELD_SPECS[kind].keys())
        self.assertIn("rate_limit_retries", ops.FIELD_SPECS["pilot.CallRecord"])
        for bad in ({"history": []}, {"tasks": {}}, {"pending": []}):
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(STATE, **bad)).encode(), "demo")
        deep = []
        for _ in range(130):
            deep = [deep]
        with self.assertRaisesRegex(ValueError, "nesting"):
            ops.snapshot(json.dumps(dict(STATE, extension=deep)).encode(), "demo")

    def test_profile_and_call_retries_survive_backup_and_restoration(self):
        state = retry_snapshot()
        state["goal_plans"] = [retry_plan()]
        for role in ("main", "reviewer", "repair", "planner", "specialists"):
            for history in (False, True):
                options = {"rate_limit_retries": 2, "retry_delay_seconds": 60}
                state["settings"] = retry_settings(role, options, history)
                raw = json.dumps(state).encode()
                path = ops.backup(raw, "live")
                restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
                for key in ("tasks", "history", "settings", "goal_plans"):
                    self.assertEqual(restored[key], state[key])
                self.assertEqual(restored["history"]["abc"][0]["calls"], 1)
        for count, delay in ((0, 0), (1, 0), (2, 1)):
            options = {"rate_limit_retries": count, "retry_delay_seconds": delay}
            state["settings"] = retry_settings("main", options)
            for stage in ("plan", "code", "review"):
                for status in ("ok", "failed"):
                    state["tasks"][0]["agent_calls"][0].update(stage=stage, status=status, rate_limit_retries=count)
                    self.assertEqual(ops.snapshot(json.dumps(state).encode(), "live"), state)

    def test_invalid_model_retries_fail_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        for i, state in enumerate(invalid_retry_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(i=i), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(i=i), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_budget_limits_never_turn_into_unlimited_on_restore(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        for history in (False, True):
            teams = [retry_settings(role, {key: "LIMIT"}, history)
                     for role in ("main", "reviewer", "planner", "repair", "specialists")
                     for key in ("daily_usd", "attempt_usd")]
            for values in ({"daily_usd": "LIMIT"}, {"model_routes": [{"max_attempt_usd": "LIMIT"}]}):
                entry = {"values": values}
                teams.append({"history": [entry]} if history else entry)
            for settings in teams:
                doc = json.dumps(dict(STATE, schema_version=10, settings=settings)).encode()
                for bad in (b"null", b"true", b"1e-900", b"-2E-324", b'"0"'):
                    raw = doc.replace(b'"LIMIT"', bad)
                    with self.subTest(settings=settings, bad=bad), self.assertRaisesRegex(ValueError, "Invalid budget limit"):
                        ops.backup(raw, d.mode)
                    with self.assertRaises(ValueError):
                        d.restore(self.external_snapshot(raw))
                for ok in (b"0", b"0.0e-600", b"5e-324", b"0.04"):
                    raw = doc.replace(b'"LIMIT"', ok)
                    state = ops.snapshot(raw, d.mode)
                    self.assertEqual(state["settings"], json.loads(raw)["settings"])
        self.assertFalse(self.path.exists())

    def test_mounted_budget_checked_before_image_probe(self):
        for config in (b'{"daily_usd":null}', b'{"repositories":[{"daily_usd":1e-900}]}',
                       b'{"agents":{"reviewer":{"attempt_usd":1e-500}}}'):
            with self.assertRaisesRegex(ValueError, "Invalid budget limit"):
                ops.validate_image("invalid", "demo", b"{}", {}, config)

    def check_invalid_model_values(self, raw, message):
        with patch.object(ops, "probe") as probe, patch.object(ops, "target_discards_settings") as changed:
            with self.assertRaisesRegex(ValueError, message):
                ops.validate_image("offline", "demo", RAW, STATE, raw)
            with self.assertRaisesRegex(ValueError, "Invalid original mounted configuration"):
                ops.verify_rollback_config("offline", b'{"mode":"live",' + raw[1:], {})
            probe.assert_not_called()
            changed.assert_not_called()
        with self.assertRaises(ValueError):
            ops.merged_config({}, ops.read_json(raw), "demo")
        for settings in ({"values": "VALUES"}, {"history": [{"values": "VALUES"}]}):
            doc = json.dumps(dict(STATE, schema_version=10, settings=settings)).encode()
            with self.assertRaisesRegex(ValueError, message):
                ops.snapshot(doc.replace(b'"VALUES"', raw), "demo")

    def test_model_prices_reject_invalid_numbers_before_inheritance(self):
        for rate in ("input", "output", "cache_read", "cache_write"):
            field = rate + "_per_million_usd"
            target = {field: "PRICE"}
            policies = list(model_targets(target))
            if rate in ("input", "output"):
                policies.append(target)
            for policy in policies:
                doc = json.dumps(policy).encode()
                for bad in (b"null", b"false", b'"0"', b"[]", b"-1", b"1e-900", b"-2E-324"):
                    with self.subTest(policy=policy, bad=bad):
                        self.check_invalid_model_values(doc.replace(b'"PRICE"', bad), "Invalid model price")

    def test_model_selection_rejects_explicit_null(self):
        for key in ("provider", "model"):
            for values in model_targets({key: None}):
                with self.subTest(values=values):
                    self.check_invalid_model_values(json.dumps(values).encode(), "Null model setting: " + key)
        for key in ("repo", "source", "complexity", "main", "reviewer"):
            values = {"model_routes": [{"main": {"model": "writer"}, key: None}]}
            with self.subTest(key=key):
                self.check_invalid_model_values(json.dumps(values).encode(), "Null model setting: " + key)
        values = retry_settings("specialists", {"when": None})["values"]
        self.check_invalid_model_values(json.dumps(values).encode(), "Null model setting: when")

    def test_model_settings_cannot_be_restored_from_an_external_snapshot(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        for values in (b'{"agents":{"planner":{"fallback":{"cache_write_per_million_usd":1e-400}}}}',
                       b'{"model_routes":[{"repo":null,"reviewer":{"model":"review"}}]}'):
            state = dict(STATE, schema_version=10, settings={"history": [{"values": "VALUES"}]})
            raw = json.dumps(state).encode().replace(b'"VALUES"', values)
            with self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_model_settings_preserve_zero_inheritance_and_legacy_extensions(self):
        target = {"model": "writer", "provider": "", "input_per_million_usd": 0,
                  "output_per_million_usd": 0.1, "cache_read_per_million_usd": "ZERO",
                  "cache_write_per_million_usd": 5e-324}
        values = {"input_per_million_usd": 0, "output_per_million_usd": "ZERO",
                  "agents": {"main": {"fallback": target}, "reviewer": {},
                             "specialists": [{"name": "Check", "stage": "plan", "enabled": False}]},
                  "model_routes": [{"main": target}, {"source": "issue", "reviewer": {"model": "review"}}]}
        config = ops.read_json(json.dumps(values).encode().replace(b'"ZERO"', b"-0.00e-999"))
        merged = ops.read_json(ops.merged_config({}, config, "demo"))
        self.assertEqual(merged, config)
        self.assertNotIn("provider", merged["model_routes"][1]["reviewer"])
        self.assertEqual(merged["model_routes"][0]["main"]["provider"], "")
        self.assertEqual(merged["model_routes"][0]["main"]["cache_write_per_million_usd"], 5e-324)
        extension = {"model": None, "provider": None, "when": None, "input_per_million_usd": None}
        history = {"values": {"cache_read_per_million_usd": None, "old": extension,
                              "agents": {"main": {"when": None}}}}
        state = dict(STATE, settings={"values": config, "history": [history]},
                     tasks=[dict(STATE["tasks"][0], agent_calls=[extension])])
        raw = json.dumps(state).encode()
        self.assertEqual(ops.snapshot(ops.restore_bytes(ops.snapshot(raw, "demo")), "demo"), state)

    def test_specialist_sources_survive_backup_and_restore(self):
        sources = ["manual", "goal", "issue", "ci", "todo", "fixme", "missing_doc", "duplicate", "missing_test"]
        for history in (False, True):
            for selected in (["ci"], ["missing_doc", "issue"], sources):
                settings = retry_settings("specialists", {"sources": selected}, history)
                state = dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])
                raw = json.dumps(state).encode()
                path = ops.backup(raw, "live")
                restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
                self.assertEqual(restored["settings"], settings)
                restored["restore_source_schema"] = 9
                with self.assertRaisesRegex(ValueError, "Invalid specialist task sources"):
                    ops.snapshot(json.dumps(restored).encode(), "live")

    def test_invalid_specialist_sources_never_enter_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        invalid = (None, [], 0, False, "issue", {}, [None], [[]], [{}], [True], ["unknown"], ["Issue"],
                   ["issue "], ["ci", "ci"], ["issue", "goal", "issue"])
        for history in (False, True):
            for schema, options in [(10, {"sources": bad}) for bad in invalid] + [
                    (9, {"sources": ["issue"]}), (10, {"Sources": ["ci"]})]:
                settings = retry_settings("specialists", options, history)
                raw = json.dumps(dict(STATE, schema_version=schema, settings=settings)).encode()
                with self.subTest(history=history, options=options), self.assertRaises(ValueError):
                    ops.backup(raw, "demo")
                with self.subTest(history=history, options=options), self.assertRaises(ValueError):
                    d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_specialist_repositories_survive_backup_and_restore(self):
        # History must stay portable even if all its repositories are retired.
        for history in (False, True):
            for selected in (["Demo/Checkout"], [f"Old-Org/Repo_{i}.git" for i in range(256)]):
                options = {"stage": "plan" if history else "review", "repositories": selected}
                settings = retry_settings("specialists", options, history)
                state = dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])
                raw = json.dumps(state).encode()
                path = ops.backup(raw, "live")
                restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
                self.assertEqual(restored["settings"], settings)
                restored["restore_source_schema"] = 9
                with self.assertRaisesRegex(ValueError, "Invalid specialist repositories"):
                    ops.snapshot(json.dumps(restored).encode(), "live")

    def test_invalid_specialist_repositories_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        invalid = (None, 0, False, "org/app", [], {}, [None], [[]], [{}], [True], [""], ["org"],
                   ["org/app "], ["org/app/extra"], ["org/."], ["org/.."], ["org/app", "org/app"],
                   ["org/app", "Org/App"], [f"org/app-{i}" for i in range(257)])
        scope = {"repositories": ["org/app"]}
        for history in (False, True):
            cases = [(10, retry_settings("specialists", {"repositories": bad}, history)) for bad in invalid]
            cases += [(9, retry_settings("specialists", scope, history)),
                      (10, retry_settings("specialists", {"Repositories": ["org/app"]}, history)),
                      (10, retry_settings("main", {"Repositories": ["org/app"]}, history)),
                      (10, retry_settings("specialists", dict(scope, stage="code"), history))]
            for values in model_targets(scope):
                if next(ops.specialist_profiles(values), {}).get("repositories"):
                    continue
                entry = {"values": values}
                cases.append((10, {"history": [entry]} if history else entry))
            for schema, settings in cases:
                raw = json.dumps(dict(STATE, schema_version=schema, settings=settings)).encode()
                with self.subTest(schema=schema, settings=settings), self.assertRaises(ValueError):
                    ops.backup(raw, "demo")
                with self.subTest(schema=schema, settings=settings), self.assertRaises(ValueError):
                    d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_specialist_advice_preserves_empty_and_selected_lists(self):
        for history in (False, True):
            for stage in ("plan", "review"):
                for names in ([], ["分析", "规划"]):
                    settings = advice_settings(names, history, stage)
                    state = dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])
                    raw = json.dumps(state).encode()
                    path = ops.backup(raw, "live")
                    restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
                    self.assertEqual(restored["settings"], settings)
                    restored["restore_source_schema"] = 9
                    with self.assertRaisesRegex(ValueError, "Invalid specialist advice"):
                        ops.snapshot(json.dumps(restored).encode(), "live")

    def test_invalid_specialist_advice_rejected_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        d.mode = "demo"
        invalid = (None, 0, False, "规划", {}, [None], [[]], [{}], [True], [""], ["  "], [" 规划"], ["规划 "],
                   ["a\nb"], ["a\x7fb"], ["a\x80b"], ["分"*22], ["分析", "规划", "分析"], list("abcdefgh"))
        for history in (False, True):
            cases = [(10, advice_settings(bad, history)) for bad in invalid]
            cases += [(9, advice_settings([], history)), (10, advice_settings([], history, "code")),
                      (10, retry_settings("specialists", {"Advice_From": []}, history)),
                      (10, retry_settings("planner", {"Advice_From": []}, history)),
                      (10, retry_settings("specialists", {"fallback": {"advice_from": []}}, history))]
            cases += [(10, retry_settings(key, {"advice_from": []}, history))
                      for key in ("main", "reviewer", "planner", "repair")]
            for schema, settings in cases:
                raw = json.dumps(dict(STATE, schema_version=schema, settings=settings)).encode()
                with self.subTest(schema=schema, settings=settings), self.assertRaises(ValueError):
                    ops.backup(raw, "demo")
                with self.subTest(schema=schema, settings=settings), self.assertRaises(ValueError):
                    d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_goal_context_backup_preserves_workflow_call_and_plan_counts(self):
        state = goal_context_snapshot()
        state["goal_plans"] = [context_plan(0)]
        call, = state["tasks"][1]["agent_calls"]
        for history in (False, True):
            for stage in ("code", "plan"):
                for fallback in (False, True):
                    for count in (0, 1, 8):
                        state["settings"] = context_settings(count, history)
                        call.update(goal_context_files=count, stage=stage, status="ok" if fallback else "failed",
                                    fallback=fallback)
                        raw = json.dumps(state).encode()
                        path = ops.backup(raw, "live")
                        restored = ops.snapshot(ops.restore_bytes(ops.verify(path, "live"), raw), "live")
                        for key in ("tasks", "goals", "settings", "goal_plans"):
                            self.assertEqual(restored[key], state[key])
                        self.assertEqual(len(list(ops.goal_context_records(restored))), 3)

    def test_invalid_goal_context_fails_before_backup_or_restore(self):
        d = object.__new__(ops.Deployment)
        for i, state in enumerate(invalid_goal_context_snapshots()):
            raw = json.dumps(state).encode()
            d.mode = state["mode"]
            with self.subTest(i=i), self.assertRaises(ValueError):
                ops.backup(raw, d.mode)
            with self.subTest(i=i), self.assertRaises(ValueError):
                d.restore(self.external_snapshot(raw))
        self.assertFalse(self.path.exists())

    def test_legacy_calls_allow_zero_without_enabling_goal_context(self):
        for mode in ("demo", "live"):
            state = dict(retry_snapshot(), mode=mode)
            call, = state["tasks"][0]["agent_calls"]
            del call["rate_limit_retries"]
            call["goal_context_files"] = 0
            self.assertEqual(ops.snapshot(json.dumps(state).encode(), mode), state)
            self.assertTrue(any(ops.goal_context_records(state)))

    def test_goal_context_uses_original_restore_schema(self):
        for state in (goal_context_snapshot(), dict(STATE, mode="live", schema_version=9, tasks=[],
                                                   settings=context_settings(0, history=True))):
            wrapped = json.loads(ops.restore_bytes(state, json.dumps(state).encode()))
            wrapped["restore_source_schema"] = 8
            with self.assertRaisesRegex(ValueError, "goal context"):
                ops.snapshot(json.dumps(wrapped).encode(), "live")

    def test_policy_backup_preserves_clears_and_historical_references(self):
        state = account_snapshot()
        state["settings"] = {"values": {"repo_policies": []},
                             "history": [{"values": {"repo_policies": [REPO_POLICY]}}]}
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "demo")
        self.assertEqual(raw, path.read_bytes())
        restored = json.loads(ops.restore_bytes(ops.verify(path, "demo")))
        self.assertEqual(restored["settings"], state["settings"])
        self.assertEqual(restored["access"], {"tokens": [], "audit": state["access"]["audit"]})
        rows = [dict(REPO_POLICY, repo="example/repo-" + str(i), max_files=0, max_lines=0,
                     test_timeout_seconds=0, code_prompt_template="", review_prompt_template="") for i in range(256)]
        ops.check_repo_policies(rows)
        with self.assertRaises(ValueError):
            ops.check_repo_policies([*rows, REPO_POLICY])

    def test_unexplained_ci_workflow_and_history_validate_strict_booleans(self):
        for flag in (False, True, None, 1, 0, "true", [], {}):
            policy = {"manual_unexplained_ci": flag}
            for values in ({"workflow": policy}, {"repo_policies": [dict(REPO_POLICY, **policy)]}):
                for settings in ({"values": values}, {"history": [{"values": values}]}):
                    state = dict(STATE, schema_version=ops.CURRENT_SCHEMA, settings=settings)
                    raw = json.dumps(state).encode()
                    with self.subTest(settings=settings):
                        if type(flag) is bool:
                            self.assertEqual(ops.snapshot(raw, "demo"), state)
                            self.assertEqual(json.loads(ops.restore_bytes(state))["settings"], settings)
                        else:
                            with self.assertRaises(ValueError):
                                ops.backup(raw, "demo")

    def test_malformed_policies_fail_offline_before_backup_or_restore(self):
        invalid = [None, {}, [None], [{}], [REPO_POLICY, REPO_POLICY], [dict(REPO_POLICY, unknown=True)]]
        invalid.extend([dict(REPO_POLICY, **bad)] for bad in (
            {"repo": "not-a-repository"}, {"repo": "demo/.."}, {"max_files": True}, {"max_files": 51},
            {"max_lines": 5001}, {"max_lines": -1}, {"test_timeout_seconds": 901}, {"test_timeout_seconds": 1.5},
            {"require_approval": 1}, {"manual_ci": None}, {"manual_review": "true"}, {"manual_conflict": 0},
            {"code_prompt_template": None}, {"review_prompt_template": "not valid!"}))
        d = object.__new__(ops.Deployment)
        d.mode, d.offline = "demo", Mock()
        for rows in invalid:
            values = {"repo_policies": rows}
            for settings in ({"values": values}, {"history": [{"values": values}]}):
                raw = json.dumps(dict(STATE, schema_version=5, settings=settings)).encode()
                with self.subTest(settings=settings):
                    with self.assertRaises(ValueError):
                        ops.backup(raw, "demo")
                    with self.assertRaises(ValueError):
                        d.restore(self.external_snapshot(raw))
        d.offline.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_restore_cannot_revive_pre_revocation_tokens(self):
        access = {"tokens": [{"id": "old", "digest": "sensitive"}], "audit": [{"action": "token.create"}]}
        inbox = {"old": {"muted": ["budget"]}, "root": {"muted": ["pr_open"]}}
        source = dict(STATE, access=access, inbox=inbox, inbox_paused_at="2025-01-01T00:00:00Z")
        path = ops.backup(json.dumps(source).encode(), "demo")
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        deployment.release = self.path / "rollback.json"
        deployment.offline = Mock(return_value=["mock"])
        deployment.read_offline = Mock()
        with patch.object(ops, "run") as run:
            run.side_effect = lambda *args, data: setattr(deployment.read_offline, "return_value", data)
            deployment.restore(path)
            restored = json.loads(run.call_args.kwargs["data"])
            self.assertEqual(restored["access"], {"tokens": [], "audit": access["audit"]})
            self.assertEqual(restored["inbox"], {"root": inbox["root"]})
            self.assertNotIn("inbox_paused_at", restored)
            self.assertEqual(ops.verify(path, "demo"), source)
            for invalid in [{"Inbox": inbox}, {"acceſſ": access}, {"inbox": []}]:
                raw = json.dumps(dict(STATE, **invalid)).encode()
                with self.assertRaises(ValueError):
                    ops.backup(raw, "demo")
                malformed = self.external_snapshot(raw)
                with self.assertRaises(ValueError):
                    deployment.restore(malformed)
            self.assertEqual(run.call_count, 1)

    def test_unsafe_rollback(self):
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        release = {"schema": 1, "backup": "before.json"}
        deployment.check_rollback(RAW, release)
        for change in [{"schema_version": 0}, {"paused": False},
                       {"tasks": [{"id": "x", "status": "publishing"}]}]:
            with self.subTest(change=change), self.assertRaises(ValueError):
                deployment.check_rollback(json.dumps(dict(STATE, **change)).encode(), release)
        for bad_id in ["", "changes:latest", "sha256:invalid"]:
            with self.assertRaises(ValueError):
                ops.rollback_tag(bad_id)

    def test_failed_build_never_stops_running_service(self):
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
        deployment.project = "project"
        deployment.compose = ["docker", "compose"]
        deployment.current = Mock(return_value=RAW)
        deployment.containers = Mock(return_value={"forgepilot": "container"})
        deployment.start = Mock()
        with patch.object(ops, "output", return_value=b"sha256:" + b"1"*64), \
                patch.object(ops, "run", side_effect=[None, RuntimeError("build")]) as run:
            with self.assertRaisesRegex(RuntimeError, "build"):
                deployment.upgrade()
            self.assertEqual(run.call_args.args[-1], "build")
        deployment.start.assert_not_called()


class Compatibility(unittest.TestCase):
    """Run the full image-switch logic with fake Docker and a real backup directory."""
    def setUp(self):
        env = patch.dict(os.environ)
        env.start()
        self.addCleanup(env.stop)
        os.environ.pop("FORGEPILOT_ROLLBACK_VOLUME", None)
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "backups"
        self.fake("BACKUPS", self.path)
        self.old = "sha256:" + "1" * 64
        self.new = "sha256:" + "2" * 64
        self.labels = {}
        self.label_reads = []
        self.running = self.old
        self.stopped = b""
        self.previous_hash = "a" * 64
        self.next_hash = "b" * 64
        self.original = dict(STATE, schema_version=4, access={"tokens": [{"scope": "all"}]},
                             settings={"base": "original", "values": {"workers": 2},
                                       "history": [{"values": {"daily_tasks": 3}}]})
        self.raw = json.dumps(self.original).encode()
        d = self.d = object.__new__(ops.Deployment)
        d.mode, d.secrets, d.helper = "demo", False, "project-forgepilot"
        d.project, d.volume = "project", "project_data"
        self.composed = {"name": d.project, "services": {"forgepilot": {"volumes": [DATA_MOUNT]}},
                         "volumes": {"data": {"name": d.volume}}}
        d.compose = ["docker", "compose"]
        d.release = self.path / "rollback-project-demo.json"
        d.containers = Mock(return_value={"forgepilot": "container"})
        d.current = Mock(return_value=self.raw)
        d.read_offline = Mock(return_value=self.raw)
        d.start = Mock()
        self.run = self.fake("run", Mock())
        self.fake("output", self.output)
        self.probe = self.fake("probe", Mock(side_effect=self.inspect))

    def fake(self, attr, value):
        patcher = patch.object(ops, attr, value)
        patcher.start()
        self.addCleanup(patcher.stop)
        return value

    def output(self, *args, stderr=None):
        if args[:-1] == ("docker", "image", "inspect", "-f", ops.RELEASE_FORMAT):
            image = args[-1]
            self.assertRegex(image, r"^sha256:[0-9a-f]{64}$")
            self.assertEqual(stderr, ops.subprocess.PIPE)
            self.label_reads.append(image)
            return json.dumps({"id": image, **self.labels.get(image, {})}).encode()
        if args[-3:] == ("config", "--format", "json"):
            self.assertEqual(stderr, ops.subprocess.PIPE)
            self.assertEqual(args[:-3], tuple(self.d.compose))
            return json.dumps(self.composed).encode()
        if args[-3:-1] == ("ps", "-q") and args[-1] in ops.SERVICES[self.d.mode]:
            return self.d.containers.return_value[args[-1]].encode() if self.running else b""
        if args[-4:] == ("ps", "--all", "-q", "forgepilot"):
            return self.stopped
        if args[-1] == "container":
            return self.running.encode()
        if args[-1] == self.d.helper:
            return self.new.encode()
        if args[-1] == ops.rollback_tag(self.old):
            return self.old.encode()
        self.fail("unexpected docker operation")

    def inspect(self, image, command, data=None):
        if command.startswith("sha256sum"):
            return (self.next_hash if image == self.new else self.previous_hash).encode()
        self.assertIn("forgepilot -check", command)
        self.assertTrue(data)
        return b""

    def upgrade(self):
        original = self.d.containers.return_value
        self.prepared_fixture()
        self.d.upgrade()
        self.d.containers.return_value = original
        self.running = self.new
        self.d.start.reset_mock()
        self.run.reset_mock()
        self.probe.reset_mock()
        return self.d.read_release()

    def change(self, **fields):
        raw = json.dumps(dict(self.original, **fields)).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw

    def volume_fixture(self, mode):
        if mode == "live":
            self.live_candidates()
        d = self.d
        del d.current  # Exercise the real online read, including its mount check.
        self.mounted = d.volume
        volumes = {name: json.dumps(schedule_snapshot(mode, max_new_tasks=n)).encode()
                   for n, name in enumerate((d.volume, "other_data"), 1)}
        for raw in volumes.values():
            ops.idle(ops.snapshot(raw, mode))
        self.assertNotEqual(volumes[d.volume], volumes["other_data"])
        inspect = ops.output

        def docker(*args, stderr=None):
            if ".Mounts" in args[-2]:
                self.assertEqual(args[-1], "container")
                return f"volume {self.mounted} true".encode()
            if args[-2:] == ("read", f"{ops.DATA}/{mode}.json"):
                self.assertEqual(args[:-2], ("docker", "exec", "container", "/bin/sh", "-ec", ops.READ_STATE))
                return volumes[self.mounted]
            return inspect(*args, stderr=stderr)

        self.fake("output", docker)
        d.read_offline.side_effect = lambda image: volumes[d.volume]
        return volumes

    def assert_rollback_start(self, *, offline=False):
        d = self.d
        command = [*d.compose, "-f", "-"]
        calls = [] if offline else [call(*d.compose, "stop")]
        data = self.run.call_args.kwargs["data"]
        services = {name: {"image": ops.rollback_tag(image)} for name, image in d.read_release()["images"].items()}
        self.assertEqual(json.loads(data), {"services": services})
        calls.append(call(*command, "create", "--no-build", "--pull", "never", "--force-recreate", data=data))
        self.assertEqual(self.run.call_args_list, calls)
        d.start.assert_called_once_with(command, data=data, recreate=False)

    def check_online_volume(self, mode):
        d = self.d
        volumes = self.volume_fixture(mode)
        release = self.upgrade()
        self.assertEqual(Path(release["backup"]).read_bytes(), volumes[d.volume])
        before = {p: p.read_bytes() for p in self.path.iterdir()}
        d.read_offline.reset_mock()
        self.mounted = "other_data"
        for action in (d.current, d.upgrade, d.rollback):
            with self.subTest(action=action.__name__):
                with self.assertRaisesRegex(ValueError, "Unexpected data volume"):
                    action()
                self.run.assert_not_called()  # No tags, build, stop or write.
                d.read_offline.assert_not_called()
                d.start.assert_not_called()
                self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, before)
        self.mounted = d.volume
        d.rollback()
        self.assert_rollback_start()

    def test_demo_online_operations_check_volume_before_stop(self):
        self.check_online_volume("demo")

    def test_live_online_operations_check_volume_before_stop(self):
        self.check_online_volume("live")

    def test_live_upgrade_rechecks_volume_after_preflight(self):
        self.volume_fixture("live")

        def change(*args):
            if "-doctor" in args and "runner" in args:
                self.mounted = "other_data"

        self.run.side_effect = change
        with self.assertRaisesRegex(ValueError, "Unexpected data volume"):
            self.d.upgrade()
        self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
        self.d.read_offline.assert_not_called()
        self.d.start.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_compose_volume_drift_blocks_normal_and_prebuilt_upgrades(self):
        self.prebuilt_fixture()
        d = self.d
        for phase in ("doctor", "stop"):
            for prebuilt in (False, True):
                self.run.reset_mock()
                self.composed["volumes"]["data"]["name"] = d.volume

                def switch(*args, **kw):
                    if (phase == "doctor" and "-doctor" in args) or (phase == "stop" and args[-1] == "stop"):
                        self.composed["volumes"]["data"]["name"] = "other_data"

                self.run.side_effect = switch
                with self.subTest(phase=phase, prebuilt=prebuilt), self.assertRaisesRegex(ValueError, "volume changed"):
                    d.upgrade(prebuilt=prebuilt)
                self.assertEqual(any(c.args[-1] == "stop" for c in self.run.call_args_list), phase == "stop")
                self.assertFalse(any("create" in c.args for c in self.run.call_args_list))
                d.start.assert_not_called()
                if phase == "doctor":
                    self.assertFalse(self.path.exists())
                else:
                    self.assertEqual(d.read_release()["volume"], d.volume)

    def test_rollback_rechecks_compose_project_and_volume_before_stop_and_start(self):
        self.volume_fixture("demo")
        self.upgrade()
        d = self.d
        self.composed["name"] = "other_project"
        with self.assertRaisesRegex(ValueError, "project or data volume changed"):
            d.rollback()
        self.run.assert_not_called()
        self.composed["name"] = d.project

        def switch(*args):
            if args[-1] == "stop":
                self.composed["volumes"]["data"]["name"] = "other_data"

        self.run.side_effect = switch
        with self.assertRaisesRegex(ValueError, "volume changed"):
            d.rollback()
        self.run.assert_called_once_with(*d.compose, "stop")
        self.running = None
        with self.assertRaisesRegex(ValueError, "volume changed"):
            d.rollback()
        d.start.assert_not_called()

    def test_stopped_rollback_checks_recorded_volume_and_accepts_older_metadata(self):
        self.volume_fixture("live")
        d = self.d
        release = self.upgrade()
        self.running = None
        d.read_offline.reset_mock()
        d.containers.reset_mock()
        d.volume = "other_data"
        with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME=d.volume), \
                self.assertRaisesRegex(ValueError, "Rollback data volume changed"):
            d.rollback()
        d.read_offline.assert_not_called()
        d.start.assert_not_called()
        d.volume = release.pop("volume")
        self.assertEqual(d.volume, "project_data")
        d.rollback()
        self.assert_rollback_start(offline=True)
        d.start.reset_mock()
        self.run.reset_mock()
        d.release.write_text(json.dumps(release))
        d.rollback()
        self.assert_rollback_start(offline=True)
        self.assertEqual(d.containers.call_args_list, [call(created=True), call()] * 2)

    def test_older_rollback_record_checks_any_stopped_controller(self):
        self.volume_fixture("live")
        d = self.d
        release = self.upgrade()
        release.pop("volume")
        d.release.write_text(json.dumps(release))
        self.running = None
        d.read_offline.reset_mock()
        before = {p: p.read_bytes() for p in self.path.iterdir()}
        self.stopped = b"container\nsecond"
        with self.assertRaisesRegex(ValueError, "at most one"):
            d.rollback()
        self.stopped = b"container\n"
        self.mounted = "other_data"
        with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME=d.volume), \
                self.assertRaisesRegex(ValueError, "Unexpected data volume"):
            d.rollback()
        d.read_offline.assert_not_called()
        d.start.assert_not_called()
        self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, before)
        self.mounted = d.volume
        d.rollback()
        self.assert_rollback_start(offline=True)

    def test_old_offline_rollback_requires_volume_confirmation_only_for_unproven_data(self):
        d = self.d
        release = self.upgrade()
        release.pop("volume")
        d.release.write_text(json.dumps(release))
        self.running = None
        for bad in ("", "other_data", d.volume+" "):
            with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME=bad), \
                    self.assertRaisesRegex(ValueError, "FORGEPILOT_ROLLBACK_VOLUME"):
                d.rollback()  # A wrong explicit choice fails even with an exact backup.
        for raw in (self.raw, ops.restore_bytes(self.original)):
            d.read_offline.return_value = raw
            d.rollback()
            d.start.assert_called_once()
            d.start.reset_mock()
        self.change(spent_usd=1)
        with self.assertRaisesRegex(ValueError, "FORGEPILOT_ROLLBACK_VOLUME"):
            d.rollback()
        d.start.assert_not_called()
        with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME=d.volume):
            d.rollback()
            d.start.assert_called_once()
            d.start.reset_mock()
            self.change(paused=False)
            with self.assertRaisesRegex(ValueError, "Pause scheduling"):
                d.rollback()
            d.start.assert_not_called()

    def test_guarded_restore_requires_the_entire_checkpoint_except_fresh_nonces(self):
        before = dict(publication_snapshot("awaiting_approval"), schema_version=10)
        original = json.dumps(before).encode()
        raw = ops.restore_bytes(before, original)
        restored = ops.snapshot(raw, "live")
        self.assertTrue(ops.matches_checkpoint(raw, restored, original, before))
        for invalid in (dict(restored, spent_usd=1),
                        dict(restored, restore_review=dict(restored["restore_review"], interrupted_calls=1)),
                        dict(restored, restore_review=dict(restored["restore_review"], source_sha256="1"*64)),
                        dict(restored, tasks=[dict(restored["tasks"][0], approval_id="review")])):
            raw = (json.dumps(invalid, ensure_ascii=False)+"\n").encode()
            self.assertFalse(ops.matches_checkpoint(raw, ops.snapshot(raw, "live"), original, before))

    def test_old_legacy_restore_checks_current_data_before_writable_mount(self):
        path, _ = self.live_checkpoint(schedule_snapshot(version=9))
        d = self.d
        d.read_offline.return_value = json.dumps(schedule_snapshot(max_new_tasks=1)).encode()
        with self.assertRaisesRegex(ValueError, "FORGEPILOT_ROLLBACK_VOLUME"):
            d.restore(path, legacy=True)
        d.read_offline.assert_called_once_with(self.old)
        d.read_offline.side_effect = ops.subprocess.CalledProcessError(1, "mock")
        with self.assertRaisesRegex(ValueError, "FORGEPILOT_ROLLBACK_VOLUME"):
            d.restore(path, legacy=True)
        d.read_offline.side_effect = None
        with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME="other_data"), \
                self.assertRaisesRegex(ValueError, "FORGEPILOT_ROLLBACK_VOLUME"):
            d.restore(path, legacy=True)
        d.offline.assert_not_called()
        self.run.assert_not_called()
        with patch.dict(os.environ, FORGEPILOT_ROLLBACK_VOLUME=d.volume):
            d.restore(path, legacy=True)
        d.offline.assert_called_once_with(writable=True, image=self.old)

    def test_live_mounted_subpaths_and_nested_overlays_are_rejected_before_writes(self):
        self.live_candidates()
        d = self.d
        valid = b'volume project_data true\n"/tmp"\n"/etc/forgepilot/config.json"\n'
        for extra in (b"", b"{}\n", b'{"NoCopy":true}\n', b'{"Subpath":""}\n',
                      b'"/var/lib/forgepilot-other/config.json"\n'):
            with patch.object(ops, "output", return_value=valid+extra) as inspect:
                d.require_data_volume("controller")
                inspect.assert_called_once()
                self.assertEqual(inspect.call_args.kwargs["stderr"], ops.subprocess.PIPE)
                fields = inspect.call_args.args[-2]
                self.assertIn(".HostConfig.Mounts", fields)
                self.assertIn(".VolumeOptions", fields)
                self.assertIn(".HostConfig.Tmpfs", fields)
                self.assertNotIn(".Source", fields)
        del d.current
        for invalid in (valid + b'{"Subpath":"private-path"}\n', valid + b'"/var/lib/forgepilot/live.json"\n',
                        valid + b'"/var/lib/./forgepilot/private-path"\n', valid + b'private-path\n',
                        valid * 2, b"volume project_data false", b"bind  true"):
            with self.subTest(data=invalid), patch.object(ops, "output", return_value=invalid) as inspect:
                with self.assertRaisesRegex(ValueError, "Unexpected data volume") as err:
                    d.upgrade()
                self.assertNotIn("private-path", str(err.exception))
                inspect.assert_called_once()
        self.run.assert_not_called()
        d.start.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_legacy_restore_requires_the_original_upgrade_volume(self):
        path, release = self.live_checkpoint(schedule_snapshot(version=9))
        d = self.d
        d.release.write_text(json.dumps(dict(release, volume="other_data")))
        with self.assertRaisesRegex(ValueError, "Rollback data volume changed"):
            d.restore(path, legacy=True)
        d.offline.assert_not_called()
        self.run.assert_not_called()
        # Ordinary guarded restores remain portable to a different volume.
        d.restore(path)
        d.offline.assert_called_once_with(writable=True, image=self.new)

    def test_schedule_limit_blocks_rollback_to_schema_nine_before_stop(self):
        self.original = schedule_snapshot("demo", 9)
        self.change()
        release = self.upgrade()
        self.assertEqual(release["schema"], 9)
        self.assertEqual(ops.verify(Path(release["backup"]), "demo"), self.original)
        self.change(schema_version=10, schedules=schedule_snapshot("demo", max_new_tasks=1)["schedules"])
        with self.assertRaisesRegex(ValueError, "Schema mismatch"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_demo_schedule_limit_probes_target_before_writable_mount(self):
        state = schedule_snapshot("demo", max_new_tasks=1)
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "demo")
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = ValueError("unsupported schema")
        with self.assertRaisesRegex(ValueError, "unsupported schema"):
            self.d.restore(path)
        self.probe.assert_called_once_with(self.d.helper, "exec forgepilot -check-state demo", raw)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()

    def reject_schedule_counts(self, image, command, data=None):
        # 1.105.0 accepts this state in its generic check, but drops the
        # marker at startup and cannot pass the dedicated capability check.
        if "-check-schedule-counts" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_schedule_counts_restore_checks_before_writable_mount(self):
        self.live_mounts()
        self.d.offline = Mock(return_value=["mock"])
        for mode in ("demo", "live"):
            state = schedule_snapshot(mode, last_status="running", last_added=0, last_added_known=True)
            raw = json.dumps(state).encode()
            path = ops.backup(raw, mode)
            self.d.mode = mode
            self.d.config_bytes = Mock(return_value=json.dumps({"mode": mode}).encode())
            self.probe.side_effect = self.reject_schedule_counts
            with self.assertRaisesRegex(ValueError, "schedule count support"):
                self.d.restore(path)
            self.probe.assert_called_with(self.new, "exec forgepilot -check-schedule-counts " + mode, raw)
            self.run.assert_not_called()
            self.d.offline.assert_not_called()
            self.probe.side_effect = self.inspect
            self.run.side_effect = lambda *args, data: setattr(self.d.read_offline, "return_value", data)
            self.d.restore(path)
            self.assertEqual(ops.snapshot(self.d.read_offline.return_value, mode)["schedules"], state["schedules"])
            self.run.reset_mock()
            self.d.offline.reset_mock()

    def test_schedule_counts_upgrade_checks_before_and_after_stop(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_schedule_counts
        original = self.d.current.return_value
        state = schedule_snapshot(last_status="interrupted", last_added_known=True)
        raw = json.dumps(state).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "schedule count support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-schedule-counts live", raw)
        self.assertFalse(any("stop" in c.args for c in self.run.call_args_list))
        self.d.read_offline.assert_not_called()
        self.d.current.return_value = original
        with self.assertRaisesRegex(ValueError, "schedule count support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-schedule-counts live", raw)
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_schedule_counts_rollback_checks_before_and_after_stop(self):
        state = schedule_snapshot(last_status="interrupted", last_added=0)
        path, release = self.live_checkpoint(state)
        original = path.read_bytes()
        self.running = self.new
        self.probe.side_effect = self.reject_schedule_counts
        # An unmarked older run can precede a new, known count.
        state["schedules"].append(dict(state["schedules"][0], id="2"*16, base="stable", last_added_known=True))
        raw = json.dumps(state).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "schedule count support"):
            self.d.rollback()
        target = ops.rollback_tag(self.old)
        self.probe.assert_called_with(target, "exec forgepilot -check-schedule-counts live", raw)
        self.run.assert_not_called()
        self.d.read_offline.assert_not_called()
        self.d.current.return_value = original
        with self.assertRaisesRegex(ValueError, "schedule count support"):
            self.d.rollback()
        self.probe.assert_called_with(target, "exec forgepilot -check-schedule-counts live", raw)
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.read_release(), release)
        self.assertEqual(path.read_bytes(), original)
        self.probe.reset_mock()
        self.d.read_offline.return_value = original
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-schedule-counts" in c.args[1] for c in self.probe.call_args_list))

    def test_older_config_decoder_cannot_silently_clear_scan_limit(self):
        for bad in (None, False, True, 3.0, "4", -1, 10001):
            base = json.dumps({"mode": "demo", "workflow": {"scan_limit": bad}}).encode()
            with self.subTest(limit=bad), self.assertRaisesRegex(ValueError, "workflow scan limit"):
                ops.validate_image(self.old, "demo", RAW, STATE, base)
        self.probe.assert_not_called()
        for limit in (0, 1, 10000):
            base = json.dumps({"mode": "demo", "workflow": {"scan_limit": limit}}).encode()
            ops.validate_image(self.old, "demo", RAW, STATE, base)
            self.assertEqual(self.probe.call_args.args[2], base)

    def test_same_schema_rollback_keeps_a_lower_cap_but_cannot_use_legacy_restore(self):
        path, _ = self.live_checkpoint(schedule_snapshot(max_new_tasks=10))
        with self.assertRaisesRegex(ValueError, "Legacy restore"):
            self.d.restore(path, legacy=True)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.running = self.new
        current = json.dumps(schedule_snapshot(max_new_tasks=1)).encode()
        self.d.current.return_value = self.d.read_offline.return_value = current
        self.d.rollback()
        self.d.start.assert_called_once()
        checks = [c.args[2] for c in self.probe.call_args_list if "-check-state" in c.args[1]]
        self.assertEqual(checks, [current, current])

    def test_running_schedule_blocks_upgrade_and_rollback_but_not_offline_recovery(self):
        for version in (9, 10):
            fields = {"max_new_tasks": 2} if version == 10 else {}
            state = schedule_snapshot(version=version, last_status="running", last_added=0, **fields)
            path, release = self.live_checkpoint(state)
            self.d.current.return_value = path.read_bytes()
            self.run.reset_mock()
            with self.assertRaisesRegex(ValueError, "scheduled scans"):
                self.d.upgrade()
            with self.assertRaisesRegex(ValueError, "scheduled scans"):
                self.d.rollback()
            self.run.assert_not_called()
            self.d.start.assert_not_called()
            # Startup handles the interrupted claim. Restore must preserve its
            # minute to avoid a duplicate run and keep scheduling paused.
            self.d.restore(path)
            restored = ops.snapshot(self.d.read_offline.return_value, "live")
            self.assertTrue(restored["paused"])
            self.assertEqual(restored["restore_review"]["source_sha256"], release["backup_sha256"])
            self.assertEqual(restored["schedules"], state["schedules"])
            restored["schedules"][0]["last_status"] = "interrupted"
            ops.idle(restored)

    def test_different_binaries_can_keep_new_tasks_and_billing(self):
        release = self.upgrade()
        self.assertEqual(release["backup_sha256"], ops.digest(self.raw))
        self.assertEqual(release["controller_sha256"], self.previous_hash)
        self.assertEqual(release["config_sha256"], ops.digest(self.d.config_bytes()))
        self.change(tasks=[*STATE["tasks"], {"id": "new", "status": "failed"}], spent_usd=1.5,
                    history={"new": [{"status": "failed", "cost_usd": 1.5}]})
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertIn(ops.rollback_tag(self.old).encode(), self.d.start.call_args.kwargs["data"])
        self.assertEqual(sum("-check-state" in c.args[1] for c in self.probe.call_args_list), 2)
        self.assertEqual(len(list(self.path.glob("demo-*.json"))), 2)

    def test_ordinary_upgrade_and_image_rollback_preserve_accounts_and_invitations(self):
        self.original = account_snapshot()
        self.raw = json.dumps(self.original).encode()
        self.d.current.return_value = self.d.read_offline.return_value = self.raw
        release = self.upgrade()
        self.assertEqual(release["schema"], 5)
        self.assertEqual(Path(release["backup"]).read_bytes(), self.raw)
        self.change(spent_usd=0.01)
        self.d.rollback()
        self.d.start.assert_called_once()
        for path in self.path.glob("demo-*.json"):
            self.assertEqual(ops.verify(path, "demo")["access"], self.original["access"])

    def test_goal_queue_audit_live_restore_checks_source_and_sanitized_review(self):
        state = goal_queue_audit_snapshot()
        path, _ = self.live_checkpoint(state)
        raw = path.read_bytes()
        for flag in ("-check-state", "-check-restore-review"):
            def reject(image, command, data=None):
                if flag in command:
                    self.assertEqual(json.loads(data)["access"]["audit"], state["access"]["audit"])
                    raise ValueError("unsupported audit target")
                return self.inspect(image, command, data)

            self.probe.side_effect = reject
            with self.assertRaises(ValueError):
                self.d.restore(path)
            self.assertEqual(self.probe.call_args.args[:2], (self.new, f"exec forgepilot {flag} live"))
            self.d.offline.assert_not_called()
            self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = self.run.call_args.kwargs["data"]
        self.probe.assert_any_call(self.new, "exec forgepilot -check-state live", raw)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-restore-review live", restored)
        self.assertEqual(json.loads(restored)["access"], {"tokens": [], "audit": state["access"]["audit"]})

    def test_goal_queue_audit_blocks_incompatible_rollback_even_after_stop(self):
        path, _ = self.live_checkpoint(goal_queue_audit_snapshot(legacy=True))
        original = path.read_bytes()
        current = json.dumps(goal_queue_audit_snapshot()).encode()
        self.running = self.new

        def reject(image, command, data=None):
            # Older schema-10 readers require 24-character audit targets.
            if command == "exec forgepilot -check-state live" and data == current:
                raise ValueError("unsupported audit target")
            return self.inspect(image, command, data)

        self.probe.side_effect = reject
        self.d.current.return_value = self.d.read_offline.return_value = current
        with self.assertRaisesRegex(ValueError, "unsupported audit target"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-state live", current)
        self.run.assert_not_called()
        self.d.current.return_value = original
        with self.assertRaisesRegex(ValueError, "unsupported audit target"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(path.read_bytes(), original)
        self.d.read_offline.return_value = original
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_schema_five_rollback_blocks_new_policy_and_explicit_clear_before_stop(self):
        self.original["schema_version"] = 5
        self.raw = json.dumps(self.original).encode()
        self.d.current.return_value = self.d.read_offline.return_value = self.raw
        release = self.upgrade()
        self.assertEqual(release["schema"], 5)
        for rows in ([], [REPO_POLICY]):
            values = {"repo_policies": rows}
            for settings in ({"base": "original", "values": values},
                             {"base": "original", "values": {}, "history": [{"values": values}]}):
                self.change(settings=settings)
                with self.assertRaisesRegex(ValueError, "Online settings"):
                    self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()
        self.change(spent_usd=1)
        self.d.rollback()
        self.d.start.assert_called_once()

    def reject_retries(self, image, command, data=None):
        if "-check -config" in command and data == ops.RETRY_PROBE:
            raise ValueError("unsupported fields")
        return self.inspect(image, command, data)

    def reject_scan_receipts(self, image, command, data=None):
        if "-check-scan-receipts" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def reject_plan_rejections(self, image, command, data=None):
        if "-check-plan-rejections" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_plan_rejections_restore_checks_before_writable_mount(self):
        state = plan_rejection_snapshot("unavailable")
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_plan_rejections
        with self.assertRaisesRegex(ValueError, "plan rejection support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-plan-rejections live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = ops.snapshot(self.d.read_offline.return_value, "live")
        self.assertEqual(restored["goal_plans"], state["goal_plans"])

    def test_plan_rejections_upgrade_rechecks_stopped_snapshot(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_plan_rejections
        raw = json.dumps(plan_rejection_snapshot("binding")).encode()
        self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "plan rejection support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-plan-rejections live", raw)
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_plan_rejections_rollback_probes_only_marked_snapshots(self):
        previous = plan_rejection_snapshot()
        del previous["goal_plans"][0]["rejection"]
        path, _ = self.live_checkpoint(previous)
        self.running = self.new
        self.probe.side_effect = self.reject_plan_rejections
        state = plan_rejection_snapshot()
        # The newest plan can be an ordinary receipt from an older deployment.
        state["goal_plans"].insert(0, dict(previous["goal_plans"][0], key_digest="3"*64))
        raw = json.dumps(state).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "plan rejection support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-plan-rejections live", raw)
        self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "plan rejection support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-plan-rejections" in c.args[1] for c in self.probe.call_args_list))

    def test_token_archive_full_tail_marker(self):
        state = dict(token_archive_snapshot(), token_archive={"rows": []})
        for key, size in (("goal_plans", 64), ("agent_calls", 100)):
            for length in (size, size - 1):
                data = dict(state, goal_plans=[{}]*length) if key == "goal_plans" else dict(
                    state, tasks=[{"agent_calls": [{}]*length}])
                if length == size:
                    ops.check_token_archive(data, 10)
                else:
                    with self.assertRaises(ValueError):
                        ops.check_token_archive(data, 10)
        for tasks in (None, {}, 42):
            with self.assertRaises(ValueError):
                ops.check_token_archive(dict(state, tasks=tasks), 10)

    def reject_token_archive(self, image, command, data=None):
        if "-check-token-archive" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_token_archive_restore_checks_before_writable_mount(self):
        state = token_archive_snapshot()
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_token_archive
        with self.assertRaisesRegex(ValueError, "token archive support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-token-archive live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = ops.snapshot(self.d.read_offline.return_value, "live")
        self.assertEqual(restored["token_archive"], state["token_archive"])

    def test_token_archive_upgrade_rechecks_stopped_snapshot(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_token_archive
        state = token_archive_snapshot()
        state["token_archive"] = {"rows": [], "incomplete_through": state["day"]}
        raw = json.dumps(state).encode()
        self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "token archive support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-token-archive live", raw)
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_token_archive_rollback_probes_only_archived_snapshots(self):
        state = token_archive_snapshot()
        raw = json.dumps(state).encode()
        del state["token_archive"]
        path, _ = self.live_checkpoint(state)
        self.running = self.new
        self.probe.side_effect = self.reject_token_archive
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "token archive support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-token-archive live", raw)
        self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "token archive support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-token-archive" in c.args[1] for c in self.probe.call_args_list))

    def test_token_archive_coverage_rollback_checks_before_and_after_stop(self):
        state = token_archive_snapshot()
        path, release = self.live_checkpoint(state)
        legacy = path.read_bytes()
        row, = state["token_archive"]["rows"]
        state["token_archive"]["rows"].append(dict(row, kind="planning", read=0,
                                                   cache_coverage={"known": 1, "reported": 0}))
        updated = json.dumps(state).encode()
        self.running = self.new
        target = ops.rollback_tag(self.old)

        def previous_reader(image, command, data=None):
            # 1.104.0 supports -check-token-archive, but its strict bucket
            # decoder rejects new row fields in the initial state probe.
            if image == target and command == "exec forgepilot -check-state live":
                if any("cache_coverage" in r for r in json.loads(data)["token_archive"]["rows"]):
                    raise ValueError("unsupported cache coverage")
            return self.inspect(image, command, data)

        self.probe.side_effect = previous_reader
        self.d.current.return_value = self.d.read_offline.return_value = updated
        with self.assertRaisesRegex(ValueError, "unsupported cache coverage"):
            self.d.rollback()
        self.probe.assert_called_with(target, "exec forgepilot -check-state live", updated)
        self.run.assert_not_called()
        self.d.read_offline.assert_not_called()

        self.d.current.return_value = legacy
        with self.assertRaisesRegex(ValueError, "unsupported cache coverage"):
            self.d.rollback()
        self.probe.assert_any_call(target, "exec forgepilot -check-token-archive live", legacy)
        self.probe.assert_called_with(target, "exec forgepilot -check-state live", updated)
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.read_release(), release)
        self.assertEqual(path.read_bytes(), legacy)

        self.run.reset_mock()
        self.d.read_offline.return_value = legacy
        self.d.rollback()
        self.assert_rollback_start()

    def reject_attempt_settings(self, image, command, data=None):
        if "-check-attempt-settings" in command:
            raise ValueError("old image")
        return self.inspect(image, command, data)

    def test_attempt_settings_upgrade_rechecks_after_stop(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_attempt_settings
        original = self.d.current.return_value
        raw = json.dumps(attempt_settings_snapshot()).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "dispatch settings support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-attempt-settings live", raw)
        self.assertFalse(any("stop" in c.args for c in self.run.call_args_list))
        self.d.read_offline.assert_not_called()
        self.d.current.return_value = original
        with self.assertRaisesRegex(ValueError, "dispatch settings support"):
            self.d.prebuilt("upgrade")
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_attempt_settings_restore_requires_support_and_preserves_revision(self):
        state = attempt_settings_snapshot()
        state["settings"]["version"] = 2
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_attempt_settings
        with self.assertRaisesRegex(ValueError, "dispatch settings support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-attempt-settings live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = self.d.read_offline.return_value
        self.assertEqual(ops.snapshot(restored, "live")["history"], state["history"])

    def test_attempt_settings_rollback_checks_before_and_after_stop(self):
        previous = attempt_settings_snapshot()
        del previous["history"]["abc"][0]["settings_at_claim"]
        path, _ = self.live_checkpoint(previous)
        self.running = self.new
        self.probe.side_effect = self.reject_attempt_settings
        current = json.dumps(attempt_settings_snapshot()).encode()
        self.d.current.return_value = self.d.read_offline.return_value = current
        with self.assertRaisesRegex(ValueError, "dispatch settings support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-attempt-settings live", current)
        self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "dispatch settings support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-attempt-settings" in c.args[1] for c in self.probe.call_args_list))

    def reject_review_feedback(self, image, command, data=None):
        if "-check-review-feedback" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_review_feedback_upgrade_rechecks_stopped_snapshot(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_review_feedback
        raw = json.dumps(review_feedback_snapshot()).encode()
        self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "review feedback support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-feedback live", raw)
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_review_feedback_rollback_checks_both_sides_of_stop(self):
        path, _ = self.live_checkpoint(review_decision_snapshot())
        self.running = self.new
        self.probe.side_effect = self.reject_review_feedback
        for status in ("queued", "failed"):
            state = review_feedback_snapshot(status)
            self.assertEqual(len(state["tasks"][0]["feedback"].encode()), 8081)
            current = json.dumps(state).encode()
            self.d.current.return_value = self.d.read_offline.return_value = current
            with self.assertRaisesRegex(ValueError, "review feedback support"):
                self.d.rollback()
            self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-review-feedback live", current)
            self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "review feedback support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-review-feedback" in c.args[1] for c in self.probe.call_args_list))

    def test_review_feedback_restore_protects_interrupted_review(self):
        state = review_feedback_snapshot("reviewing")
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_review_feedback
        with self.assertRaisesRegex(ValueError, "review feedback support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-feedback live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        self.assertEqual(ops.snapshot(self.d.read_offline.return_value, "live")["tasks"], state["tasks"])

    def test_review_feedback_uses_utf8_bytes_and_only_recoverable_tasks(self):
        state = review_feedback_snapshot("failed")
        task, = state["tasks"]
        for status in ("queued", "running", "testing", "reviewing", "failed", "cancelled"):
            task.update(status=status, archived=status == "failed")
            self.assertTrue(ops.has_review_feedback(state))
        for status in ("closed", "merged", "pr_open"):
            task.update(status=status)
            self.assertFalse(ops.has_review_feedback(state))
        task.update(status="failed", feedback="审"*500)
        self.assertFalse(ops.has_review_feedback(state))
        task["feedback"] += "!"
        self.assertTrue(ops.has_review_feedback(state))
        task.update(status="reviewing", attempt=2, feedback="")
        self.assertFalse(ops.has_review_feedback(state))
        task.update(status="queued", agent_calls=[], feedback="a"*4096)
        self.assertFalse(ops.has_review_feedback(state))
        task["feedback"] += "!"
        self.assertTrue(ops.has_review_feedback(state))
        replay = bound_snapshot()
        replay["tasks"][0]["feedback"] = task["feedback"]
        self.assertFalse(ops.has_review_feedback(replay))

    def test_review_feedback_only_considers_the_open_dispatch_after_interruption(self):
        state = review_feedback_snapshot("reviewing")
        row, = state["history"]["abc"]
        calls = state["tasks"][0]["agent_calls"]
        del calls[-1]["review_rejected"]
        # The old rejection has the same attempt number as the current
        # review. It matters only if included in this dispatch's call count.
        for count, expected in ((2, True), (1, False), (0, False), (3, False)):
            row["calls"] = count
            raw = json.dumps(state).encode()
            self.assertEqual(ops.has_review_feedback(ops.snapshot(raw, "live")), expected)

    def test_review_completion_restore_requires_support_before_writable_mount(self):
        state = review_completion_snapshot()
        path, _ = self.live_checkpoint(state)

        def unsupported(image, command, data=None):
            if "-check-review-completion" in command:
                raise ValueError("unsupported command")
            return self.inspect(image, command, data)

        self.probe.side_effect = unsupported
        with self.assertRaisesRegex(ValueError, "review completion support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-completion live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        self.assertEqual(ops.snapshot(self.d.read_offline.return_value, "live")["history"], state["history"])

    def test_review_completion_only_requires_a_possible_current_success(self):
        state = review_completion_snapshot()
        task, = state["tasks"]
        row, = state["history"]["abc"]
        first, last = task["agent_calls"]
        self.assertTrue(ops.has_review_completion(state))
        self.assertFalse(ops.has_review_feedback(state))
        # A verdict may be visible to another save before finalization.
        # Only a journal can prove this is a replayable publication.
        row.update(review="ok", files=["abc"])
        self.assertTrue(ops.has_review_completion(state))
        self.assertFalse(ops.has_review_completion(dict(state, pending={"abc": {}})))
        del row["review"]
        for key in ("replay", "simulated", "failure", "decision"):
            row[key] = True if key in ("replay", "simulated") else "set"
            self.assertFalse(ops.has_review_completion(state))
            del row[key]
        for change in ({"mode": "demo"}, {"history": {}}, {"pending": {"abc": {}}},
                       {"inflight_calls": [{"task_id": "abc"}]}):
            self.assertFalse(ops.has_review_completion(dict(state, **change)))
        self.assertTrue(ops.has_review_completion(dict(state, inflight_calls=[{"task_id": "other"}])))
        first["review_rejected"] = True
        self.assertFalse(ops.has_review_completion(state))
        self.assertTrue(ops.has_review_feedback(state))
        row["calls"] = 1
        self.assertTrue(ops.has_review_completion(state))
        for change in ({"stage": "code"}, {"status": "failed"}, {"attempt": 2}):
            task["agent_calls"] = [first, dict(last, **change)]
            self.assertFalse(ops.has_review_completion(state))

    def reject_review_stop(self, image, command, data=None):
        if "-check-review-stop" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_sdk_stop_restore_requires_compatible_image_with_parallel_call(self):
        state = sdk_stop_snapshot(sibling=True, charged=True)
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_review_stop
        with self.assertRaisesRegex(ValueError, "review stop support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-stop live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = ops.snapshot(self.d.read_offline.return_value, "live")
        self.assertEqual(restored["tasks"], state["tasks"])
        self.assertEqual(restored["inflight_calls"], state["inflight_calls"])
        self.assertEqual(restored["restore_review"]["interrupted_calls"], 1)

    def test_review_stop_restore_checks_before_writable_mount(self):
        state = review_stop_snapshot("service")
        # A failed correction can still hold today's new-PR reservation.
        state["tasks"][0].update(reserved_pr=True, pr_number=7, head="2"*40,
                                 pr_url="https://github.com/sample/offline/pull/7")
        state["pr_bindings"] = {"abc": {"repo_id": 8, "pr_id": 10}}
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_review_stop
        with self.assertRaisesRegex(ValueError, "review stop support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-stop live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        self.assertEqual(ops.snapshot(self.d.read_offline.return_value, "live")["tasks"], state["tasks"])

    def test_review_stop_upgrade_rechecks_stopped_snapshot(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_review_stop
        raw = json.dumps(review_stop_snapshot()).encode()
        self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "review stop support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-stop live", raw)
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_review_stop_rollback_only_probes_marked_snapshots(self):
        previous = review_stop_snapshot()
        del previous["tasks"][0]["review_stop"]
        path, _ = self.live_checkpoint(previous)
        self.running = self.new
        self.probe.side_effect = self.reject_review_stop
        current = json.dumps(review_stop_snapshot()).encode()
        self.d.current.return_value = self.d.read_offline.return_value = current
        with self.assertRaisesRegex(ValueError, "review stop support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-review-stop live", current)
        self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "review stop support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-review-stop" in c.args[1] for c in self.probe.call_args_list))

    def reject_review_decisions(self, image, command, data=None):
        if "-check-review-decisions" in command:
            raise ValueError("unsupported command")
        return self.inspect(image, command, data)

    def test_review_decision_upgrade_requires_target_support_even_after_stop(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_review_decisions
        unmarked = self.d.current.return_value
        raw = json.dumps(review_decision_snapshot()).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "review decision support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-decisions live", raw)
        self.assertFalse(any("stop" in c.args for c in self.run.call_args_list))
        self.d.read_offline.assert_not_called()
        # A decision recorded during shutdown must block start without losing the checkpoint.
        self.d.current.return_value = unmarked
        with self.assertRaisesRegex(ValueError, "review decision support"):
            self.d.prebuilt("upgrade")
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_review_decision_restore_checks_before_writable_mount_and_retains_marker(self):
        state = review_decision_snapshot()
        state["tasks"][0]["agent_calls"][0].update(fallback=True)
        path, _ = self.live_checkpoint(state)
        self.probe.side_effect = self.reject_review_decisions
        with self.assertRaisesRegex(ValueError, "review decision support"):
            self.d.restore(path)
        self.probe.assert_called_with(self.new, "exec forgepilot -check-review-decisions live", path.read_bytes())
        self.d.offline.assert_not_called()
        self.run.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        restored = self.d.read_offline.return_value
        self.probe.assert_called_with(self.new, "exec forgepilot -check-restore-review live", restored)
        self.assertEqual(ops.snapshot(restored, "live")["tasks"], state["tasks"])

    def test_review_decision_rollback_checks_before_and_after_stop_only_when_present(self):
        previous = review_decision_snapshot()
        del previous["tasks"][0]["agent_calls"][0]["review_rejected"]
        path, _ = self.live_checkpoint(previous)
        self.running = self.new
        self.probe.side_effect = self.reject_review_decisions
        current = json.dumps(review_decision_snapshot()).encode()
        self.d.current.return_value = self.d.read_offline.return_value = current
        with self.assertRaisesRegex(ValueError, "review decision support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), "exec forgepilot -check-review-decisions live", current)
        self.run.assert_not_called()
        self.d.current.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "review decision support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.reset_mock()
        self.d.read_offline.return_value = path.read_bytes()
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-review-decisions" in c.args[1] for c in self.probe.call_args_list))

    def test_scan_receipts_require_compatible_image_before_rollback_and_after_stop(self):
        previous = dict(STATE, mode="live", schema_version=10, tasks=[])
        self.live_checkpoint(previous)
        self.running = self.new
        self.probe.side_effect = self.reject_scan_receipts
        current = json.dumps(scan_receipt_snapshot("live")).encode()
        self.d.current.return_value = self.d.read_offline.return_value = current
        with self.assertRaisesRegex(ValueError, "scan receipt support"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()
        # A last-second change during shutdown must not bypass the gate.
        self.d.current.return_value = json.dumps(previous).encode()
        with self.assertRaisesRegex(ValueError, "scan receipt support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.current.return_value = current
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_scan_receipt_restore_requires_positive_check_before_writable_mount(self):
        self.live_mounts()
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_scan_receipts
        for mode in ("demo", "live"):
            state = scan_receipt_snapshot(mode)
            raw = json.dumps(state).encode()
            path = ops.backup(raw, mode)
            self.d.mode = mode
            self.d.config_bytes = Mock(return_value=json.dumps({"mode": mode}).encode())
            with self.assertRaisesRegex(ValueError, "scan receipt support"):
                self.d.restore(path)
            self.probe.assert_called_with(self.new, "exec forgepilot -check-scan-receipts " + mode, raw)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.run.side_effect = lambda *args, data: setattr(self.d.read_offline, "return_value", data)
        self.d.restore(path)
        restored = self.run.call_args.kwargs["data"]
        self.probe.assert_called_with(self.new, "exec forgepilot -check-restore-review live", restored)
        self.assertEqual(ops.snapshot(restored, "live")["scan_receipts"], state["scan_receipts"])

    def test_pre_receipt_checkpoint_can_still_be_restored_and_rolled_back(self):
        before = dict(STATE, mode="live", schema_version=10, tasks=[])
        path, _ = self.live_checkpoint(before)
        self.probe.side_effect = self.reject_scan_receipts
        self.d.restore(path)
        restored = self.d.read_offline.return_value
        self.assertNotIn("scan_receipts", ops.snapshot(restored, "live"))
        self.running = self.new
        self.d.current.return_value = restored
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertFalse(any("-check-scan-receipts" in c.args[1] for c in self.probe.call_args_list))

    def test_retry_probe_prevents_silent_data_loss_on_same_schema_rollback(self):
        before = dict(live_upgrade_snapshot(manual_repair=False), schema_version=8)
        self.live_checkpoint(before)
        self.running = self.new
        self.probe.side_effect = self.reject_retries
        # No settings changed. The old service would pass -check-state
        # but drop the retry count on its next write.
        self.d.current.return_value = json.dumps(retry_snapshot()).encode()
        with self.assertRaisesRegex(ValueError, "retry support"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.read_offline.return_value = self.d.current.return_value
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_retry_restore_checks_active_and_historical_settings_before_mount(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_retries
        for history in (False, True):
            options = {"rate_limit_retries": 1, "prompt_template": "retired" if history else "active"}
            state = dict(STATE, schema_version=8, tasks=[], settings=retry_settings("specialists", options, history))
            path = ops.backup(json.dumps(state).encode(), "demo")
            with self.assertRaisesRegex(ValueError, "retry support"):
                self.d.restore(path)
            self.assertEqual(self.probe.call_args.args[2], ops.RETRY_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        configs = [c.args[2] for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [ops.RETRY_PROBE, b'{"mode":"demo"}'])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], state["settings"])

    def reject_goal_context(self, image, command, data=None):
        if data == ops.GOAL_CONTEXT_PROBE:
            raise ValueError("unsupported workflow option")
        return self.inspect(image, command, data)

    def test_goal_context_call_alone_blocks_rollback_before_downtime(self):
        before = dict(STATE, mode="live", schema_version=9, tasks=[])
        self.live_checkpoint(before)
        self.running = self.new
        self.probe.side_effect = self.reject_goal_context
        for state in (goal_context_snapshot(), dict(before, goal_plans=[context_plan(0)])):
            self.d.current.return_value = json.dumps(state).encode()
            with self.assertRaisesRegex(ValueError, "goal context support"):
                self.d.rollback()
            self.run.assert_not_called()
            self.d.start.assert_not_called()
        # No special probe for a goal task without context, or an unrelated
        # label using the field name. Preserve ordinary rollback.
        state = goal_context_snapshot()
        del state["tasks"][1]["agent_calls"][0]["goal_context_files"]
        state["tasks"][1]["labels"] = ["goal_context_files"]
        self.d.current.return_value = json.dumps(state).encode()
        self.d.read_offline.return_value = self.d.current.return_value
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_goal_context_restore_probes_history_even_for_zero(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_goal_context
        for history in (False, True):
            for count in (0, 8):
                state = dict(STATE, schema_version=9, tasks=[], settings=context_settings(count, history))
                path = ops.backup(json.dumps(state).encode(), "demo")
                with self.assertRaisesRegex(ValueError, "goal context support"):
                    self.d.restore(path)
                self.assertEqual(self.probe.call_args.args[2], ops.GOAL_CONTEXT_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        configs = [c.args[2] for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [ops.GOAL_CONTEXT_PROBE, b'{"mode":"demo"}'])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], state["settings"])

    def reject_specialist_sources(self, image, command, data=None):
        if data == ops.SPECIALIST_SOURCE_PROBE:
            raise ValueError("old image")
        return self.inspect(image, command, data)

    def test_specialist_sources_restore_requires_support_for_retired_roles(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_specialist_sources
        for history in (False, True):
            settings = retry_settings("specialists", {"sources": ["ci"], "prompt": "retired example"}, history)
            state = dict(STATE, schema_version=10, tasks=[], settings=settings)
            path = ops.backup(json.dumps(state).encode(), "demo")
            with self.assertRaisesRegex(ValueError, "specialist task source support"):
                self.d.restore(path)
            self.probe.assert_called_with(self.new, ops.CONFIG_CHECK, ops.SPECIALIST_SOURCE_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        configs = [c.args[2] for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [ops.SPECIALIST_SOURCE_PROBE, b'{"mode":"demo"}'])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], settings)

    def test_specialist_sources_rollback_checks_before_and_after_stop(self):
        settings = retry_settings("specialists", {"sources": ["goal", "ci"]}, history=True)
        before = dict(STATE, mode="live", schema_version=10, tasks=[], settings=settings)
        path, _ = self.live_checkpoint(before)
        self.running = self.new
        self.probe.side_effect = self.reject_specialist_sources
        self.d.current.return_value = self.d.read_offline.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "specialist task source support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), ops.CONFIG_CHECK, ops.SPECIALIST_SOURCE_PROBE)
        self.run.assert_not_called()

        checks = []

        def inspect(image, command, data=None):
            if data == ops.SPECIALIST_SOURCE_PROBE:
                checks.append(self.run.called)
            return self.inspect(image, command, data)

        self.probe.side_effect = inspect
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertEqual(checks, [False, True])

    def test_specialist_sources_upgrade_preserves_checkpoint_on_late_edit(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_specialist_sources
        original = self.d.current.return_value
        settings = retry_settings("specialists", {"sources": ["ci"]})
        raw = json.dumps(dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])).encode()
        self.d.current.return_value = self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "specialist task source support"):
            self.d.prebuilt("upgrade")
        self.probe.assert_called_with(self.new, ops.CONFIG_CHECK, ops.SPECIALIST_SOURCE_PROBE)
        self.assertFalse(any("stop" in c.args for c in self.run.call_args_list))
        self.d.read_offline.assert_not_called()
        self.d.current.return_value = original
        with self.assertRaisesRegex(ValueError, "specialist task source support"):
            self.d.prebuilt("upgrade")
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_specialist_sources_ignore_unfiltered_legacy_configuration(self):
        settings = retry_settings("specialists", {"prompt": "sources"})
        state = dict(STATE, settings=settings)
        raw = json.dumps(state).encode()
        self.assertEqual(ops.snapshot(raw, "demo"), state)
        self.probe.side_effect = self.reject_specialist_sources
        ops.validate_image(self.old, "demo", raw, state, b'{"mode":"demo"}')
        self.assertFalse(any(c.args[2] == ops.SPECIALIST_SOURCE_PROBE for c in self.probe.call_args_list))
        for bad in (None, [], ["unknown"], ["ci", "ci"]):
            base = retry_settings("specialists", {"sources": bad})["values"]
            with self.assertRaisesRegex(ValueError, "Invalid specialist task sources"):
                ops.validate_image(self.new, "demo", raw, state, json.dumps(base).encode())
            with self.assertRaisesRegex(ValueError, "Invalid original mounted configuration"):
                ops.verify_rollback_config(self.old, json.dumps(dict(base, mode="live")).encode(), {})

    def reject_specialist_repositories(self, image, command, data=None):
        if data == ops.SPECIALIST_REPOSITORY_PROBE:
            raise ValueError("old image")
        return self.inspect(image, command, data)

    def test_specialist_repositories_restore_checks_disabled_and_retired_roles(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_specialist_repositories
        for history in (False, True):
            repo = "retired/project" if history else "demo/checkout"
            settings = retry_settings("specialists", {"repositories": [repo]}, history)
            state = dict(STATE, schema_version=10, tasks=[], settings=settings)
            path = ops.backup(json.dumps(state).encode(), "demo")
            with self.assertRaisesRegex(ValueError, "specialist repository support"):
                self.d.restore(path)
            self.probe.assert_called_with(self.new, ops.CONFIG_CHECK, ops.SPECIALIST_REPOSITORY_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        configs = [c.args[2] for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [ops.SPECIALIST_REPOSITORY_PROBE, b'{"mode":"demo"}'])
        self.assertEqual(json.loads(configs[0])["agents"]["specialists"][0]["repositories"], ["demo/checkout"])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], settings)

    def test_specialist_repositories_rollback_rechecks_target_after_stop(self):
        settings = retry_settings("specialists", {"repositories": ["retired/project"]}, history=True)
        before = dict(STATE, mode="live", schema_version=10, tasks=[], settings=settings)
        path, _ = self.live_checkpoint(before)
        self.running = self.new
        self.d.current.return_value = self.d.read_offline.return_value = path.read_bytes()
        self.probe.side_effect = self.reject_specialist_repositories
        with self.assertRaisesRegex(ValueError, "specialist repository support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), ops.CONFIG_CHECK, ops.SPECIALIST_REPOSITORY_PROBE)
        self.run.assert_not_called()

        def reject_after_stop(image, command, data=None):
            if self.run.called:
                return self.reject_specialist_repositories(image, command, data)
            return self.inspect(image, command, data)

        self.probe.side_effect = reject_after_stop
        with self.assertRaisesRegex(ValueError, "specialist repository support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()

    def test_specialist_repositories_upgrade_rechecks_late_edit(self):
        self.prebuilt_fixture()
        settings = retry_settings("specialists", {"repositories": ["sample/offline"]})
        raw = json.dumps(dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])).encode()
        self.d.read_offline.return_value = raw
        self.probe.side_effect = self.reject_specialist_repositories
        with self.assertRaisesRegex(ValueError, "specialist repository support"):
            self.d.prebuilt("upgrade")
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_specialist_repositories_probe_precedes_settings_reset(self):
        role = {"repositories": ["sample/offline"], "sources": ["issue"], "advice_from": []}
        settings = dict(retry_settings("specialists", role), base="a"*64)
        state = dict(STATE, mode="live", schema_version=10, tasks=[], settings=settings)
        base = {"mode": "live", "repositories": [{"name": "sample/offline"}]}
        raw, config = json.dumps(state).encode(), json.dumps(base).encode()
        self.probe.side_effect = self.reject_specialist_repositories
        with patch.object(ops, "target_discards_settings", return_value=True) as reset:
            with self.assertRaisesRegex(ValueError, "specialist repository support"):
                ops.validate_image(self.old, "live", raw, state, config)
            reset.assert_not_called()
        self.probe.side_effect = self.inspect
        ops.validate_image(self.new, "live", raw, state, config)
        self.assertEqual(json.loads(self.probe.call_args.args[2]), {**base, **settings["values"]})

    def test_specialist_repositories_keep_deployment_list_separate(self):
        base = {"mode": "live", "repositories": [{"name": "sample/offline", "daily_usd": 1}]}
        state = dict(STATE, mode="live", tasks=[], schema_version=9,
                     settings=retry_settings("specialists", {"prompt": "repositories"}))
        raw, config = json.dumps(state).encode(), json.dumps(base).encode()
        self.probe.side_effect = self.reject_specialist_repositories
        ops.validate_image(self.old, "live", raw, ops.snapshot(raw, "live"), config)
        self.assertEqual(json.loads(self.probe.call_args.args[2])["repositories"], base["repositories"])
        self.assertFalse(any(c.args[2] == ops.SPECIALIST_REPOSITORY_PROBE for c in self.probe.call_args_list))
        for bad in (None, [], ["retired/app", "Retired/App"], base["repositories"]):
            values = retry_settings("specialists", {"repositories": bad})["values"]
            invalid = json.dumps(dict(base, **values)).encode()
            with self.assertRaisesRegex(ValueError, "Invalid specialist repositories"):
                ops.validate_image(self.new, "live", raw, state, invalid)
            with self.assertRaisesRegex(ValueError, "Invalid original mounted configuration"):
                ops.verify_rollback_config(self.old, invalid, {})

    def reject_specialist_advice(self, image, command, data=None):
        if data == ops.SPECIALIST_ADVICE_PROBE:
            raise ValueError("old image")
        return self.inspect(image, command, data)

    def test_specialist_advice_restore_requires_support_even_for_retired_empty_list(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = self.reject_specialist_advice
        for history in (False, True):
            for names in (["分析"], []):
                settings = advice_settings(names, history)
                state = dict(STATE, schema_version=10, tasks=[], settings=settings)
                path = ops.backup(json.dumps(state).encode(), "demo")
                with self.assertRaisesRegex(ValueError, "specialist advice support"):
                    self.d.restore(path)
                self.probe.assert_called_with(self.new, ops.CONFIG_CHECK, ops.SPECIALIST_ADVICE_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        configs = [c.args[2] for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [ops.SPECIALIST_ADVICE_PROBE, b'{"mode":"demo"}'])
        self.assertEqual(json.loads(configs[0])["agents"]["specialists"][0]["advice_from"], [])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], settings)

    def test_specialist_advice_restore_checks_historical_graph_with_target(self):
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = ValueError("invalid historical graph")
        for edit in ("missing", "parallel", "order", "condition"):
            settings = advice_settings(["分析"], history=True, stage="plan")
            roles = settings["history"][0]["values"]["agents"]["specialists"]
            if edit == "missing":
                roles.pop(0)
            elif edit == "parallel":
                roles[1]["parallel"] = True
            elif edit == "order":
                roles.reverse()
            else:
                roles[0]["when"] = "first"
            raw = json.dumps(dict(STATE, schema_version=10, tasks=[], settings=settings)).encode()
            path = ops.backup(raw, "demo")
            with self.assertRaisesRegex(ValueError, "invalid historical graph"):
                self.d.restore(path)
            self.probe.assert_called_with(self.new, "exec forgepilot -check-state demo", raw)
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

    def test_specialist_advice_rollback_checks_before_and_after_stop(self):
        settings = advice_settings([], history=True)
        before = dict(STATE, mode="live", schema_version=10, tasks=[], settings=settings)
        path, _ = self.live_checkpoint(before)
        self.running = self.new
        self.probe.side_effect = self.reject_specialist_advice
        self.d.current.return_value = self.d.read_offline.return_value = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "specialist advice support"):
            self.d.rollback()
        self.probe.assert_called_with(ops.rollback_tag(self.old), ops.CONFIG_CHECK, ops.SPECIALIST_ADVICE_PROBE)
        self.run.assert_not_called()

        def reject_after_stop(image, command, data=None):
            if self.run.called:
                return self.reject_specialist_advice(image, command, data)
            return self.inspect(image, command, data)

        self.probe.side_effect = reject_after_stop
        with self.assertRaisesRegex(ValueError, "specialist advice support"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()

    def test_specialist_advice_upgrade_rechecks_late_edit(self):
        self.prebuilt_fixture()
        self.probe.side_effect = self.reject_specialist_advice
        raw = json.dumps(dict(STATE, mode="live", schema_version=10, settings=advice_settings([]), tasks=[])).encode()
        self.d.read_offline.return_value = raw
        with self.assertRaisesRegex(ValueError, "specialist advice support"):
            self.d.prebuilt("upgrade")
        self.run.assert_any_call(*self.d.compose, "stop")
        self.d.start.assert_not_called()
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], raw)

    def test_specialist_advice_support_required_before_settings_reset(self):
        settings = dict(advice_settings([]), base="a"*64)
        state = dict(STATE, mode="live", schema_version=10, settings=settings, tasks=[])
        raw = json.dumps(state).encode()
        config = b'{"mode":"live"}'
        self.probe.side_effect = self.reject_specialist_advice
        with patch.object(ops, "target_discards_settings", return_value=True) as reset:
            with self.assertRaisesRegex(ValueError, "specialist advice support"):
                ops.validate_image(self.old, "live", raw, state, config)
            reset.assert_not_called()
        self.probe.side_effect = self.inspect
        ops.validate_image(self.new, "live", raw, state, config)
        self.assertEqual(json.loads(self.probe.call_args.args[2]), dict(settings["values"], mode="live"))

    def test_specialist_advice_config_and_legacy_defaults(self):
        settings = retry_settings("specialists", {"prompt": "advice_from"})
        state = dict(STATE, settings=settings)
        raw = json.dumps(state).encode()
        self.assertEqual(ops.snapshot(raw, "demo"), state)
        self.probe.side_effect = self.reject_specialist_advice
        ops.validate_image(self.old, "demo", raw, state, b'{"mode":"demo"}')
        self.assertFalse(any(c.args[2] == ops.SPECIALIST_ADVICE_PROBE for c in self.probe.call_args_list))
        for bad in (None, ["分析", "分析"], [""], ["分析 "], [True]):
            base = advice_settings(bad)["values"]
            with self.assertRaisesRegex(ValueError, "Invalid specialist advice"):
                ops.validate_image(self.new, "demo", raw, state, json.dumps(base).encode())
            with self.assertRaisesRegex(ValueError, "Invalid original mounted configuration"):
                ops.verify_rollback_config(self.old, json.dumps(dict(base, mode="live")).encode(), {})

    def test_restore_unexplained_ci_requires_capable_image_before_mount(self):
        def reject(image, command, data=None):
            if data == ops.UNEXPLAINED_CI_PROBE:
                raise ValueError("unsupported workflow option")
            return self.inspect(image, command, data)

        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = reject
        for flag in (True, False):
            setting = {"manual_unexplained_ci": flag}
            for values in ({"workflow": setting}, {"repo_policies": [dict(REPO_POLICY, **setting)]}):
                for settings in ({"values": values}, {"history": [{"values": values}]}):
                    state = dict(STATE, schema_version=ops.CURRENT_SCHEMA, tasks=[], settings=settings)
                    path = ops.backup(json.dumps(state).encode(), "demo")
                    with self.assertRaisesRegex(ValueError, "manual CI diagnostics policy support"):
                        self.d.restore(path)
                    self.assertEqual(self.probe.call_args.args[2], ops.UNEXPLAINED_CI_PROBE)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], state["settings"])
        self.assertFalse(ops.unexplained_ci_settings({"workflow": {"manual_ci": True}}))
        self.assertFalse(ops.unexplained_ci_settings({"repo_policies": [REPO_POLICY]}))

    def test_workflow_delay_and_arbitrary_text_do_not_trigger_retry_probe(self):
        values = {"workflow": {"retry_delay_seconds": 3600}, "agents": {"main": {"prompt": "rate_limit_retries"}}}
        state = dict(STATE, settings={"values": values})
        raw = json.dumps(state).encode()
        self.assertEqual(ops.snapshot(raw, "demo"), state)
        self.assertFalse(any(ops.retry_records(state)))
        self.probe.side_effect = self.reject_retries
        ops.validate_image(self.old, "demo", raw, state, b'{"mode":"demo"}')
        self.assertTrue(all(c.args[2] != ops.RETRY_PROBE for c in self.probe.call_args_list))

    def test_policy_restore_probes_target_before_writable_mount(self):
        def old_image(image, command, data=None):
            if "-check -config" in command and "repo_policies" in json.loads(data):
                raise ValueError("unsupported field")
            return self.inspect(image, command, data)
        self.d.offline = Mock(return_value=["mock"])
        self.probe.side_effect = old_image
        for rows in ([], [{"repo": "demo/checkout", "require_approval": True}]):
            values = {"repo_policies": rows}
            for settings in ({"values": values}, {"history": [{"values": values}]}):
                state = dict(STATE, schema_version=5, settings=settings)
                backup = ops.backup(json.dumps(state).encode(), "demo")
                with self.assertRaisesRegex(ValueError, "unsupported field"):
                    self.d.restore(backup)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()

    def test_target_policy_check_preserves_empty_override_and_never_activates_history(self):
        config = {"mode": "demo", "repo_policies": [{"repo": "demo/checkout", "require_approval": True}]}
        state = dict(STATE, schema_version=5, settings={"values": {"repo_policies": []}})
        ops.validate_image(self.new, "demo", json.dumps(state).encode(), state, json.dumps(config).encode())
        self.assertEqual(json.loads(self.probe.call_args.args[2]), {"mode": "demo", "repo_policies": []})
        history = {"values": {"repo_policies": [dict(REPO_POLICY, repo="removed/repository")]}}
        state["settings"] = {"values": {"workers": 2}, "history": [history]}
        raw = json.dumps(state).encode()
        self.probe.reset_mock()
        self.d.offline = Mock(return_value=["mock"])
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(ops.backup(raw, "demo"))
        self.d.offline.assert_called_once_with(writable=True, image=self.new)
        self.d.read_offline.assert_called_once_with(self.new)
        self.assertTrue(all(c.args[0] == self.new for c in self.probe.call_args_list))
        checks = [json.loads(c.args[2]) for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(checks, [{"mode": "demo"}, {"mode": "demo", "workers": 2},
                                  {"mode": "demo", "repo_policies": []}])
        self.assertEqual(json.loads(self.run.call_args.kwargs["data"])["settings"], state["settings"])

    def test_changed_settings_history_or_unknown_fields_stop_before_downtime(self):
        self.upgrade()
        for values in ({"prompt_templates": [{"id": "new", "body": "private"}]},
                       {"model_routes": [{"complexity": "high", "max_attempt_usd": 0.75}]},
                       {"agents": {"main": {"prompt_template": "new"}}}):
            for settings in ({"base": "original", "values": values},
                             {"base": "original", "values": {}, "history": [{"values": values}]}):
                self.change(settings=settings)
                with self.assertRaisesRegex(ValueError, "Online settings"):
                    self.d.rollback()
        self.change(unknown_feature={"mode": "new"})
        with self.assertRaisesRegex(ValueError, "Unrecognized"):
            self.d.rollback()
        self.change(bulk_receipts=[{"result": {"items": [{"complexity": "high"}]}}])
        with self.assertRaisesRegex(ValueError, "routing fields"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_cleared_settings_with_known_history_can_roll_back(self):
        self.upgrade()
        self.change(settings={"base": "original", "values": {},
                              "history": [{"values": {"workers": 2}}, {"values": {"daily_tasks": 3}}]})
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_active_policy_cannot_be_replaced_by_a_historical_one(self):
        self.upgrade()
        for settings in ({"base": "original", "values": {"daily_tasks": 3}},
                         {"base": "other", "values": {"workers": 2}},
                         {"base": "original", "values": {"workers": 2},
                          "history": [{"values": {"workers": 3}}]}):
            self.change(settings=settings)
            with self.assertRaisesRegex(ValueError, "Online settings"):
                self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_same_binary_with_a_different_image_label_preserves_new_settings(self):
        self.next_hash = self.previous_hash
        self.upgrade()
        self.change(settings={"base": "original", "values": {"workers": 3}})
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertTrue(any("config" in c.args[1] and json.loads(c.args[2]).get("workers") == 3
                            for c in self.probe.call_args_list if len(c.args) == 3))

    def test_old_binary_must_accept_state_and_configuration_before_stop(self):
        self.upgrade()
        for check in ("-check-state", "-check -config"):
            def refuse(image, command, data=None):
                if check in command:
                    raise ValueError("incompatible")
                return self.inspect(image, command, data)
            self.probe.side_effect = refuse
            with self.assertRaisesRegex(ValueError, "incompatible"):
                self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_bad_candidate_never_stops_the_running_service(self):
        self.probe.side_effect = [self.previous_hash.encode(), ValueError("incompatible")]
        with self.assertRaisesRegex(ValueError, "incompatible"):
            self.d.upgrade()
        self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
        self.d.start.assert_not_called()
        self.assertFalse(self.d.release.exists())

    def live_mounts(self):
        self.d.config_path = Path(CONFIG_MOUNT["source"])
        self.composed["services"]["forgepilot"]["volumes"] = [DATA_MOUNT, dict(CONFIG_MOUNT)]
        self.composed["services"]["runner"] = {"volumes": [dict(CONFIG_MOUNT)]}

    def live_candidates(self):
        d = self.d
        self.live_mounts()
        d.mode, d.secrets, d.runner_image = "live", True, "project-runner"
        d.compose += ["--env-file", "deployment.env", "--project-name", "project", "-f", "compose.yaml",
                      "-f", "compose.live.yaml", "-f", "compose.secrets.yaml"]
        d.release = self.path / "rollback-project-live.json"
        d.config_bytes = Mock(return_value=b'{"mode":"live"}')
        d.containers.return_value = {"forgepilot": "container", "runner": "runner-container"}
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[])
        old_runner = "sha256:" + "3" * 64
        self.candidate_runner = "sha256:" + "4" * 64

        def image(*args, stderr=None):
            if args[-1] in ("runner-container", ops.rollback_tag(old_runner)):
                return old_runner.encode()
            if args[-1] == d.runner_image:
                return self.candidate_runner.encode()
            return self.output(*args, stderr=stderr)

        self.fake("output", image)
        once = (*d.compose, "run", "--rm", "--no-deps", "-T", "--pull", "never")
        return [(*once, "forgepilot", "-doctor", "-listen", ":8080", "-config", ops.CONFIG,
                 "-runner-socket", "/run/forgepilot/runner.sock"),
                (*once, "runner", "-doctor", "-config", ops.CONFIG)]

    def prebuilt_fixture(self, live=True):
        d = self.d
        if live:
            self.live_candidates()
        self.prepared_fixture()
        tags = d.image_tags()
        self.merged = {"name": d.project,
                       "services": {name: {"image": tag, "pull_policy": "never"} for name, tag in tags.items()},
                       "volumes": {"data": {"name": d.volume}}}
        for name, service in self.merged["services"].items():
            service["volumes"] = [dict(v) for v in self.composed["services"][name]["volumes"]]
        self.render = self.fake_render()
        d.initial_state = Mock(return_value=b"")

    def prepared_fixture(self, images=None):
        d = self.d
        self.images = d.local_images() if images is None else images
        self.prepared = {name: "fresh-" + name for name in self.images}
        self.created = {cid: self.images[name] for name, cid in self.prepared.items()}
        self.existing = b""
        self.mounted = d.volume
        inspect = ops.output

        def local(*args, stderr=None):
            if args[-3:] == ("ps", "--all", "-q"):
                self.assertEqual(stderr, ops.subprocess.PIPE)
                return self.existing
            if ".Mounts" in args[-2]:
                return f"volume {self.mounted} true".encode()
            if args[-1] in self.created:
                return self.created[args[-1]].encode()
            return inspect(*args, stderr=stderr)

        self.fake("output", local)
        self.run.side_effect = self.recreate
        d.initial_state = d.read_offline

    def recreate(self, *args, data=None):
        if "create" not in args:
            return
        if data is not None:
            services = json.loads(data)["services"]
            self.assertEqual(services.keys(), self.prepared.keys())
            for name, cid in self.prepared.items():
                self.created[cid] = ops.image_id(services[name]["image"])
        self.d.containers.return_value = self.prepared

    def fake_render(self):
        # No Compose or Docker process is ever launched here.
        patcher = patch.object(ops.subprocess, "run", side_effect=lambda *a, **kw:
                               Mock(returncode=0, stdout=json.dumps(self.merged).encode()))
        self.addCleanup(patcher.stop)
        return patcher.start()

    @staticmethod
    def release_pair(source="https://github.com/destoryD/forgepilot", *, marked=True):
        common = {ops.SOURCE: source, ops.VERSION: "1.91.0", ops.REVISION: "a" * 40}
        if not marked:
            return common.copy(), common.copy()
        return ({**common, ops.COMPONENT: "server"}, {**common, ops.COMPONENT: "runner"})

    def test_prebuilt_matching_published_and_unmarked_local_images(self):
        self.prebuilt_fixture()
        legacy = self.release_pair(marked=False)
        legacy[1][ops.SOURCE] = legacy[1][ops.SOURCE].upper()
        for server, runner in (self.release_pair(), legacy, self.release_pair("https://github.com/team-1/repo.2"),
                               ({ops.SOURCE: "https://github.com/base/image"}, {ops.VERSION: "base"})):
            self.labels = {self.new: server, self.candidate_runner: runner}
            self.label_reads.clear()
            self.run.reset_mock()
            self.d.prebuilt("doctor")
            self.assertEqual(self.label_reads, [self.new, self.candidate_runner])
            self.assertEqual(self.run.call_count, 2)
            self.assertTrue(all("-doctor" in c.args for c in self.run.call_args_list))

    def test_prebuilt_mixed_release_stops_before_doctors_tags_or_downtime(self):
        self.prebuilt_fixture()
        server, runner = self.release_pair()
        a, b = self.release_pair(marked=False)
        cases = [
            ("mixed-markers", server, b), ("missing-server", {}, runner),
            ("missing-legacy-runner", a, {}), ("missing-legacy-server", {}, b),
            ("swapped", runner, server), ("duplicate-role", server, server),
            ("gateway", server, {**runner, ops.COMPONENT: "gateway"}),
            ("empty-marker", {**a, ops.COMPONENT: ""}, b),
            ("version", server, {**runner, ops.VERSION: "1.90.0"}),
            ("revision", server, {**runner, ops.REVISION: "b"*40}),
            ("source", server, {**runner, ops.SOURCE: "https://github.com/other/forgepilot"}),
            ("legacy-version", a, {**b, ops.VERSION: "1.90.0"}),
            ("legacy-revision", a, {**b, ops.REVISION: "b"*40}),
        ]
        for key, value in ((ops.VERSION, "v1.91.0"), (ops.REVISION, "private-marker"),
                           (ops.REVISION, "0"*40), (ops.SOURCE, "https://github.com/user/repo/private-marker")):
            cases.append((key, {**server, key: value}, {**runner, key: value}))
            cases.append(("missing-" + key, {k:v for k,v in server.items() if k != key},
                          {k:v for k,v in runner.items() if k != key}))
        for name, control, worker in cases:
            self.labels = {self.new: control, self.candidate_runner: worker}
            for action in ("doctor", "up", "upgrade"):
                with self.subTest(case=name, action=action), self.assertRaisesRegex(ValueError, "runner") as exc:
                    self.d.prebuilt(action)
                self.assertNotIn("private-marker", str(exc.exception))
        self.labels = {self.new: a}
        self.candidate_runner = self.new
        with self.assertRaisesRegex(ValueError, "distinct images"):
            self.d.prebuilt("upgrade")
        self.render.assert_not_called()
        self.run.assert_not_called()
        self.probe.assert_not_called()
        self.d.initial_state.assert_not_called()
        self.d.start.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_prebuilt_label_lookup_exposes_only_selected_fields_and_fails_closed(self):
        self.prebuilt_fixture()
        self.assertEqual(set(ops.RELEASE_LABELS), {"io.forgepilot.component", "org.opencontainers.image.source",
                                                  "org.opencontainers.image.version", "org.opencontainers.image.revision"})
        for field in ops.RELEASE_LABELS:
            self.assertIn(json.dumps(field), ops.RELEASE_FORMAT)
        # Docker's raw metadata map may omit the Labels key entirely.
        self.assertIn('(index .Config "Labels")', ops.RELEASE_FORMAT)
        self.assertNotIn("json .Config", ops.RELEASE_FORMAT)
        self.assertNotIn(".Env", ops.RELEASE_FORMAT)
        inspect = ops.output
        for raw in (b"private-marker", b"{}", b"null", json.dumps({"id":self.old}).encode(),
                    json.dumps({"id":self.new, ops.COMPONENT:None}).encode(),
                    json.dumps({"id":self.new, "private-marker":"unexpected"}).encode(), None):
            def error(*args, stderr=None):
                if args[-1] != self.new:
                    return inspect(*args, stderr=stderr)
                self.assertEqual(stderr, ops.subprocess.PIPE)
                if raw is None:
                    raise ops.subprocess.CalledProcessError(1, args, stderr=b"private-marker")
                return raw
            with patch.object(ops, "output", error), self.assertRaisesRegex(ValueError, "release labels") as exc:
                self.d.prebuilt("up")
            self.assertNotIn("private-marker", str(exc.exception))
        self.render.assert_not_called()
        self.run.assert_not_called()

    def test_prebuilt_demo_checks_marked_component_without_requiring_runner(self):
        self.prebuilt_fixture(live=False)
        server, _ = self.release_pair()
        for role in ("", "runner", "gateway"):
            self.labels = {self.new: {**server, ops.COMPONENT: role}}
            with self.assertRaisesRegex(ValueError, "server image"):
                self.d.prebuilt("up")
        self.run.assert_not_called()
        self.labels = {self.new: server}
        self.d.prebuilt("up")
        self.d.start.assert_called_once()

    def test_prebuilt_rechecks_image_ids_before_each_mounted_doctor(self):
        self.prebuilt_fixture()
        server, runner = self.release_pair()
        self.labels = {self.new: server, self.candidate_runner: runner}
        def switch(*args, **kwargs):
            if "-doctor" in args:
                self.candidate_runner = self.old
        self.run.side_effect = switch
        with self.assertRaisesRegex(ValueError, "images changed before preflight"):
            self.d.prebuilt("up")
        self.assertEqual(self.run.call_count, 1)
        self.assertIn("forgepilot", self.run.call_args.args)
        self.d.initial_state.assert_not_called()
        self.d.start.assert_not_called()

    def test_prebuilt_release_check_follows_rollback_pins_but_checks_staged_upgrade(self):
        previous = self.active_pair()
        d = self.d
        before = {p: p.read_bytes() for p in self.path.iterdir()}
        server, runner = self.release_pair()
        self.labels = {previous["forgepilot"]: server, previous["runner"]: runner,
                       self.new: server, self.candidate_runner: {**runner, ops.REVISION:"b"*40}}
        for name, image in previous.items():
            self.merged["services"][name]["image"] = ops.rollback_tag(image)
        self.label_reads.clear()
        d.prebuilt("doctor")
        self.assertEqual(self.label_reads, [previous["forgepilot"], previous["runner"]])
        self.run.reset_mock()
        with self.assertRaisesRegex(ValueError, "same repository"):
            d.prebuilt("upgrade")
        self.run.assert_not_called()
        self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, before)

    def test_prebuilt_demo_doctor_and_clean_install(self):
        self.prebuilt_fixture(live=False)
        self.d.start = ops.Deployment.start
        self.d.prebuilt("doctor")
        once = (*self.d.compose, "-f", "-", "run", "--rm", "--no-deps", "-T", "--pull", "never",
                "forgepilot", "-doctor", "-listen", ":8080")
        self.assertEqual(self.run.call_args.args, once)
        self.assertEqual(self.run.call_count, 1)
        self.assertEqual(self.render.call_args.args[0], [*self.d.compose, "-f", "-", "config", "--format", "json"])
        data = self.render.call_args.kwargs["input"]
        self.assertEqual(self.run.call_args.kwargs["data"], data)
        self.assertIn(b"build: !reset null", data)
        self.assertIn(b"pull_policy: never", data)
        self.assertNotIn(b"runner", data)
        self.d.initial_state.assert_not_called()
        self.run.reset_mock()
        self.d.prebuilt("up")
        self.assertEqual([c.args for c in self.run.call_args_list], [once,
            (*self.d.compose, "create", "--no-build", "--pull", "never", "--no-recreate"),
            (*self.d.compose, "up", "-d", "--no-build", "--pull", "never",
             "--no-recreate", "--wait", "--wait-timeout", "120")])
        self.assertFalse(self.path.exists())

    def test_compose_service_must_use_the_full_writable_data_volume(self):
        mount = dict(DATA_MOUNT, read_only=False, volume={"nocopy": True})
        service = {"volumes": [mount]}
        config = {"name": "project", "volumes": {"data": {"name": "fp_prod-v1.2"}},
                  "services": {"forgepilot": service}}
        with patch.object(ops, "output", side_effect=lambda *a, **kw: json.dumps(config).encode()):
            self.assertEqual(ops.Deployment("demo", []).volume, "fp_prod-v1.2")
            for bad in ([], [mount, mount], [dict(mount, type="bind")], [dict(mount, read_only=True)],
                        [dict(mount, source="another")], [dict(mount, target="/other")],
                        [dict(mount, volume={"subpath": "other"})],
                        [mount, dict(CONFIG_MOUNT, target=ops.DATA+"/live.json")]):
                service["volumes"] = bad
                with self.subTest(mounts=bad), self.assertRaisesRegex(ValueError, "writable data volume"):
                    ops.Deployment("demo", [])
            service["volumes"] = [mount]
            for field in ("tmpfs", "secrets", "configs"):
                row = ops.DATA+"/demo.json:ro" if field == "tmpfs" else {"target": ops.DATA+"/tmp"}
                with patch.dict(service, {field: [row]}), self.assertRaisesRegex(ValueError, "volume overlay"):
                    ops.Deployment("demo", [])
            config["volumes"]["data"]["name"] = ""
            with self.assertRaisesRegex(ValueError, "Invalid data volume name"):
                ops.Deployment("demo", [])
        self.run.assert_not_called()

    def test_live_requires_matching_read_only_config_on_both_services_including_overlay(self):
        self.prebuilt_fixture()
        for service in ("forgepilot", "runner"):
            extra = [DATA_MOUNT] if service == "forgepilot" else []
            for bad in ([], [CONFIG_MOUNT, CONFIG_MOUNT], [dict(CONFIG_MOUNT, type="volume")],
                        [dict(CONFIG_MOUNT, read_only=False)], [dict(CONFIG_MOUNT, source="/private-path")]):
                with self.subTest(service=service, bad=bad), \
                        patch.dict(self.composed["services"][service], {"volumes": extra+bad}), \
                        patch.object(ops, "output", return_value=json.dumps(self.composed).encode()), \
                        self.assertRaisesRegex(ValueError, "configuration") as err:
                    ops.Deployment("live", [])
                self.assertNotIn("private-path", str(err.exception))
            self.merged["services"][service]["volumes"][-1]["source"] = "/private-path"
            with self.assertRaisesRegex(ValueError, "configuration"):
                self.d.prebuilt("doctor")
        self.run.assert_not_called()

    def test_live_configuration_path_change_blocks_upgrade_and_rollback(self):
        self.prebuilt_fixture()
        d = self.d

        def switch(*args, **kw):
            if "-doctor" in args:
                for service in self.composed["services"].values():
                    service["volumes"][-1]["source"] = "/private-path"

        self.run.side_effect = switch
        for prebuilt in (False, True):
            self.live_mounts()
            with self.assertRaisesRegex(ValueError, "configuration path changed"):
                d.upgrade(prebuilt=prebuilt)
            self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
            self.assertFalse(self.path.exists())
        self.live_mounts()
        self.run.side_effect = None
        self.upgrade()
        switch("-doctor")
        with self.assertRaisesRegex(ValueError, "configuration path changed"):
            d.rollback()
        self.run.assert_not_called()
        d.start.assert_not_called()

    def test_prebuilt_tags_are_scoped_to_resolved_project_and_service(self):
        for mode, project in (("demo", "fp-preview"), ("live", "fp-prod")):
            config = {"name": project, "volumes": {"data": {"name": project+"_data"}},
                      "services": {"forgepilot": {"volumes": [DATA_MOUNT, CONFIG_MOUNT]}}}
            if mode == "live":
                config["services"]["runner"] = {"volumes": [CONFIG_MOUNT]}
            with patch.object(ops, "output", return_value=json.dumps(config).encode()):
                d = ops.Deployment(mode, ["-f", "compose.yaml"])
            self.assertEqual(d.image_tags(), {name:project+"-"+name for name in ops.SERVICES[mode]})
            self.assertEqual(d.volume, project+"_data")
            with patch.object(ops, "output", side_effect=[b"", b"{}", b"read-only"]) as get:
                self.assertEqual(d.initial_state(self.new), b"read-only")
            run = get.call_args.args
            self.assertIn("--pull=never", run)
            self.assertIn("--network=none", run)
            self.assertIn(f"type=volume,src={d.volume},dst={ops.DATA},readonly", run)
            self.assertIn(self.new, run)
            self.assertEqual(run[-1], f"{ops.DATA}/{mode}.json")

    def test_prebuilt_live_uses_only_composed_images_and_checks_offline_restores(self):
        self.prebuilt_fixture()
        d = self.d
        state = scan_receipt_snapshot("live")
        data = ops.restore_bytes(state, json.dumps(state).encode())
        d.initial_state.return_value = data
        d.prebuilt("up")
        self.assertEqual(d.initial_state.call_count, 2)
        api, runner, create = self.run.call_args_list
        once = (*d.compose, "-f", "-", "run", "--rm", "--no-deps", "-T", "--pull", "never")
        self.assertEqual(api.args, (*once, "forgepilot", "-doctor", "-listen", ":8080", "-config",
                                    ops.CONFIG, "-runner-socket", "/run/forgepilot/runner.sock"))
        self.assertEqual(runner.args, (*once, "runner", "-doctor", "-config", ops.CONFIG))
        self.assertEqual(runner.kwargs["data"], api.kwargs["data"])
        self.assertEqual(create.args, (*d.compose, "create", "--no-build", "--pull", "never", "--no-recreate"))
        self.probe.assert_any_call(self.new, "exec forgepilot -check-restore-review live", data)
        self.probe.assert_any_call(self.new, "exec forgepilot -check-scan-receipts live", data)
        d.start.assert_called_once_with(d.compose, recreate=False)

    def test_prebuilt_existing_install_and_missing_local_images_never_replaced(self):
        self.prebuilt_fixture()
        self.existing = b"previous-controller"
        with self.assertRaisesRegex(ValueError, "Existing deployment"):
            self.d.prebuilt("up")
        self.existing = b""
        for action in ("up", "doctor", "upgrade"):
            for name, tag in self.d.image_tags().items():
                def resolve(ref):
                    if ref == tag:
                        raise ops.subprocess.CalledProcessError(1, ["docker", "image", "inspect"])
                    return self.new
                with patch.object(ops, "image_id", side_effect=resolve), self.subTest(action=action, name=name), \
                        self.assertRaisesRegex(ValueError, "Local " + name):
                    self.d.prebuilt(action)
        self.run.assert_not_called()
        self.render.assert_not_called()
        self.d.initial_state.assert_not_called()
        self.d.start.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_prebuilt_existing_service_diagnostics(self):
        self.prebuilt_fixture()
        started = "2026-12-22T08:09:10.123456789Z"
        never = "0001-01-01T00:00:00Z"
        api = "forgepilot|False|running|" + started + "|healthy|live|files|project_data"
        runner = "runner|False|running|" + started + "|healthy|||"
        new_api = "forgepilot|False|created|" + never + "||live|files|project_data"
        new_runner = "runner|false|created|" + never + "||||"
        stopped = [s.replace("running", "exited") for s in (api, runner)]
        for rows, expected in [
            ([runner, api], ("running and healthy", "live upgrade --prebuilt --secrets")),
            ([new_api, new_runner], ("created but never started", "live down --secrets", "live up --prebuilt --secrets")),
            ([new_api, runner], ("never started", "Runner is running", "FORGEPILOT_PORT", "without prior data")),
            (stopped, ("stopped", "FORGEPILOT_DOCKER_GID", "compose.live.yaml -f compose.secrets.yaml start")),
            ([api, stopped[1]], ("part of the deployment", "live logs --secrets")),
            ([runner], ("part of the deployment", "live status --secrets")),
            ([api, runner.replace("healthy", "unhealthy")], ("not all healthy", "live logs --secrets")),
            ([api.replace("running", "restarting"), runner], ("could not be confirmed",)),
            ([new_api.replace(never, started), runner], ("could not be confirmed",)),
            ([api.replace("False", "True"), runner], ("could not be confirmed",)),
            ([api.replace("project_data", "private-marker"), runner], ("could not be confirmed",)),
            ([api.replace("live|files", "live|"), runner], ("could not be confirmed",)),
            ([api, api], ("could not be confirmed",)),
        ]:
            ids = [str(i + 1) * 64 for i in range(len(rows))]
            with self.subTest(rows=rows), patch.object(ops, "output", side_effect=[
                    "\n".join(ids).encode(), "\n".join(rows).encode()]) as get, self.assertRaises(ValueError) as err:
                self.d.prebuilt("up")
            message = str(err.exception)
            self.assertIn("Existing deployment", message)
            for term in expected:
                self.assertIn(term, message)
            self.assertEqual("upgrade" in message, "running and healthy" in expected)
            self.assertEqual(" down" in message, "never started" in message)
            self.assertNotIn("private-marker", message)
            self.assertNotIn("deployment.env", message)
            self.assertEqual(get.call_count, 2)
            first, second = get.call_args_list
            self.assertEqual(first.args, (*self.d.compose, "ps", "--all", "-q"))
            self.assertEqual(second.args[:5], ("docker", "inspect", "--type", "container", "-f"))
            self.assertEqual(second.args[6:], tuple(ids))
            for field in (".Config.Env", ".State.Error", ".State.Health.Log"):
                self.assertNotIn(field, second.args[5])
            self.assertEqual(second.kwargs, {"stderr": ops.subprocess.PIPE})
        self.run.assert_not_called()
        self.render.assert_not_called()
        self.d.initial_state.assert_not_called()
        self.d.start.assert_not_called()

    def test_prebuilt_status_uncertain_and_late_collision(self):
        self.prebuilt_fixture(live=False)
        cid = b"a" * 64
        failure = ops.subprocess.CalledProcessError(1, ["private-marker"], stderr=b"private-marker")
        for replies in ([failure], [cid, failure], [cid, b"private-marker"], [cid, b""], [b"--private-marker"]):
            with self.subTest(replies=replies), patch.object(ops, "output", side_effect=replies), \
                    self.assertRaisesRegex(ValueError, "could not be confirmed") as err:
                self.d.prebuilt("up")
            for text in ("private-marker", "upgrade", " down", " start"):
                self.assertNotIn(text, str(err.exception))
        self.run.assert_not_called()
        self.render.assert_not_called()
        self.d.initial_state.assert_not_called()
        # A second deployment appears only after the one-off doctor.
        original = ops.output

        def late(*args, **kwargs):
            if args[:4] == ("docker", "inspect", "--type", "container"):
                return b"forgepilot|False|created|0001-01-01T00:00:00Z||||project_data"
            return original(*args, **kwargs)

        def collision(image):
            self.existing = cid
            return b""

        self.d.initial_state.side_effect = collision
        with patch.object(ops, "output", side_effect=late), self.assertRaisesRegex(ValueError, "never started") as err:
            self.d.prebuilt("up")
        self.assertIn("sh scripts/deploy.sh demo up --prebuilt'", str(err.exception))
        self.assertNotIn("--secrets", str(err.exception))
        self.assertEqual(self.run.call_count, 1)
        self.assertIn("-doctor", self.run.call_args.args)
        self.d.start.assert_not_called()

    def test_prebuilt_refuses_implicit_build_pull_and_different_volume(self):
        self.prebuilt_fixture()
        for override in ({"build": {"context": "."}}, {"build": {}}, {"pull_policy": "always"}, {"image": "elsewhere"}):
            with patch.dict(self.merged["services"]["runner"], override), self.assertRaisesRegex(ValueError, "resolve"):
                self.d.prebuilt("up")
        self.merged["volumes"]["data"]["name"] = "another_data"
        with self.assertRaisesRegex(ValueError, "project or data volume changed"):
            self.d.prebuilt("up")
        self.render.side_effect = None
        self.render.return_value = Mock(returncode=1, stderr=b"private-example")
        with self.assertRaisesRegex(ValueError, "support !reset") as err:
            self.d.prebuilt("doctor")
        self.assertNotIn("private-example", str(err.exception))
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_prebuilt_bad_data_or_changed_candidate_stops_before_start(self):
        self.prebuilt_fixture()
        d = self.d
        for data in (b"{}", json.dumps({"mode":"live", "paused":False, "tasks":[]}).encode()):
            d.initial_state.return_value = data
            with self.assertRaises(ValueError):
                d.prebuilt("up")
        d.initial_state.return_value = json.dumps(scan_receipt_snapshot("live")).encode()
        self.probe.side_effect = self.reject_scan_receipts
        with self.assertRaisesRegex(ValueError, "receipt support"):
            d.prebuilt("up")
        d.initial_state.return_value = b""
        with patch.object(d, "local_images", side_effect=[self.images, {}]), self.assertRaisesRegex(ValueError, "changed"):
            d.prebuilt("up")
        self.assertFalse(any("create" in c.args for c in self.run.call_args_list))
        d.initial_state.side_effect = [b"", b"changed during preparation"]
        with self.assertRaisesRegex(ValueError, "data changed"):
            d.prebuilt("up")
        d.initial_state.side_effect = None
        self.mounted = "different_data"
        with self.assertRaisesRegex(ValueError, "data volume"):
            d.prebuilt("up")
        self.mounted = d.volume
        self.created["fresh-runner"] = self.old
        with self.assertRaisesRegex(ValueError, "Prepared service images"):
            d.prebuilt("up")
        d.start.assert_not_called()

    def test_prebuilt_upgrade_probes_before_stop_and_retains_backup_and_rollback(self):
        self.prebuilt_fixture()
        d = self.d
        d.initial_state.return_value = d.read_offline.return_value
        d.start = ops.Deployment.start
        d.prebuilt("upgrade")
        self.assertIsNone(d.switch_record())
        release = d.read_release()
        self.assertEqual(release["images"], {"forgepilot": self.old, "runner": "sha256:"+"3"*64})
        self.assertEqual(d.upgrade_backup(release)[0], d.read_offline.return_value)
        commands = [c.args for c in self.run.call_args_list if c.args[:2] == ("docker", "compose")]
        self.assertEqual([cmd[len(d.compose):][:3] for cmd in commands[:2]], [("-f", "-", "run")]*2)
        self.assertEqual(commands[2:], [(*d.compose, "stop"),
            (*d.compose, "create", "--no-build", "--pull", "never", "--force-recreate"),
            (*d.compose, "up", "-d", "--no-build", "--pull", "never", "--no-recreate",
             "--wait", "--wait-timeout", "120")])
        self.assertTrue(all("build" not in cmd and "pull" not in cmd for cmd in commands))
        self.running = self.new
        self.run.reset_mock()
        d.rollback()
        command = [*d.compose, "-f", "-"]
        data = self.run.call_args.kwargs["data"]
        services = {name: {"image": ops.rollback_tag(image)} for name, image in release["images"].items()}
        self.assertEqual(json.loads(data), {"services": services})
        self.assertEqual(self.run.call_args_list, [
            call(*d.compose, "stop"),
            call(*command, "create", "--no-build", "--pull", "never", "--force-recreate", data=data),
            call(*command, "up", "-d", "--no-build", "--pull", "never", "--no-recreate",
                 "--wait", "--wait-timeout", "120", data=data)])

    def test_rollback_cli_preserves_checkpoint_when_creation_fails(self):
        d = self.d
        d.compose += ["-f", "compose.yaml"]
        release = self.upgrade()
        self.running = None
        checkpoint = d.release.read_bytes()
        self.run.side_effect = ops.subprocess.CalledProcessError(1, "create")
        with patch.object(ops.os, "umask"), patch.object(ops.Deployment, "read_offline", d.read_offline), \
                self.assertRaises(ops.subprocess.CalledProcessError):
            ops.main("demo", "rollback", "", "-f", "compose.yaml")
        data = self.run.call_args.kwargs["data"]
        self.assertEqual(json.loads(data), {"services": {"forgepilot": {"image": ops.rollback_tag(self.old)}}})
        self.run.assert_called_once_with(*d.compose, "-f", "-", "create", "--no-build", "--pull", "never",
                                         "--force-recreate", data=data)
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.switch_record()["images"], release["images"])
        self.assertEqual(d.release.read_bytes(), checkpoint)
        self.assertEqual(d.upgrade_backup(release)[0], d.read_offline.return_value)
        with self.assertRaisesRegex(ValueError, "Unconfirmed"):
            d.restart_deployment()

    def test_rollback_rejects_changed_config_after_switch_marker(self):
        self.live_candidates()
        release = self.upgrade()
        d = self.d
        checkpoint = d.release.read_bytes()
        mark = d.mark_switch

        def edited(phase, images):
            mark(phase, images)
            if phase == "switching":
                d.config_bytes.return_value = b'{"mode":"live","workers":3}'

        d.mark_switch = edited
        with self.assertRaisesRegex(ValueError, "configuration changed before container creation"):
            d.rollback()
        self.run.assert_called_once_with(*d.compose, "stop")
        d.start.assert_not_called()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.switch_record()["images"], release["images"])
        self.assertEqual(d.release.read_bytes(), checkpoint)
        self.assertEqual(d.upgrade_backup(release)[0], d.read_offline.return_value)

    def test_rollback_rechecks_prepared_services_before_start(self):
        self.live_candidates()
        release = self.upgrade()
        d = self.d
        images = release["images"]
        checkpoint = d.release.read_bytes()
        original = d.containers.return_value
        config = d.config_bytes.return_value
        raw = d.read_offline.return_value
        inspect = ops.output
        for fault, error in (("controller", "Prepared service images"), ("runner", "Prepared service images"),
                             ("volume", "Unexpected data volume"), ("project", "Compose project"),
                             ("config", "configuration changed before startup"), ("state", "data changed"),
                             ("tag", "Rollback image ID changed")):
            d.containers.return_value = original
            d.config_bytes.return_value = config
            d.initial_state = Mock(return_value=raw)
            self.composed["name"] = d.project
            self.mounted = d.volume
            self.run.reset_mock()
            changed = False

            def docker(*args, stderr=None):
                if fault == "tag" and changed and args[-1] == ops.rollback_tag(images["runner"]):
                    return self.new.encode()
                return inspect(*args, stderr=stderr)

            def create(*args, **kwargs):
                nonlocal changed
                if "create" not in args:
                    return
                self.assertEqual(d.switch_record()["phase"], "switching")
                self.assertEqual(d.switch_record()["images"], images)
                d.containers.return_value = self.prepared
                self.created = {cid: images[name] for name, cid in self.prepared.items()}
                changed = True
                if fault in ("controller", "runner"):
                    name = "forgepilot" if fault == "controller" else fault
                    self.created[self.prepared[name]] = self.images[name]
                elif fault == "volume":
                    self.mounted = "other_data"
                elif fault == "project":
                    self.composed["name"] = "other_project"
                elif fault == "config":
                    d.config_bytes.return_value = config + b" "
                elif fault == "state":
                    d.initial_state.return_value = raw + b" "

            self.run.side_effect = create
            with self.subTest(fault=fault), patch.object(ops, "output", docker):
                with self.assertRaisesRegex(ValueError, error):
                    d.rollback()
                self.assertTrue(changed)
                self.assertFalse(any("up" in c.args for c in self.run.call_args_list))
                d.start.assert_not_called()
                self.assertEqual(d.switch_record()["phase"], "switching")
                self.assertEqual(d.release.read_bytes(), checkpoint)
                self.assertEqual(d.upgrade_backup(release)[0], raw)
                with self.assertRaisesRegex(ValueError, "Unconfirmed"):
                    d.restart_deployment()

    def test_rollback_requires_the_prepared_containers_after_start(self):
        self.live_candidates()
        release = self.upgrade()
        d = self.d
        checkpoint = d.release.read_bytes()

        def changed(*args, **kwargs):
            # Even another controller with the correct image ID cannot prove
            # it is the one whose configuration and volume were checked.
            self.created["replacement"] = release["images"]["forgepilot"]
            d.containers.return_value = dict(self.prepared, forgepilot="replacement")

        d.start.side_effect = changed
        with self.assertRaisesRegex(ValueError, "Deployment changed during startup"):
            d.rollback()
        d.start.assert_called_once()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.release.read_bytes(), checkpoint)

    def active_pair(self):
        """Upgrade A to B and switch back, leaving both project tags at B."""
        self.prebuilt_fixture()
        d = self.d
        d.initial_state.return_value = d.read_offline.return_value
        d.prebuilt("upgrade")
        checkpoint = d.release.read_bytes()
        previous = d.read_release()["images"]
        self.assertNotEqual(self.images, previous)

        def rollback(command, data, *, recreate):
            self.assertFalse(recreate)
            self.assertEqual(command, [*d.compose, "-f", "-"])
            for name, image in previous.items():
                self.assertEqual(json.loads(data)["services"][name], {"image": ops.rollback_tag(image)})
                self.assertEqual(self.created[self.prepared[name]], image)

        d.start = rollback
        d.rollback()
        self.assertEqual(d.release.read_bytes(), checkpoint)
        self.assertEqual(d.switch_record()["phase"], "active")
        self.assertEqual(d.switch_record()["images"], previous)
        self.assertEqual(d.local_images(), self.images)
        d.start = ops.Deployment.start
        d.containers.return_value = {"forgepilot": "container", "runner": "runner-container"}
        self.run.reset_mock()
        self.render.reset_mock()
        return previous

    def test_active_rollback_pins_both_services_for_offline_restart_and_reload(self):
        previous = self.active_pair()
        d = self.d
        selection = d.switch_path.read_bytes()
        for name, image in previous.items():
            self.merged["services"][name]["image"] = ops.rollback_tag(image)
        inspect = ops.output

        def unavailable(*args, stderr=None):
            # Both project tags may even have been removed after rollback.
            if args[-1] in d.image_tags().values():
                self.fail("active rollback used the project tag")
            return inspect(*args, stderr=stderr)

        with patch.object(ops, "output", unavailable):
            for action in ("doctor", "reload", "up"):
                self.run.reset_mock()
                if action == "reload":
                    d.reload()
                else:
                    d.prebuilt(action)
                ops_seen = []
                for call in self.run.call_args_list:
                    if call.args[-1] == "stop":
                        self.assertEqual(action, "reload")
                        continue
                    self.assertEqual(call.args[:len(d.compose)+2], (*d.compose, "-f", "-"))
                    ops_seen.append(call.args[len(d.compose)+2])
                    for image in previous.values():
                        self.assertIn(ops.rollback_tag(image).encode(), call.kwargs["data"])
                self.assertEqual(ops_seen, ["run", "run"] + ([] if action == "doctor" else ["create", "up"]))
                self.assertEqual(d.switch_path.read_bytes(), selection)

    def test_active_rollback_rejects_missing_data_or_unverified_pin(self):
        previous = self.active_pair()
        d = self.d
        record = d.switch_record()
        for key, value in (("volume", "other"), ("secrets", False), ("mode", "demo"), ("project", "other"),
                           ("phase", "unknown"), ("images", {"forgepilot": self.old}),
                           ("images", dict(previous, runner="not-a-digest"))):
            d.switch_path.write_text(json.dumps(dict(record, **{key: value})))
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "rollback selection"):
                d.prebuilt("up")
        d.switch_path.write_text(json.dumps(record))
        with patch.object(ops, "image_id", return_value=self.new), self.assertRaisesRegex(ValueError, "missing or changed"):
            d.reload()
        with patch.object(ops, "image_id", side_effect=ops.subprocess.CalledProcessError(1, "inspect")), \
                self.assertRaisesRegex(ValueError, "missing or changed"):
            d.prebuilt("up")
        self.run.assert_not_called()
        for name, image in previous.items():
            self.merged["services"][name]["image"] = ops.rollback_tag(image)
        d.initial_state.return_value = b""
        with self.assertRaisesRegex(ValueError, "state missing"):
            d.prebuilt("up")
        self.assertFalse(any("create" in call.args for call in self.run.call_args_list))

    def test_active_rollback_clears_only_after_verified_source_switch(self):
        previous = self.active_pair()
        d = self.d
        for name, image in self.images.items():
            self.created[self.prepared[name]] = image
        # The compose command says success, but the runner now uses A.
        def wrong_pair(*args, **kwargs):
            if "create" in args:
                d.containers.return_value = self.prepared
            if "up" in args:
                self.created[self.prepared["runner"]] = previous["runner"]
        self.run.side_effect = wrong_pair
        with self.assertRaisesRegex(ValueError, "not confirmed"):
            d.source_up()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.run.reset_mock()
        for action in (lambda: d.prebuilt("up"), lambda: d.prebuilt("doctor"), d.reload):
            with self.assertRaisesRegex(ValueError, "Unconfirmed"):
                action()
        self.run.assert_not_called()
        with self.assertRaisesRegex(ValueError, "Running images differ"):
            d.source_up()
        self.run.assert_not_called()
        self.run.side_effect = None
        for name, image in self.images.items():
            self.created[self.prepared[name]] = image
        d.source_up()
        self.assertFalse(d.switch_path.exists())
        self.assertEqual(d.local_images(), self.images)

    def test_active_rollback_explicit_prebuilt_upgrade_selects_staged_images(self):
        previous = self.active_pair()
        d = self.d
        for name, image in self.images.items():
            self.created[self.prepared[name]] = image
        d.prebuilt("upgrade")
        self.assertFalse(d.switch_path.exists())
        self.assertEqual(d.read_release()["images"], previous)
        self.assertEqual(d.attached_images(d.containers()), self.images)

    def interrupted_first_upgrade(self, prebuilt, failure, *, migration=False):
        self.prebuilt_fixture()
        d = self.d
        d.initial_state = d.read_offline
        if migration:
            self.change(mode="live", schema_version=ops.CURRENT_SCHEMA-1, tasks=[])
        previous = d.attached_images(d.containers())
        before = d.current.return_value
        self.assertIsNone(d.switch_record())

        def start(*args, **kwargs):
            self.assertEqual(d.switch_record()["phase"], "switching")
            self.assertEqual(d.switch_record()["images"], self.images)
            self.assertEqual(d.read_release()["images"], previous)
            if migration:
                self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[])
            raise failure

        d.start.side_effect = start
        with self.assertRaises(type(failure)):
            d.upgrade(prebuilt=prebuilt)
        d.start.assert_called_once()
        self.assertEqual(d.attached_images(d.containers()), self.images)
        release = d.read_release()
        self.assertEqual(d.upgrade_backup(release)[0], before)
        files = {p: p.read_bytes() for p in self.path.iterdir()}
        self.run.reset_mock()
        d.current.reset_mock()
        d.containers.reset_mock()
        for retry in (d.upgrade, lambda: d.prebuilt("upgrade"), d.reload, lambda: d.prebuilt("up")):
            with self.assertRaisesRegex(ValueError, "Unconfirmed.*rollback"):
                retry()
        self.run.assert_not_called()
        d.current.assert_not_called()
        d.containers.assert_not_called()
        self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, files)
        d.start = ops.Deployment.start
        return previous

    def test_first_prebuilt_upgrade_timeout_keeps_original_rollback_even_on_retry(self):
        previous = self.interrupted_first_upgrade(True, ops.subprocess.CalledProcessError(1, "up --wait"))
        d = self.d
        checkpoint = d.release.read_bytes()
        # A failed recovery can itself be retried with the existing marker.
        with patch.object(d, "start", side_effect=OSError("interrupted rollback")), self.assertRaises(OSError):
            d.rollback()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.switch_record()["images"], previous)
        d.rollback()
        self.assertEqual(d.release.read_bytes(), checkpoint)
        self.assertEqual(d.switch_record()["phase"], "active")
        self.assertEqual(d.attached_images(d.containers()), previous)

    def test_first_source_upgrade_interruption_keeps_same_schema_rollback(self):
        previous = self.interrupted_first_upgrade(False, KeyboardInterrupt())
        self.d.rollback()
        self.assertEqual(self.d.switch_record()["images"], previous)
        self.assertEqual(self.d.attached_images(self.d.containers()), previous)

    def test_first_upgrade_interrupted_after_migration_keeps_exact_legacy_restore(self):
        previous = self.interrupted_first_upgrade(False, KeyboardInterrupt(), migration=True)
        d = self.d
        release = d.read_release()
        self.running = None
        with self.assertRaisesRegex(ValueError, "Schema mismatch.*legacy-restore"):
            d.rollback()
        d.offline = Mock(return_value=["mock"])

        def restore_or_create(*args, data=None):
            if args[0] == "mock":
                d.read_offline.return_value = data
            else:
                self.recreate(*args, data=data)

        self.run.side_effect = restore_or_create
        d.restore(Path(release["backup"]), legacy=True)
        restored = ops.snapshot(d.read_offline.return_value, "live")
        self.assertEqual(restored["restore_review"]["source_sha256"], release["backup_sha256"])
        self.assertEqual(d.switch_record()["phase"], "switching")
        d.rollback()
        self.assertEqual(d.read_release(), release)
        self.assertEqual(d.switch_record()["phase"], "active")
        self.assertEqual(d.attached_images(d.containers()), previous)

    def test_first_upgrade_guard_write_failure_is_before_launch(self):
        self.prebuilt_fixture()
        d = self.d
        d.initial_state = d.read_offline
        previous = d.attached_images(d.containers())
        with patch.object(d, "mark_switch", side_effect=OSError("disk full")), self.assertRaises(OSError):
            d.prebuilt("upgrade")
        d.start.assert_not_called()
        self.assertIsNone(d.switch_record())
        self.assertEqual(d.read_release()["images"], previous)
        self.running = None
        d.rollback()
        self.assertEqual(d.attached_images(d.containers()), previous)

    def interrupted_upgrade(self, mixed):
        previous = self.active_pair()
        d = self.d
        for name, image in self.images.items():
            self.created[self.prepared[name]] = image

        def switch(*args, **kwargs):
            if "create" in args:
                d.containers.return_value = self.prepared
            if "up" in args:
                if not mixed:
                    raise ops.subprocess.CalledProcessError(1, "up --wait")
                self.created[self.prepared["runner"]] = previous["runner"]

        self.run.side_effect = switch
        with patch.object(ops, "write_private", wraps=ops.write_private) as writes:
            if mixed:
                with self.assertRaisesRegex(ValueError, "not confirmed"):
                    d.prebuilt("upgrade")
            else:
                with self.assertRaises(ops.subprocess.CalledProcessError):
                    d.prebuilt("upgrade")
        self.assertEqual([call.args[0] for call in writes.call_args_list if call.args[0] in (d.switch_path, d.release)],
                         [d.switch_path, d.release])
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.read_release()["images"], previous)
        before = {p: p.read_bytes() for p in self.path.iterdir()}
        self.run.reset_mock()
        d.current.reset_mock()
        d.containers.reset_mock()
        for prebuilt in (False, True):
            with self.assertRaisesRegex(ValueError, "Unconfirmed.*rollback"):
                d.upgrade(prebuilt=prebuilt)
        d.current.assert_not_called()
        d.containers.assert_not_called()
        self.run.assert_not_called()
        self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, before)

    def test_active_rollback_wait_failure_protects_checkpoint_from_next_upgrade(self):
        self.interrupted_upgrade(mixed=False)

    def test_active_rollback_mixed_services_protect_checkpoint_from_next_upgrade(self):
        self.interrupted_upgrade(mixed=True)

    def test_active_rollback_checks_both_attached_images_before_build_and_stop(self):
        previous = self.active_pair()
        d = self.d
        mixed = dict(previous, runner=self.images["runner"])
        before = {p: p.read_bytes() for p in self.path.iterdir()}
        for prebuilt in (False, True):
            for responses in ([mixed], [previous, mixed]):
                self.run.reset_mock()
                with self.subTest(prebuilt=prebuilt, drift=len(responses)), \
                        patch.object(d, "attached_images", side_effect=responses), \
                        self.assertRaisesRegex(ValueError, "rollback"):
                    d.upgrade(prebuilt=prebuilt)
                if len(responses) == 1:
                    self.run.assert_not_called()
                self.assertFalse(any("stop" in call.args for call in self.run.call_args_list))
                self.assertEqual({p: p.read_bytes() for p in self.path.iterdir()}, before)

    def test_active_rollback_interrupted_writes_do_not_destroy_previous_checkpoint(self):
        self.active_pair()
        d = self.d
        before = d.release.read_bytes()
        save = ops.write_private
        for failure, phase in ((d.switch_path, "active"), (d.release, "switching")):
            def interrupt(path, raw):
                if path == failure:
                    raise OSError("disk full")
                save(path, raw)

            self.run.reset_mock()
            with patch.object(ops, "write_private", side_effect=interrupt), self.assertRaises(OSError):
                d.prebuilt("upgrade")
            self.assertEqual(d.release.read_bytes(), before)
            self.assertEqual(d.switch_record()["phase"], phase)
            self.assertFalse(any("create" in call.args or "up" in call.args for call in self.run.call_args_list))

    def test_active_rollback_offline_source_switch_requires_readable_idle_state(self):
        previous = self.active_pair()
        d = self.d
        self.running = None
        raw = d.initial_state.return_value
        for phase, images in (("active", previous), ("switching", self.images)):
            d.mark_switch(phase, images)
            before = d.switch_path.read_bytes()
            for invalid in (b"", b"{}", json.dumps(dict(json.loads(raw), paused=False)).encode(),
                            json.dumps(dict(json.loads(raw), tasks=[{"id": "abc", "status": "running"}])).encode()):
                d.initial_state.return_value = invalid
                with self.assertRaises(ValueError):
                    d.source_up()
                self.assertEqual(d.switch_path.read_bytes(), before)
            d.initial_state.return_value = raw
            with patch.object(ops, "validate_image", side_effect=ValueError("image rejected")), \
                    self.assertRaisesRegex(ValueError, "image rejected"):
                d.source_up()
            self.assertEqual(d.switch_path.read_bytes(), before)
        self.run.assert_not_called()
        for name, image in self.images.items():
            self.created[self.prepared[name]] = image
        d.source_up()
        self.assertFalse(d.switch_path.exists())
        self.assertEqual(d.attached_images(d.containers()), self.images)

    def test_active_rollback_online_source_switch_checks_pause_and_state_drift(self):
        self.active_pair()
        d = self.d
        selection = d.switch_path.read_bytes()
        raw = d.current.return_value
        d.current.return_value = json.dumps(dict(json.loads(raw), paused=False)).encode()
        with self.assertRaisesRegex(ValueError, "Pause scheduling"):
            d.source_up()
        self.run.assert_not_called()
        d.current.return_value = raw
        d.initial_state.return_value = raw + b" "
        with self.assertRaisesRegex(ValueError, "State changed"):
            d.source_up()
        self.run.assert_called_once_with(*d.compose, "stop")
        self.assertEqual(d.switch_path.read_bytes(), selection)

    def test_active_rollback_unconfirmed_switch_never_authorizes_an_implicit_start(self):
        self.prebuilt_fixture()
        d = self.d
        d.initial_state.return_value = d.read_offline.return_value
        d.prebuilt("upgrade")
        d.start.side_effect = ops.subprocess.CalledProcessError(1, "up")
        with self.assertRaises(ops.subprocess.CalledProcessError):
            d.rollback()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.run.reset_mock()
        with self.assertRaisesRegex(ValueError, "Unconfirmed"):
            d.prebuilt("up")
        self.run.assert_not_called()
        # A successful command returning the wrong pair is still unsafe.
        def mismatched(*args, **kwargs):
            self.created[self.prepared["runner"]] = self.images["runner"]

        d.start.side_effect = mismatched
        with self.assertRaisesRegex(ValueError, "not confirmed"):
            d.rollback()
        self.assertEqual(d.switch_record()["phase"], "switching")

    def test_active_rollback_offline_restore_uses_selected_controller(self):
        previous = self.active_pair()
        d = self.d
        with patch.object(ops.Deployment, "restore", autospec=True) as restore, \
                patch.object(ops, "Deployment", return_value=d), patch.object(ops.os, "umask"):
            ops.main("live", "restore", "snapshot")
            self.assertEqual(restore.call_args.args[0].helper, ops.rollback_tag(previous["forgepilot"]))
            ops.main("live", "legacy-restore", "checkpoint")
            self.assertIs(restore.call_args.args[0], d)
            d.mark_switch("switching", previous)
            ops.main("live", "restore", "snapshot")
            self.assertIs(restore.call_args.args[0], d)
        self.assertEqual(d.switch_record()["phase"], "switching")

    def test_prebuilt_upgrade_doctor_and_state_failures_keep_running_container(self):
        self.prebuilt_fixture()
        self.path.mkdir()
        self.d.release.write_bytes(b"previous")
        for failure in ("unpaused", "volume", "runner", "doctor", "receipt"):
            self.run.reset_mock()
            self.mounted = "wrong_volume" if failure == "volume" else self.d.volume
            self.probe.side_effect = self.reject_scan_receipts if failure == "receipt" else self.inspect
            self.d.current.return_value = json.dumps(dict(scan_receipt_snapshot("live"),
                                                         paused=failure != "unpaused")).encode()
            def interrupt(*args, **kwargs):
                if "-doctor" in args and "runner" in args:
                    if failure == "doctor":
                        raise ops.subprocess.CalledProcessError(1, args)
                    if failure == "runner":
                        self.candidate_runner = self.old
            self.run.side_effect = interrupt
            with self.subTest(failure=failure), self.assertRaises((ValueError, ops.subprocess.CalledProcessError)):
                self.d.prebuilt("upgrade")
            self.assertFalse(any("stop" in c.args or "create" in c.args for c in self.run.call_args_list))
            self.d.start.assert_not_called()
            self.d.read_offline.assert_not_called()
            self.assertEqual(list(self.path.iterdir()), [self.d.release])
            self.assertEqual(self.d.release.read_bytes(), b"previous")

    def test_prebuilt_upgrade_keeps_checkpoint_if_tag_changes_after_shutdown(self):
        self.prebuilt_fixture()
        def retag(*args, **kwargs):
            if args[-1] == "stop":
                self.candidate_runner = self.old
        self.run.side_effect = retag
        with self.assertRaisesRegex(ValueError, "runner image changed"):
            self.d.prebuilt("upgrade")
        self.assertEqual(self.d.upgrade_backup(self.d.read_release())[0], self.d.read_offline.return_value)
        self.assertFalse(any("create" in c.args for c in self.run.call_args_list))
        self.d.start.assert_not_called()

    def reload_fixture(self):
        checks = self.live_candidates()
        self.running = self.new
        self.candidate_runner = ops.output("runner-container").decode()
        self.d.volume = self.mounted = "project_data"
        self.prepared = {"forgepilot": "fresh-api", "runner": "fresh-runner"}
        self.loaded = {"fresh-api": self.new, "fresh-runner": self.candidate_runner}
        inspect = ops.output

        def inspect_reload(*args, stderr=None):
            if ".Mounts" in args[-2]:
                return f"volume {self.mounted} true".encode()
            if args[-1] in self.loaded:
                return self.loaded[args[-1]].encode()
            return inspect(*args, stderr=stderr)

        self.fake("output", inspect_reload)
        return checks

    def test_reload_recreates_both_running_images_and_preserves_rollback_record(self):
        checks = self.reload_fixture()
        self.path.mkdir()
        self.d.release.write_bytes(b"previous")
        self.d.start = ops.Deployment.start
        def recreate(*args, **kwargs):
            if "--force-recreate" in args:
                self.d.containers.return_value = self.prepared
        self.run.side_effect = recreate
        self.d.reload()
        self.assertEqual([c.args for c in self.run.call_args_list],
                         [*checks, (*self.d.compose, "stop"),
                          (*self.d.compose, "create", "--no-build", "--pull", "never", "--force-recreate"),
                          (*self.d.compose, "up", "-d", "--no-build", "--pull", "never",
                           "--no-recreate", "--wait", "--wait-timeout", "120")])
        self.d.containers.assert_any_call(created=True)
        self.assertEqual(self.d.read_offline.call_count, 2)
        self.assertEqual(list(self.path.iterdir()), [self.d.release])
        self.assertEqual(self.d.release.read_bytes(), b"previous")

    def test_reload_refuses_drift_or_failed_preflight_before_recreation(self):
        self.reload_fixture()
        runner = self.candidate_runner
        for failure in ("controller-tag", "runner-tag", "unpaused", "active", "doctor", "resumed", "config", "retag"):
            self.run.reset_mock()
            self.running = self.old if failure == "controller-tag" else self.new
            self.candidate_runner = self.new if failure == "runner-tag" else runner
            self.d.config_bytes.return_value = b'{"mode":"live"}'
            self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, paused=failure != "unpaused",
                        tasks=[{"id": "abc", "status": "running"}] if failure == "active" else [])
            def change_during_check(*args):
                if "-doctor" not in args:
                    return
                if failure == "doctor":
                    raise ops.subprocess.CalledProcessError(1, args)
                if failure == "resumed":
                    self.change(mode="live", paused=False)
                if failure == "config":
                    self.d.config_bytes.return_value = b'{"mode":"live","workers":3}'
                if failure == "retag":
                    self.candidate_runner = self.old
            self.run.side_effect = change_during_check
            with self.subTest(failure=failure), self.assertRaises((ValueError, ops.subprocess.CalledProcessError)):
                self.d.reload()
            self.d.start.assert_not_called()
            self.assertTrue(all("-doctor" in c.args for c in self.run.call_args_list))
            self.assertFalse(self.path.exists())

    def test_reload_rejects_a_reused_container(self):
        self.reload_fixture()
        with self.assertRaisesRegex(ValueError, "reused"):
            self.d.reload()
        self.d.start.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_reload_checks_container_status_before_start(self):
        d = self.d
        with patch.object(ops, "output", side_effect=[b"fresh-api", b"created", b'["-listen",":8080"]',
                                                      b"/var/lib/forgepilot\n"]) as inspect:
            self.assertEqual(ops.Deployment.containers(d, created=True), {"forgepilot": "fresh-api"})
            self.assertEqual(inspect.call_args_list[0].args, (*d.compose, "ps", "--all", "-q", "forgepilot"))
        for status in (b"running", b"exited"):
            with patch.object(ops, "output", side_effect=[b"fresh-api", status]), self.assertRaisesRegex(ValueError, "created"):
                ops.Deployment.containers(d, created=True)

    def test_reload_rechecks_stopped_state_images_and_mount_before_start(self):
        self.reload_fixture()
        original = self.d.containers.return_value
        valid = self.d.current.return_value
        runner = self.candidate_runner
        for failure, expected in (("resumed", "Pause scheduling"), ("modified", "State changed"),
                                  ("retag", "image differs"), ("old-volume", "Unexpected data volume"),
                                  ("wrong-volume", "Unexpected data volume"), ("new-api", "Prepared images"),
                                  ("new-runner", "Prepared images"), ("late-edit", "State changed")):
            self.run.reset_mock()
            self.d.containers.return_value = original
            self.d.read_offline.return_value = valid
            self.candidate_runner = runner
            self.loaded = {"fresh-api": self.new, "fresh-runner": runner}
            self.mounted = "replaced_data" if failure == "old-volume" else self.d.volume

            def on_switch(*args, **kwargs):
                if args[-1] == "stop":
                    if failure in ("resumed", "modified"):
                        changed = {"paused": False} if failure == "resumed" else {"today_tasks": 2}
                        self.d.read_offline.return_value = json.dumps(dict(json.loads(valid), **changed)).encode()
                    if failure == "retag":
                        self.candidate_runner = self.old
                if "--force-recreate" in args:
                    self.d.containers.return_value = self.prepared
                    if failure == "wrong-volume":
                        self.mounted = "replaced_data"
                    if failure in ("new-api", "new-runner"):
                        self.loaded[failure.replace("new-", "fresh-")] = self.old
                    if failure == "late-edit":
                        self.d.read_offline.return_value = valid + b"\n"

            self.run.side_effect = on_switch
            with self.subTest(failure=failure), self.assertRaisesRegex(ValueError, expected):
                self.d.reload()
            self.d.start.assert_not_called()
            if failure in ("resumed", "modified", "retag", "old-volume"):
                self.assertFalse(any("--force-recreate" in c.args for c in self.run.call_args_list))
            self.assertFalse(self.path.exists())

    def test_upgrade_doctors_use_built_services_and_rollback_skips_doctors(self):
        checks = self.live_candidates()
        self.prepared_fixture()
        self.d.upgrade()
        compose = self.d.compose
        commands = [c.args for c in self.run.call_args_list if c.args[:2] == ("docker", "compose")]
        self.assertEqual(commands, [(*compose, "build"), *checks, (*compose, "stop"),
                                    (*compose, "create", "--no-build", "--pull", "never", "--force-recreate")])
        self.d.containers.assert_any_call(created=True)
        self.d.start.assert_called_once_with(compose, recreate=False)
        self.d.start.reset_mock()
        self.run.reset_mock()
        self.running = self.new
        self.d.rollback()
        self.assert_rollback_start()

    def test_source_demo_upgrade_checks_prepared_image_before_start(self):
        self.prepared_fixture()
        d = self.d
        d.start = ops.Deployment.start
        d.upgrade()
        self.assertIsNone(d.switch_record())
        commands = [c.args for c in self.run.call_args_list if c.args[:2] == ("docker", "compose")]
        self.assertEqual(commands, [
            (*d.compose, "build"),
            (*d.compose, "run", "--rm", "--no-deps", "-T", "--pull", "never",
             "forgepilot", "-doctor", "-listen", ":8080"),
            (*d.compose, "stop"),
            (*d.compose, "create", "--no-build", "--pull", "never", "--force-recreate"),
            (*d.compose, "up", "-d", "--no-build", "--pull", "never", "--no-recreate",
             "--wait", "--wait-timeout", "120")])
        d.containers.assert_any_call(created=True)
        self.assertEqual(d.upgrade_backup(d.read_release())[0], self.raw)

    def test_source_upgrade_rechecks_prepared_services_before_start(self):
        self.live_candidates()
        self.prepared_fixture()
        d = self.d
        original = d.containers.return_value
        config = d.config_bytes.return_value
        raw = d.read_offline.return_value
        runner = self.candidate_runner
        for failure, expected in (("tag", "images changed"), ("controller", "images changed"),
                                  ("runner", "images changed"), ("volume", "Unexpected data volume"),
                                  ("config", "configuration changed"), ("state", "data changed"),
                                  ("project", "Compose project"), ("before-create", "configuration changed")):
            self.run.reset_mock()
            d.containers.return_value = original
            d.config_bytes.return_value = config
            d.read_offline.return_value = raw
            self.mounted = d.volume
            self.composed["name"] = d.project
            self.candidate_runner = runner
            self.created = {cid: self.images[name] for name, cid in self.prepared.items()}

            def change(*args, **kwargs):
                if args[-1] == "stop" and failure == "before-create":
                    d.config_bytes.return_value = config + b" "
                if "create" not in args:
                    return
                d.containers.return_value = self.prepared
                if failure == "tag":
                    self.candidate_runner = self.old
                elif failure in ("controller", "runner"):
                    name = "forgepilot" if failure == "controller" else "runner"
                    self.created[self.prepared[name]] = self.old
                elif failure == "volume":
                    self.mounted = "other_data"
                elif failure == "config":
                    d.config_bytes.return_value = config + b" "
                elif failure == "state":
                    d.read_offline.return_value = raw + b" "
                elif failure == "project":
                    self.composed["name"] = "different_project"

            self.run.side_effect = change
            with self.subTest(failure=failure), self.assertRaisesRegex(ValueError, expected):
                d.upgrade()
            self.run.assert_any_call(*d.compose, "stop")
            self.assertEqual(any("create" in c.args for c in self.run.call_args_list), failure != "before-create")
            d.start.assert_not_called()
            self.assertIsNone(d.switch_record())
            release = d.read_release()
            self.assertEqual(release["images"], {"forgepilot": self.old, "runner": "sha256:" + "3"*64})
            self.assertEqual(release["config_sha256"], ops.digest(config))
            self.assertEqual(d.upgrade_backup(release)[0], raw)

    def test_source_upgrade_confirms_running_pair_before_success(self):
        self.live_candidates()
        self.prepared_fixture()
        d = self.d
        original = d.containers.return_value
        config = d.config_bytes.return_value
        for failure in ("containers", "mounted-config", "runner"):
            d.start.reset_mock()
            d.containers.return_value = original
            d.config_bytes.return_value = config
            self.created = {cid: self.images[name] for name, cid in self.prepared.items()}

            def start(*args, **kwargs):
                if failure == "containers":
                    d.containers.return_value = original
                elif failure == "mounted-config":
                    d.config_bytes.return_value = config + b" "
                else:
                    self.created[self.prepared["runner"]] = self.old

            d.start.side_effect = start
            with self.subTest(failure=failure), patch("builtins.print") as messages, \
                    self.assertRaisesRegex(ValueError, "not confirmed|changed during startup"):
                d.upgrade()
            d.start.assert_called_once_with(d.compose, recreate=False)
            self.assertFalse(any("Upgrade healthy" in str(c) for c in messages.call_args_list))
            self.assertEqual(d.upgrade_backup(d.read_release())[0], d.read_offline.return_value)
            self.assertEqual(d.switch_record()["phase"], "switching")
            # Preserve the evidence and give the next independent fault a fresh deployment.
            d.switch_path.rename(self.path / (failure + "-switch.json"))

    def test_source_upgrade_rechecks_edits_during_stopped_data_probe(self):
        self.live_candidates()
        self.prepared_fixture()
        d = self.d
        original = d.containers.return_value
        config = d.config_bytes.return_value
        runner = self.candidate_runner
        for field, expected in (("config", "configuration changed"), ("runner", "images changed")):
            d.containers.return_value = original
            d.config_bytes.return_value = config
            self.candidate_runner = runner

            def inspect(image):
                self.assertEqual(image, self.new)
                if field == "config":
                    d.config_bytes.return_value = config + b" "
                else:
                    self.candidate_runner = self.old
                return d.read_offline.return_value

            d.initial_state = Mock(side_effect=inspect)
            with self.subTest(field=field), self.assertRaisesRegex(ValueError, expected):
                d.upgrade()
            d.initial_state.assert_called_once_with(self.new)
            d.start.assert_not_called()
            self.assertEqual(d.upgrade_backup(d.read_release())[0], d.read_offline.return_value)

    def test_source_upgrade_after_rollback_requires_verified_running_pair(self):
        previous = self.active_pair()
        d = self.d
        self.created = {cid: self.images[name] for name, cid in self.prepared.items()}
        recreate = self.run.side_effect

        def check_guard(*args, **kwargs):
            if "create" in args or "up" in args:
                self.assertEqual(d.switch_record()["phase"], "switching")
                self.assertEqual(d.read_release()["images"], previous)
            recreate(*args, **kwargs)

        self.run.side_effect = check_guard
        d.upgrade()
        self.run.assert_any_call(*d.compose, "build")
        self.run.assert_any_call(*d.compose, "create", "--no-build", "--pull", "never", "--force-recreate")
        self.assertFalse(d.switch_path.exists())
        self.assertEqual(d.read_release()["images"], previous)
        self.assertEqual(d.attached_images(d.containers()), self.images)

    def test_source_upgrade_with_active_rollback_keeps_guard_on_wrong_prepared_runner(self):
        previous = self.active_pair()
        d = self.d
        self.created[self.prepared["forgepilot"]] = self.images["forgepilot"]
        # The prepared runner still uses the old image.
        with self.assertRaisesRegex(ValueError, "images changed"):
            d.upgrade()
        self.assertEqual(d.switch_record()["phase"], "switching")
        self.assertEqual(d.read_release()["images"], previous)
        self.assertEqual(d.upgrade_backup(d.read_release())[0], d.read_offline.return_value)
        self.assertFalse(any("up" in c.args for c in self.run.call_args_list))
        self.run.reset_mock()
        with self.assertRaisesRegex(ValueError, "Unconfirmed"):
            d.upgrade()
        self.run.assert_not_called()

    def test_failed_candidate_doctor_preserves_running_services_and_previous_checkpoint(self):
        checks = self.live_candidates()
        self.path.mkdir()
        self.d.release.write_bytes(b"previous")
        for index, failing in enumerate(checks):
            def reject(*args):
                if args == failing:
                    raise ops.subprocess.CalledProcessError(1, args)

            self.run.reset_mock()
            self.run.side_effect = reject
            with self.subTest(service=failing[failing.index("-doctor")-1]), \
                    self.assertRaises(ops.subprocess.CalledProcessError):
                self.d.upgrade()
            commands = [c.args for c in self.run.call_args_list if c.args[:2] == ("docker", "compose")]
            self.assertEqual(commands, [(*self.d.compose, "build"), *checks[:index+1]])
            self.d.start.assert_not_called()
            self.d.read_offline.assert_not_called()
            self.assertEqual(list(self.path.iterdir()), [self.d.release])
            self.assertEqual(self.d.release.read_bytes(), b"previous")

    def test_demo_doctor_failure_never_reaches_stop(self):
        def reject(*args):
            if "-doctor" in args:
                raise ops.subprocess.CalledProcessError(1, args)
        self.run.side_effect = reject
        with self.assertRaises(ops.subprocess.CalledProcessError):
            self.d.upgrade()
        self.assertEqual(self.run.call_args.args, (*self.d.compose, "run", "--rm", "--no-deps", "-T",
                                                  "--pull", "never", "forgepilot", "-doctor", "-listen", ":8080"))
        self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
        self.d.start.assert_not_called()
        self.d.read_offline.assert_not_called()
        self.assertFalse(self.path.exists())

    def test_recheck_after_doctors_before_stop(self):
        self.live_candidates()
        for change, message in (("runner", "runner image changed"), ("config", "configuration changed"),
                                ("resumed", "Pause scheduling")):
            def alter(*args):
                if "-doctor" not in args or "runner" not in args:
                    return
                if change == "runner":
                    self.candidate_runner = "sha256:" + "5" * 64
                elif change == "config":
                    self.d.config_bytes.return_value = b'{"mode":"live","workers":3}'
                else:
                    self.change(mode="live", paused=False)

            self.run.side_effect = alter
            with self.subTest(change=change), self.assertRaisesRegex(ValueError, message):
                self.d.upgrade()
            self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
            self.d.start.assert_not_called()
            self.assertFalse(self.path.exists())

    def test_runner_retag_after_shutdown_blocks_start(self):
        self.live_candidates()

        def alter(*args):
            if args[-1] == "stop":
                self.candidate_runner = "sha256:" + "5" * 64

        self.run.side_effect = alter
        with self.assertRaisesRegex(ValueError, "runner image changed"):
            self.d.upgrade()
        self.assertTrue(self.d.release.exists())
        self.d.start.assert_not_called()

    def test_retag_during_preflight_stops_before_downtime(self):
        with patch.object(ops, "image_id", side_effect=[self.new, self.old, self.old]):
            with self.assertRaisesRegex(ValueError, "Candidate image changed"):
                self.d.upgrade()
        self.assertFalse(any(c.args[-1] == "stop" for c in self.run.call_args_list))
        self.upgrade()
        with patch.object(ops, "image_id", side_effect=[self.old, self.new]):
            with self.assertRaisesRegex(ValueError, "Rollback image ID changed"):
                self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_final_state_change_rechecked_before_switch(self):
        self.upgrade()
        self.d.read_offline.return_value = json.dumps(dict(
            self.original, settings={"values": {"workers": 5}})).encode()
        with self.assertRaisesRegex(ValueError, "Online settings"):
            self.d.rollback()
        self.run.assert_called_once_with(*self.d.compose, "stop")
        self.d.start.assert_not_called()

    def test_corrupt_rollback_record_does_not_block_separate_restore(self):
        self.upgrade()
        self.d.release.write_bytes(b"{}")
        other = dict(self.original, spent_usd=3)
        backup = ops.backup(json.dumps(other).encode(), "demo")
        self.d.read_offline.return_value = ops.restore_bytes(other)
        self.d.offline = Mock(return_value=["mock"])
        self.d.restore(backup)
        self.d.offline.assert_called_once_with(writable=True, image=None)
        self.assertEqual(self.run.call_args.kwargs["data"], ops.restore_bytes(other))

    def test_live_config_uses_actual_mount_for_baseline_and_bind_source_for_candidate(self):
        original = b'{"mode":"live","workers":1}'
        updated = b'{"mode":"live","workers":2}'
        path = self.path.parent / "config.json"
        path.write_bytes(updated)
        compose = {"name": "project", "volumes": {"data": {"name": "project_data"}}, "services": {
            "forgepilot": {"volumes": [DATA_MOUNT, dict(CONFIG_MOUNT, source=str(path))]},
            "runner": {"volumes": [dict(CONFIG_MOUNT, source=str(path))]}}}
        with patch.object(ops, "output", side_effect=[json.dumps(compose).encode(), original]) as output:
            live = ops.Deployment("live", ["-f", "compose.yaml", "-f", "compose.live.yaml"])
            self.assertEqual(live.config_bytes(mounted=True), original)
            self.assertEqual(output.call_args.args[-3:], ("forgepilot", "cat", ops.CONFIG))
            self.assertEqual(live.config_bytes(), updated)
        live_state = dict(self.original, mode="live", settings={"values": {"workers": 3}})
        raw = json.dumps(live_state).encode()
        ops.validate_image(self.new, "live", raw, live_state, updated)
        self.assertEqual(self.probe.call_args_list[0].args[2], raw)
        self.assertEqual(self.probe.call_args_list[1].args[2], updated)
        self.assertEqual(json.loads(self.probe.call_args_list[2].args[2]), {"mode": "live", "workers": 3})
        for values in ({"workers": None}, {"mode": "demo"}):
            bad = dict(live_state, settings={"values": values})
            with self.assertRaises(ValueError):
                ops.validate_image(self.new, "live", json.dumps(bad).encode(), bad, updated)

    def live_checkpoint(self, state=None):
        d = self.d
        self.live_mounts()
        d.mode = "live"
        d.config_bytes = Mock(return_value=b'{"mode":"live"}')
        d.offline = Mock(return_value=["mock"])
        if state is None:
            state = live_upgrade_snapshot()
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "live")
        release = {"schema": state["schema_version"], "images": {"forgepilot": self.old, "runner": self.old},
                   "backup": str(path), "controller_sha256": self.previous_hash,
                   "config_sha256": ops.digest(d.config_bytes()), "backup_sha256": ops.digest(raw), "secrets": False}
        d.release.write_text(json.dumps(release))
        self.prepared_fixture(release["images"])

        def restore_or_recreate(*args, data=None):
            if args[0] == "mock":
                d.read_offline.return_value = data
            else:
                self.recreate(*args, data=data)

        self.run.side_effect = restore_or_recreate
        return path, release

    def restore_volume_checks(self, *, exists=False, listing=b""):
        d = self.d
        self.running = None
        checks = []

        def query(*args, stderr=None):
            if args[:2] != ("docker", "volume"):
                return self.output(*args, stderr=stderr)
            self.assertEqual(stderr, ops.subprocess.PIPE)
            checks.append(args[2])
            if args[2] == "inspect":
                self.assertEqual(args[3:], (d.volume,))
                if exists:
                    return b"private-inspect-result"
            else:
                self.assertEqual(args[2:], ("ls", "--quiet", "--filter", "name=" + d.volume))
                if listing is not None:
                    return listing
            raise ops.subprocess.CalledProcessError(1, args, stderr=b"private-daemon-message")

        self.fake("output", query)
        return checks

    def test_restore_missing_volume_guidance_after_validation(self):
        d = self.d
        for mode in ("demo", "live"):
            state = review_decision_snapshot() if mode == "live" else schedule_snapshot("demo")
            path = ops.backup(json.dumps(state).encode(), mode)
            d.mode = mode
            d.config_bytes = Mock(return_value=json.dumps({"mode": mode}).encode())
            for secrets in (False, True):
                d.secrets = secrets
                self.probe.reset_mock()
                checks = self.restore_volume_checks(listing=b"project_data_copy\n" if secrets else b"")
                with self.subTest(mode=mode, secrets=secrets), self.assertRaisesRegex(ValueError, "volume not found") as err:
                    d.restore(path)
                self.assertEqual(checks, ["inspect", "ls"])
                msg = str(err.exception)
                flags = " --secrets" if secrets else ""
                self.assertIn(f"'sh scripts/deploy.sh {mode} doctor --prebuilt{flags}'", msg)
                self.assertIn("original Compose project and volume", msg)
                self.assertIn("Only on a new host", msg)
                self.assertNotIn(" up ", msg)
                self.assertNotIn("private-", msg)
                self.assertNotIn("project_data", msg)
                if mode == "live":
                    self.probe.assert_any_call(self.new, "exec forgepilot -check-review-decisions live", path.read_bytes())
                    self.assertEqual(self.probe.call_args.args[1], "exec forgepilot -check-restore-review live")
                else:
                    self.probe.assert_called_once_with(d.helper, "exec forgepilot -check-state demo", ops.restore_bytes(state))
        self.run.assert_not_called()
        d.read_offline.assert_not_called()

    def test_restore_volume_diagnosis_never_guesses_or_mounts(self):
        path = ops.backup(json.dumps(schedule_snapshot("demo")).encode(), "demo")
        for listing in (None, b"project_data_copy\nproject_data\n", b"private-daemon-message: invalid response\n"):
            checks = self.restore_volume_checks(listing=listing)
            with self.subTest(listing=listing), self.assertRaisesRegex(ValueError, "Check Docker access") as err:
                self.d.restore(path)
            self.assertEqual(checks, ["inspect", "ls"])
            self.assertNotIn("doctor", str(err.exception))
            self.assertNotIn("private-", str(err.exception))
        self.probe.assert_not_called()
        checks = self.restore_volume_checks()
        self.probe.side_effect = ValueError("target image unavailable")
        with self.assertRaisesRegex(ValueError, "^target image unavailable$"):
            self.d.restore(path)
        self.assertEqual(checks, ["inspect", "ls"])
        self.run.assert_not_called()

    def test_existing_restore_volume_requires_no_listing_or_extra_probe(self):
        state = schedule_snapshot("demo")
        path = ops.backup(json.dumps(state).encode(), "demo")
        checks = self.restore_volume_checks(exists=True)
        self.d.read_offline.return_value = ops.restore_bytes(state)
        self.d.restore(path)
        self.assertEqual(checks, ["inspect"])
        self.probe.assert_not_called()
        self.run.assert_called_once()
        self.assertIn(f"type=volume,src={self.d.volume},dst={ops.DATA}", self.run.call_args.args)
        self.assertEqual(self.run.call_args.kwargs["data"], ops.restore_bytes(state))

    def test_legacy_restore_and_offline_read_never_suggest_new_volume(self):
        path, release = self.live_checkpoint(schedule_snapshot(version=9))
        d = self.d
        d.release.write_text(json.dumps(dict(release, volume=d.volume)))
        del d.offline
        checks = self.restore_volume_checks()
        with self.assertRaisesRegex(ValueError, "Check Docker access") as err:
            d.restore(path, legacy=True)
        self.assertNotIn("doctor", str(err.exception))
        with self.assertRaises(ops.subprocess.CalledProcessError):
            d.offline(image=self.old)
        self.assertEqual(checks, ["inspect", "inspect"])
        self.run.assert_not_called()

    def test_live_restore_requires_bind_configuration_before_probes_or_write(self):
        path, _ = self.live_checkpoint()
        del self.d.config_bytes
        self.d.config_path = self.path.parent / "missing-config.json"
        with self.assertRaisesRegex(ValueError, "Missing deployment configuration"):
            self.d.restore(path)
        self.probe.assert_not_called()
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

    def test_live_restore_old_volume_requires_new_deployment_field_support(self):
        path, _ = self.live_checkpoint()
        self.assertNotIn(b"manual_unexplained_ci", path.read_bytes())

        def old_controller(image, command, data):
            if "-check -config" in command and b"manual_unexplained_ci" in data:
                raise ValueError("unknown configuration field")
            return self.inspect(image, command, data)

        self.probe.side_effect = old_controller
        for flag in (False, True):
            policy = {"manual_unexplained_ci": flag}
            for fields in ({"workflow": policy}, {"repo_policies": [dict(policy, repo="sample/offline")]}):
                config = json.dumps(dict(fields, mode="live")).encode()
                self.d.config_bytes = Mock(return_value=config)
                self.probe.reset_mock()
                with self.subTest(fields=fields), self.assertRaisesRegex(ValueError, "unknown configuration field"):
                    self.d.restore(path)
                self.d.config_bytes.assert_called_once_with()
                self.assertEqual([c.args[2] for c in self.probe.call_args_list], [path.read_bytes(), config])
                self.assertTrue(all(c.args[0] == self.new for c in self.probe.call_args_list))
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

    def test_upgrade_rejects_damaged_original_mount_before_staging(self):
        self.live_candidates()
        d = self.d
        self.path.mkdir()
        d.release.write_bytes(b"known checkpoint")
        healthy = b'{"mode":"live"}'
        d.config_bytes.side_effect = lambda mounted=False: original if mounted else healthy
        for original in (b"", b"null", b'{"mode":"demo"}', b'{"mode":"live","mode":"live"}',
                         b'{"mode":"live","model":"private', b'{"mode":"live","model":"\xff"}',
                         b'{"mode":"live","workflow":{"scan_limit":-1}}'):
            with self.assertRaisesRegex(ValueError, "original mounted configuration") as err:
                d.upgrade()
            self.assertNotIn("private", str(err.exception))
        self.probe.assert_not_called()
        self.run.assert_not_called()
        d.read_offline.assert_not_called()
        d.start.assert_not_called()
        self.assertEqual(d.release.read_bytes(), b"known checkpoint")

    def test_upgrade_unproven_origin_requires_old_config_and_current_overrides(self):
        self.prebuilt_fixture()
        d = self.d
        self.path.mkdir()
        d.release.write_bytes(b"known checkpoint")
        prior = b' {"mode":"live","repositories":[{"name":"private/A"}]}\n'
        d.config_bytes.side_effect = lambda mounted=False: prior if mounted else b'{"mode":"live"}'
        base = "d"*64
        values = {"disabled_repos": ["private/B"]}
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[],
                    settings={"base": base, "values": values})
        checked = []

        def inspector(image, command, data=None):
            if image == self.old and "-settings-base" in command:
                raise ValueError("old image does not know this flag")
            if image == self.old and "-check -config" in command:
                checked.append(data)
                if ("disabled_repos" in json.loads(data)) == reject_merged:
                    raise ValueError("private Docker diagnostic")
            return self.inspect(image, command, data)

        self.probe.side_effect = inspector
        for prebuilt in (False, True):
            for reject_merged in (False, True):
                checked.clear()
                with patch("builtins.print") as notice, \
                        self.assertRaisesRegex(ValueError, "original mounted configuration") as err:
                    d.upgrade(prebuilt=prebuilt)
                self.assertEqual(checked[0], prior)
                self.assertEqual(len(checked), 2 if reject_merged else 1)
                if reject_merged:
                    self.assertEqual(json.loads(checked[1]), {**json.loads(prior), **values})
                for private in ("private", self.old, base):
                    self.assertNotIn(private, str(err.exception) + str(notice.call_args_list))
                self.run.assert_not_called()
                d.read_offline.assert_not_called()
                d.start.assert_not_called()
                self.assertEqual(d.release.read_bytes(), b"known checkpoint")

    def test_upgrade_legacy_origin_atomic_replacement_checks_only_active_policy(self):
        self.live_candidates()
        prior = b' {"mode":"live","repositories":[{"name":"private/A"},{"name":"private/B"}]}\n'
        candidate = b'{"mode":"live","repositories":[{"name":"private/A"}]}'
        self.d.config_bytes.side_effect = lambda mounted=False: prior if mounted and not self.d.start.called else candidate
        values = {"disabled_repos": ["private/B"]}
        base = "e"*64
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[], settings={
            "base": base, "values": values, "history": [{"values": {"disabled_repos": ["private/C"]}}]})
        checked = []

        def inspector(image, command, data=None):
            if "-settings-base" in command:
                if image == self.old:
                    self.assertEqual(data, base.encode() + b"\n" + prior)
                    raise ValueError("unsupported flag")
                self.assertEqual((image, data), (self.new, base.encode() + b"\n" + candidate))
                return b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"
            if "-check -config" in command:
                if image == self.old:
                    checked.append(data)
                if image == self.new and "disabled_repos" in json.loads(data):
                    raise ValueError("stale override")
            return self.inspect(image, command, data)

        self.probe.side_effect = inspector
        with patch("builtins.print") as notices:
            release = self.upgrade()
        text = " ".join(c.args[0] for c in notices.call_args_list if c.kwargs.get("file") is ops.sys.stderr)
        self.assertIn("cannot confirm", text)
        self.assertIn("-settings-base", text)
        self.assertIn("original configuration", text)
        for private in ("private", self.old, base):
            self.assertNotIn(private, text)
        self.assertEqual([json.loads(raw) for raw in checked], [json.loads(prior), {**json.loads(prior), **values}])
        self.assertEqual(release["config_sha256"], ops.digest(prior))
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[], settings={"base": "f"*64})
        self.d.config_bytes.side_effect = None
        self.d.config_bytes.return_value = prior
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_upgrade_rechecks_changed_active_overrides_before_pinning_checkpoint(self):
        self.live_candidates()
        d = self.d
        self.path.mkdir()
        d.release.write_bytes(b"known checkpoint")
        initial = d.current.return_value
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[],
                    settings={"base": "original", "values": {"disabled_repos": ["private/B"]}})
        changed = d.read_offline.return_value

        def inspector(image, command, data=None):
            if image == self.old and "-check -config" in command and b"disabled_repos" in data:
                raise ValueError("incompatible old settings")
            return self.inspect(image, command, data)

        self.probe.side_effect = inspector
        for before_stop in (True, False):
            self.run.reset_mock()
            d.current.side_effect = [initial, changed if before_stop else initial]
            with self.assertRaisesRegex(ValueError, "original mounted configuration") as err:
                d.upgrade()
            self.assertEqual(any(c.args[-1] == "stop" for c in self.run.call_args_list), not before_stop)
            self.assertEqual("Services are stopped" in str(err.exception), not before_stop)
            self.assertEqual(len(list(self.path.glob("live-*.json"))), int(not before_stop))
            d.start.assert_not_called()
            self.assertEqual(d.release.read_bytes(), b"known checkpoint")

    def test_upgrade_rejects_in_place_config_overwrite_before_tagging_or_stopping(self):
        self.prebuilt_fixture()
        d = self.d
        base = "d" * 64
        mounted = b' { "mode":"live", "repositories":[{"name":"private/A"}] }\n'
        d.config_bytes.return_value = mounted
        self.path.mkdir()
        d.release.write_bytes(b"existing checkpoint")
        self.probe.return_value = b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"
        self.probe.side_effect = None
        for prebuilt in (True, False):
            for values in ({}, {"disabled_repos": ["private/B"]}):
                self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[],
                            settings={"base": base, "values": values})
                self.probe.reset_mock()
                with self.subTest(prebuilt=prebuilt, values=values), \
                        self.assertRaisesRegex(ValueError, "original configuration.*atomic rename") as caught:
                    d.upgrade(prebuilt=prebuilt)
                self.probe.assert_called_once()
                image, command, data = self.probe.call_args.args
                self.assertEqual(image, self.old)
                self.assertIn("-settings-base", command)
                self.assertEqual(data, base.encode() + b"\n" + mounted)
                for sensitive in (base, "private/", self.old):
                    self.assertNotIn(sensitive, command + str(caught.exception))
                self.run.assert_not_called()
                d.start.assert_not_called()
                d.read_offline.assert_not_called()
                self.assertEqual(list(self.path.iterdir()), [d.release])
                self.assertEqual(d.release.read_bytes(), b"existing checkpoint")

    def test_upgrade_running_base_check_requires_exact_evidence(self):
        self.live_candidates()
        self.prepared_fixture()
        original = self.d.containers.return_value
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[], settings={"base": "a"*64})
        def inspector(image, command, data=None):
            if "-settings-base" in command:
                self.assertEqual(image, self.old)
                if isinstance(reply, Exception):
                    raise reply
                return reply
            return self.inspect(image, command, data)
        self.probe.side_effect = inspector
        marker = b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"
        for reply in [b"", marker.strip(), marker + b"extra", ValueError("unsupported flag"), ValueError("timeout")]:
            with self.subTest(reply=reply):
                self.probe.reset_mock()
                self.d.start.reset_mock()
                self.d.containers.return_value = original
                self.d.upgrade()
                self.assertEqual(sum("-settings-base" in call.args[1] for call in self.probe.call_args_list), 1)
                self.d.start.assert_called_once()
                self.assertEqual(self.d.read_release()["config_sha256"], ops.digest(self.d.config_bytes.return_value))

    def test_atomic_config_replacement_keeps_original_checkpoint_and_rollback(self):
        self.live_candidates()
        base = "e" * 64
        prior = b'{"mode":"live","repositories":[{"name":"active/A"},{"name":"old/B"}]}\n'
        candidate = b'{"mode":"live","repositories":[{"name":"active/A"}]}\n'
        self.change(mode="live", schema_version=ops.CURRENT_SCHEMA, tasks=[],
                    settings={"base": base, "values": {"disabled_repos": ["old/B"]}})
        self.d.config_bytes.side_effect = lambda mounted=False: prior if mounted and not self.d.start.called else candidate
        checked = []

        def inspector(image, command, data=None):
            if "-settings-base" in command:
                checked.append((image, data))
                return b"" if image == self.old else b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"
            if image == self.new and "-check -config" in command and "disabled_repos" in json.loads(data):
                raise ValueError("obsolete override")
            return self.inspect(image, command, data)

        self.probe.side_effect = inspector
        release = self.upgrade()
        self.assertEqual(checked, [(self.old, base.encode()+b"\n"+prior), (self.new, base.encode()+b"\n"+candidate)])
        self.assertEqual(release["config_sha256"], ops.digest(prior))
        self.d.config_bytes.side_effect = None
        self.d.config_bytes.return_value = prior
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_valid_merged_settings_include_conditional_notice_without_disclosing_values(self):
        state = dict(live_upgrade_snapshot(), settings={"base": "d"*64, "values": {"model": "private-model"}})
        with patch("builtins.print") as notice:
            ops.validate_image(self.new, "live", json.dumps(state).encode(), state, b'{"mode":"live"}')
        notice.assert_called_once()
        message = notice.call_args.args[0]
        self.assertIn("If the deployment fingerprint changes", message)
        self.assertIn("approvals and budgets", message)
        self.assertNotIn("private-model", message)
        self.assertNotIn(state["settings"]["base"], message)
        self.assertFalse(any("-settings-base" in call.args[1] for call in self.probe.call_args_list))

    def test_target_can_prove_obsolete_settings_will_be_discarded(self):
        # B is disabled in online settings. An operator has removed B from
        # the deployment. Only the target image knows its base fingerprint.
        base = "d" * 64
        source = dict(live_upgrade_snapshot(), settings={"base": base, "values": {"disabled_repos": ["old/B"]}})
        config = b'{ "mode":"live", "repositories":[{"name":"active/A"}] }\n'
        stale = {**json.loads(config), "disabled_repos": ["old/B"]}
        raw = json.dumps(source).encode()
        before = json.dumps(source)
        changed = b"FORGEPILOT_SETTINGS_BASE_CHANGED_V1\n"

        def inspector(image, command, data):
            self.assertEqual(image, self.new)
            if "-settings-base" in command:
                self.assertNotIn(base, command)
                self.assertEqual(data, base.encode() + b"\n" + config)
                if isinstance(response, Exception):
                    raise response
                return response
            if "-check -config" in command and json.loads(data) == stale:
                raise ValueError("old repository is no longer configured")
            return self.inspect(image, command, data)

        self.probe.side_effect = inspector
        for response in [changed, b"", changed.strip(), changed + b"other\n", b"unrecognized\n",
                         ValueError("old image"), ValueError("Image verification timed out")]:
            self.probe.reset_mock()
            with self.subTest(response=response):
                if response == changed:
                    ops.validate_image(self.new, "live", raw, source, config)
                else:
                    with self.assertRaisesRegex(ValueError, "old repository"):
                        ops.validate_image(self.new, "live", raw, source, config)
                calls = self.probe.call_args_list
                self.assertEqual(sum("-settings-base" in c.args[1] for c in calls), 1)
                self.assertIn(config, [c.args[2] for c in calls if "-check -config" in c.args[1]])
                self.assertEqual(json.dumps(source), before)
        self.run.assert_not_called()

    def test_missing_fingerprint_or_invalid_settings_cannot_bypass_checks(self):
        config = b'{"mode":"live"}'
        def refuse(image, command, data):
            self.assertNotIn("-settings-base", command)
            if "-check -config" in command and json.loads(data) != {"mode": "live"}:
                raise ValueError("effective settings rejected")
            return self.inspect(image, command, data)

        self.probe.side_effect = refuse
        for base in [None, False, "", "historical", "D"*64, "a"*64+"\n", "a"*65, ["a"*64]]:
            source = dict(live_upgrade_snapshot(), settings={"base": base, "values": {"workers": 3}})
            with self.subTest(base=base), self.assertRaisesRegex(ValueError, "effective settings rejected"):
                ops.validate_image(self.new, "live", json.dumps(source).encode(), source, config)
        for values in [{"workerz": 3}, {"workers": None}]:
            source = dict(live_upgrade_snapshot(), settings={"base": "a"*64, "values": values})
            with self.subTest(values=values), self.assertRaises(ValueError):
                ops.validate_image(self.new, "live", json.dumps(source).encode(), source, config)
        self.run.assert_not_called()

    def test_invalid_deployment_or_state_still_blocks_before_settings_probe(self):
        config = b'{"mode":"live"}'
        source = dict(live_upgrade_snapshot(), settings={"base": "a"*64, "values": {"workers": 2}})
        def check(image, command, data):
            self.assertNotIn("-settings-base", command)
            if reject in command:
                raise ValueError("primary check failed")
            return self.inspect(image, command, data)

        self.probe.side_effect = check
        for reject in ("-check-state", "-check -config"):
            with self.subTest(reject=reject), self.assertRaisesRegex(ValueError, "primary check failed"):
                ops.validate_image(self.new, "live", json.dumps(source).encode(), source, config)
        self.run.assert_not_called()

    def test_live_restore_checks_effective_settings_and_rechecks_original_config(self):
        source = dict(live_upgrade_snapshot(), settings={"values": {"workers": 3}})
        path, _ = self.live_checkpoint(source)
        config = b'{"mode":"live","workers":1}'
        updated = b'{"mode":"live","workers":2}'
        effective = {"mode": "live", "workers": 3}

        def reject_override(image, command, data):
            if "-check -config" in command and json.loads(data) == effective:
                raise ValueError("effective settings rejected")
            return self.inspect(image, command, data)

        self.d.config_bytes = Mock(return_value=config)
        self.probe.side_effect = reject_override
        with self.assertRaisesRegex(ValueError, "effective settings rejected"):
            self.d.restore(path)
        self.d.config_bytes.assert_called_once_with()
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

        def replaced(image, command, data):
            if "-check-restore-review" in command:
                self.d.config_bytes.return_value = updated
            return self.inspect(image, command, data)

        self.d.config_bytes.reset_mock()
        self.probe.side_effect = replaced
        with self.assertRaisesRegex(ValueError, "configuration changed during live restore"):
            self.d.restore(path)
        self.assertEqual(self.d.config_bytes.call_count, 2)
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

        self.d.config_bytes.reset_mock()
        self.probe.side_effect = self.inspect
        self.probe.reset_mock()
        self.d.restore(path)
        self.assertEqual(self.d.config_bytes.call_count, 2)
        self.assertTrue(all(c.args[0] == self.new for c in self.probe.call_args_list))
        configs = [json.loads(c.args[2]) for c in self.probe.call_args_list if "-check -config" in c.args[1]]
        self.assertEqual(configs, [json.loads(updated), effective])
        self.d.offline.assert_called_once_with(writable=True, image=self.new)
        restored = self.run.call_args.kwargs["data"]
        self.probe.assert_called_with(self.new, "exec forgepilot -check-restore-review live", restored)
        self.assertEqual(ops.snapshot(restored, "live")["settings"], source["settings"])

    def test_live_upgrade_checkpoint_uses_installed_image_and_requires_review_support(self):
        path, release = self.live_checkpoint()
        def old_check(image, command, data):
            if "-check-restore-review" in command:
                raise ValueError("unsupported command")
            return self.inspect(image, command, data)
        self.probe.side_effect = old_check
        with self.assertRaisesRegex(ValueError, "review check failed"):
            self.d.restore(path)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.probe.side_effect = self.inspect
        self.d.restore(path)
        raw = self.run.call_args.kwargs["data"]
        self.probe.assert_called_with(self.new, "exec forgepilot -check-restore-review live", raw)
        self.d.offline.assert_called_once_with(writable=True, image=self.new)
        self.d.read_offline.assert_called_once_with(self.new)
        state = ops.snapshot(raw, "live")
        self.assertEqual(state["restore_review"]["source_sha256"], release["backup_sha256"])
        self.assertEqual((state["schema_version"], state["restore_source_schema"]), (ops.CURRENT_SCHEMA, 6))
        self.assertTrue(state["tasks"][0]["manual_repair"] and state["history"]["abc"][0]["pr_rechecked"])
        self.assertNotIn("users", state["access"])
        self.assertFalse(state["access"]["tokens"])
        self.assertTrue(state["access"]["audit"])
        self.probe.side_effect = old_check
        with self.assertRaisesRegex(ValueError, "unsupported command"):
            ops.validate_image(self.old, "live", raw, state, self.d.config_bytes())

    def test_legacy_restore_rejects_runnable_manual_repairs_and_stale_webhooks(self):
        for state in (live_upgrade_snapshot(), *[dict(live_upgrade_snapshot(manual_repair=False),
                      webhooks=[{"status": status}]) for status in ("pending", "running")]):
            path, _ = self.live_checkpoint(state)
            with self.assertRaisesRegex(ValueError, "manual repairs, active webhooks"):
                self.d.restore(path, legacy=True)
            self.run.assert_not_called()
            self.d.offline.assert_not_called()

    def test_legacy_restore_requires_original_paired_images_config_and_idle_checkpoint(self):
        original = live_upgrade_snapshot(manual_repair=False)
        path, release = self.live_checkpoint(original)
        other = ops.backup(path.read_bytes()+b"\n", "live")
        with self.assertRaisesRegex(ValueError, "exact last"):
            self.d.restore(other, legacy=True)
        for change in [{"schema_version": n} for n in (7, 8, 9, 10)] + [{"paused": False}, {"mode": "demo"}]:
            state = dict(json.loads(path.read_bytes()), **change)
            with self.assertRaises(ValueError):
                self.d.legacy_image(path.read_bytes(), state)
        with patch.object(ops.Deployment, "read_release", return_value=dict(release, controller_sha256="f"*64)):
            with self.assertRaisesRegex(ValueError, "controller changed"):
                self.d.restore(path, legacy=True)
        with patch.object(self.d, "config_bytes", return_value=b"{}"):
            with self.assertRaisesRegex(ValueError, "configuration"):
                self.d.restore(path, legacy=True)
        with patch.object(ops, "pinned_image", side_effect=[self.old, ValueError("no runner")]):
            with self.assertRaisesRegex(ValueError, "runner"):
                self.d.restore(path, legacy=True)
        self.run.assert_not_called()
        self.d.offline.assert_not_called()
        self.d.read_offline.return_value = ops.restore_bytes(original, path.read_bytes())
        self.d.restore(path, legacy=True)
        self.d.offline.assert_called_once_with(writable=True, image=self.old)
        self.assertEqual(self.run.call_args.args[-3:], ("-check-state", "6", str(ops.CURRENT_SCHEMA)))
        restored = ops.snapshot(self.run.call_args.kwargs["data"], "live")
        self.assertTrue(restored["paused"])
        self.assertNotIn("restore_review", restored)
        self.assertNotIn("restore_source_schema", restored)
        self.assertEqual(restored["schema_version"], 6)
        self.assertEqual(restored["tasks"], original["tasks"])
        self.assertEqual(restored["history"], original["history"])
        self.assertNotIn("users", restored["access"])
        self.assertFalse(restored["access"]["tokens"])

    def test_live_restore_retag_during_capability_probe_blocks_replacement(self):
        path, _ = self.live_checkpoint()
        with patch.object(ops, "image_id", side_effect=[self.new, self.old]) as image:
            with self.assertRaisesRegex(ValueError, "image changed"):
                self.d.restore(path)
        self.assertEqual([call.args for call in image.call_args_list], [(self.d.helper,), (self.d.helper,)])
        self.assertEqual([(call.args[0], call.args[1]) for call in self.probe.call_args_list],
                         [(self.new, "exec forgepilot -check-state live"),
                          (self.new, "umask 077; cat > /tmp/config.json; exec forgepilot -check -config /tmp/config.json"),
                          (self.new, "exec forgepilot -check-restore-review live")])
        self.d.offline.assert_not_called()
        self.run.assert_not_called()

    def test_schema_seven_downgrade_preserves_review_and_can_rollback(self):
        self.guarded_downgrade(7)

    def test_schema_eight_downgrade_preserves_review_and_can_rollback(self):
        self.guarded_downgrade(8)

    def test_schema_nine_downgrade_preserves_review_and_can_rollback(self):
        self.guarded_downgrade(9)

    def guarded_downgrade(self, version):
        source = dict(live_upgrade_snapshot(manual_repair=False), schema_version=version)
        if version == 9:
            source["schedules"] = schedule_snapshot(version=9)["schedules"]
        path, release = self.live_checkpoint(source)
        self.running = None
        self.d.restore(path)
        guarded = ops.snapshot(self.d.read_offline.return_value, "live")
        self.assertEqual((guarded["schema_version"], guarded["restore_source_schema"]), (ops.CURRENT_SCHEMA, version))
        with self.assertRaisesRegex(ValueError, "Schema mismatch.*legacy-restore"):
            self.d.rollback()
        self.d.start.assert_not_called()
        for _ in range(2):
            self.d.restore(path, legacy=True)
            raw = self.d.read_offline.return_value
            state = ops.snapshot(raw, "live")
            self.assertEqual((state["schema_version"], state["restore_source_schema"]), (version, version))
            self.assertEqual(state["restore_review"]["source_sha256"], release["backup_sha256"])
            self.assertNotEqual(state["restore_review"]["id"], guarded["restore_review"]["id"])
            self.assertEqual(state["access"], {"tokens": [], "audit": source["access"]["audit"]})
            self.assertEqual(state.get("schedules"), source.get("schedules"))
            self.probe.assert_called_with(self.old, "exec forgepilot -check-restore-review live", raw)
            self.assertEqual(self.run.call_args.args[-3:], ("-check-restore-review", str(version), str(ops.CURRENT_SCHEMA)))
            with self.assertRaisesRegex(ValueError, "Legacy restore requires"):
                self.d.restore(ops.backup(raw, "live"), legacy=True)
            self.d.rollback()
            self.d.start.assert_called_once()
            self.d.start.reset_mock()
            guarded = state
        state["restore_review"]["source_sha256"] = "1"*64
        self.d.read_offline.return_value = json.dumps(state).encode()
        with self.assertRaisesRegex(ValueError, "does not match"):
            self.d.rollback()
        self.d.start.assert_not_called()

    def test_failed_upgrade_can_restore_exact_checkpoint_with_previous_image(self):
        self.prepared_fixture()
        self.d.start.side_effect = RuntimeError("new image failed")
        with self.assertRaisesRegex(RuntimeError, "new image failed"):
            self.d.upgrade()
        release = self.d.read_release()
        self.d.start = Mock()
        self.running = None
        self.d.offline = Mock(return_value=["mock"])
        self.d.read_offline.return_value = ops.restore_bytes(self.original)
        self.d.restore(Path(release["backup"]))
        self.d.offline.assert_called_once_with(writable=True, image=ops.rollback_tag(self.old))
        self.d.rollback()
        self.d.start.assert_called_once()
        self.assertEqual([c.args for c in self.d.read_offline.call_args_list[-2:]],
                         [(ops.rollback_tag(self.old),), (self.old,)])

    def test_replaced_backup_or_configuration_is_not_evidence(self):
        release = self.upgrade()
        self.d.config_bytes = Mock(return_value=b'{"mode":"demo","workers":4}')
        with self.assertRaisesRegex(ValueError, "original deployment configuration"):
            self.d.rollback()
        path = Path(release["backup"])
        path.write_bytes(self.raw + b" ")
        Path(str(path) + ".sha256").write_text(ops.digest(path.read_bytes()), encoding="ascii")
        with self.assertRaisesRegex(ValueError, "backup changed"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.start.assert_not_called()

    def test_legacy_release_requires_the_exact_or_restored_backup(self):
        release = self.upgrade()
        for key in ops.PROOFS:
            del release[key]
        self.d.release.write_text(json.dumps(release))
        self.change(spent_usd=1)
        with self.assertRaisesRegex(ValueError, "Legacy"):
            self.d.rollback()
        self.run.assert_not_called()
        self.d.current.return_value = self.d.read_offline.return_value = ops.restore_bytes(self.original)
        self.d.rollback()
        self.d.start.assert_called_once()

    def test_private_image_probe_has_no_mounts_or_credentials(self):
        # Use the real implementation rather than the Docker simulation.
        script = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(script)
        with patch.object(script.subprocess, "run", return_value=Mock(returncode=1, stderr=b"private")) as run:
            with self.assertRaisesRegex(ValueError, "Target image") as raised:
                script.probe(self.old, "exec forgepilot -check-state live", b"private")
            self.assertNotIn("private", str(raised.exception))
            args, = run.call_args.args
            self.assertTrue({"--network=none", "--read-only", "--pull=never", "--log-driver=none"} <= set(args))
            self.assertFalse(any(a.startswith(("-v", "--volume", "--mount", "--env", "-e")) for a in args if a != "-ec"))
            self.assertNotIn("private", " ".join(args))
            self.assertEqual(run.call_args.kwargs["input"], b"private")


if __name__ == "__main__":
    unittest.main()
