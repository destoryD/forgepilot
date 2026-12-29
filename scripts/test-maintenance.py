"""Exercises backup and upgrade failure boundaries without a Docker daemon."""
import importlib.util
import json
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch

spec = importlib.util.spec_from_file_location("maintenance", Path(__file__).with_name("maintenance.py"))
ops = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ops)

STATE = {"schema_version": 1, "mode": "demo", "paused": True,
         "tasks": [{"id": "abc", "status": "queued", "title": "待审批"}]}
RAW = json.dumps(STATE).encode()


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
                        {"schema_version": 5}, {"schema_version": True}, {"paused": 0},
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
                             rb'"future": {"value": 1, "value": 2}']:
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
        for version in range(5):
            state = dict(STATE, schema_version=version)
            raw = json.dumps(state).encode()
            with self.subTest(version=version):
                path = ops.backup(raw, "demo")
                self.assertEqual(ops.verify(path, "demo"), state)
                deployment.check_rollback(raw, {"schema": version, "backup": str(path)})
                with self.assertRaisesRegex(ValueError, "Schema mismatch"):
                    deployment.check_rollback(raw, {"schema": (version - 1) % 5, "backup": str(path)})

    def test_restore_preserves_inflight_calls_without_allowing_an_upgrade(self):
        state = inflight_snapshot()
        # A cancelled task can still have an outstanding billable request.
        state["tasks"][0]["status"] = "cancelled"
        raw = json.dumps(state).encode()
        path = ops.backup(raw, "live")
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "live"
        deployment.current = Mock(return_value=raw)
        deployment.offline = Mock(return_value=["mock"])
        deployment.read_offline = Mock()
        with patch.object(ops, "run") as run:
            with self.assertRaisesRegex(ValueError, "model calls"):
                deployment.upgrade()
            with self.assertRaisesRegex(ValueError, "model calls"):
                deployment.check_rollback(raw, {"schema": 4, "backup": str(path)})
            run.assert_not_called()
            run.side_effect = lambda *args, data: setattr(deployment.read_offline, "return_value", data)
            deployment.restore(path)
            self.assertEqual(json.loads(run.call_args.kwargs["data"]), state)
            self.assertEqual(run.call_args.args[-2:], ("4", "4"))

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

    def test_wait_for_planning_calls_on_both_live_schemas(self):
        for version in (3, 4):
            state = dict(STATE, schema_version=version, mode="live", goal_plans=[{"call": {"status": "running"}}])
            with self.assertRaisesRegex(ValueError, "model calls"):
                ops.idle(ops.snapshot(json.dumps(state).encode(), "live"))
            state["goal_plans"][0]["call"]["status"] = "interrupted"
            ops.idle(ops.snapshot(json.dumps(state).encode(), "live"))

    def test_manifest_and_unknown_nesting(self):
        self.assertIn("inflight_calls", ops.FIELD_SPECS["pilot.State"])
        self.assertIn("model_routes", ops.FIELD_SPECS["pilot.fields"])
        for bad in ({"history": []}, {"tasks": {}}, {"pending": []}):
            with self.assertRaises(ValueError):
                ops.snapshot(json.dumps(dict(STATE, **bad)).encode(), "demo")
        deep = []
        for _ in range(130):
            deep = [deep]
        with self.assertRaisesRegex(ValueError, "nesting"):
            ops.snapshot(json.dumps(dict(STATE, extension=deep)).encode(), "demo")

    def test_restore_cannot_revive_pre_revocation_tokens(self):
        access = {"tokens": [{"id": "old", "digest": "sensitive"}], "audit": [{"action": "token.create"}]}
        inbox = {"old": {"muted": ["budget"]}, "root": {"muted": ["pr_open"]}}
        source = dict(STATE, access=access, inbox=inbox, inbox_paused_at="2025-01-01T00:00:00Z")
        path = ops.backup(json.dumps(source).encode(), "demo")
        deployment = object.__new__(ops.Deployment)
        deployment.mode = "demo"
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


if __name__ == "__main__":
    unittest.main()
