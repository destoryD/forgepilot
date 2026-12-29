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


class Snapshots(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.path = Path(directory.name) / "backups"
        target = patch.object(ops, "BACKUPS", self.path)
        target.start()
        self.addCleanup(target.stop)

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
                        {"schema_version": 4}, {"schema_version": True}, {"paused": 0},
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
                malformed = ops.backup(json.dumps(dict(STATE, **invalid)).encode(), "demo")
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
