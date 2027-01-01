"""Check release metadata and Buildx commands without a daemon or registry."""
import hashlib
import importlib.util
import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("release_images", Path(__file__).with_name("release_images.py"))
images = importlib.util.module_from_spec(spec)
spec.loader.exec_module(images)

SOURCE = 'package pilot\n\nconst SoftwareVersion = "1.88.0"\n'
ENV = {"GITHUB_REPOSITORY": "destoryD/forgepilot", "GITHUB_SHA": "a" * 40}


def index(*platforms):
    manifests = [{"platform": {"os": system, "architecture": arch}}
                 for system, arch in (name.split("/") for name in platforms)]
    return json.dumps({"schemaVersion": 2, "manifests": manifests}).encode()


INDEX = index("linux/arm64", "unknown/unknown", "linux/amd64")


class ReleaseImagesTest(unittest.TestCase):
    def test_release_and_manual_versions(self):
        for tag in ("v1.88.0", "1.88.0", ""):
            with self.subTest(tag=tag):
                self.assertEqual(images.version(SOURCE, tag), "1.88.0")

    def test_refuse_mismatched_or_malformed_versions(self):
        for tag in ("v1.87.0", "1.88.0-rc.1", "latest", "v1.88.0\n", "refs/tags/v1.88.0"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                images.version(SOURCE, tag)
        for source in ("", SOURCE.replace("1.88.0", "1.88")):
            with self.subTest(source=source), self.assertRaises(ValueError):
                images.version(source, "")

    def test_require_both_linux_platforms_even_with_attestations(self):
        images.check_index(INDEX)
        for raw in (b"{}", b"invalid", index(), index("linux/amd64", "unknown/unknown"),
                    index("windows/amd64", "linux/arm64"), index("linux/arm64", "linux/arm64")):
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                images.check_index(raw)

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_builds_three_distinct_local_archives(self, run):
        run.return_value.stdout = INDEX
        with tempfile.TemporaryDirectory() as directory, patch("builtins.print"):
            images.build(Path(directory), "1.88.0")
        outputs, inspected, targets = set(), set(), []
        for call in run.call_args_list:
            cmd = call.args[0]
            self.assertTrue(call.kwargs.get("check"))
            if cmd[:3] == ["skopeo", "inspect", "--raw"]:
                self.assertTrue(cmd[-1].startswith("oci-archive:"))
                inspected.add(cmd[-1][len("oci-archive:"):])
                continue
            self.assertEqual(cmd[:3], ["docker", "buildx", "build"])
            self.assertNotIn("--push", cmd)
            self.assertEqual(cmd[cmd.index("--platform") + 1], "linux/amd64,linux/arm64")
            self.assertIn("org.opencontainers.image.version=1.88.0", cmd)
            self.assertIn("org.opencontainers.image.revision=" + ENV["GITHUB_SHA"], cmd)
            self.assertIn("org.opencontainers.image.source=https://github.com/" + ENV["GITHUB_REPOSITORY"], cmd)
            target = cmd[cmd.index("--target") + 1] if "--target" in cmd else None
            self.assertIn("io.forgepilot.component=" + (target or "gateway"), cmd)
            self.assertEqual(cmd.count("--label"), 4)
            targets.append((target, cmd[-1]))
            output = cmd[cmd.index("--output") + 1]
            self.assertTrue(output.startswith("type=oci,dest="))
            outputs.add(output[len("type=oci,dest="):])
        self.assertCountEqual(targets, [("server", "."), ("runner", "."), (None, "gateway")])
        self.assertEqual(len(outputs), 3)
        self.assertEqual(inspected, outputs)

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_single_architecture_build_fails(self, run):
        run.return_value.stdout = index("linux/amd64")
        with tempfile.TemporaryDirectory() as directory, self.assertRaises(ValueError):
            images.build(Path(directory), "1.88.0")

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_smoke_checks_binaries_and_gateway_without_network(self, run):
        metadata = {}
        label_version = "1.88.0"
        corrupt = False

        def command(cmd, **kwargs):
            if cmd[:2] == ["skopeo", "inspect"]:
                return subprocess.CompletedProcess(cmd, 0, stdout=INDEX)
            if list(cmd[:3]) == ["docker", "image", "inspect"]:
                if cmd[-2] == "{{.Id}}":
                    tag = cmd[-1]
                    image = "sha256:" + hashlib.sha256(tag.encode()).hexdigest()
                    component = tag.split(":")[0].split("-")[-1]
                    metadata[image] = dict(images.release_labels(component, label_version), id=image)
                    if corrupt and tag == "forgepilot-check-gateway:arm64":
                        metadata[image]["io.forgepilot.component"] = "server"
                    return subprocess.CompletedProcess(cmd, 0, stdout=image + "\n")
                self.assertIn("io.forgepilot.component", cmd[-2])
                return subprocess.CompletedProcess(cmd, 0, stdout=json.dumps(metadata[cmd[-1]]).encode())
            program = "forgepilot-runner" if "runner" in cmd[-2] else "forgepilot"
            return subprocess.CompletedProcess(cmd, 0, stdout=program + " 1.88.0\n")

        run.side_effect = command
        digests = {name: "sha256:" + hashlib.sha256(INDEX).hexdigest() for name in images.IMAGES}
        with patch("builtins.print"):
            images.smoke(Path("archives"), "1.88.0", digests)
        copies = [call.args[0] for call in run.call_args_list if call.args[0][1] == "copy"]
        self.assertEqual(len(copies), 3)
        for cmd in copies:
            self.assertTrue(cmd[-1].startswith("oci:"))
            self.assertIn("--all", cmd)
            self.assertIn("--preserve-digests", cmd)
        self.assertEqual(len(metadata), 6)
        label_reads = [call.args[0][-1] for call in run.call_args_list if call.args[0][-1] in metadata]
        for image, labels in metadata.items():
            expected = 1 if labels["io.forgepilot.component"] == "gateway" else 2
            self.assertEqual(label_reads.count(image), expected)
        commands = [call.args[0] for call in run.call_args_list if call.args[0][:2] == ["docker", "run"]]
        self.assertEqual(len(commands), 6)
        for cmd in commands:
            self.assertIn("--network=none", cmd)
            self.assertIn("--pull=never", cmd)
        corrupt = True
        with patch("builtins.print"), self.assertRaisesRegex(ValueError, "Unexpected gateway release labels on linux/arm64"):
            images.smoke(Path("archives"), "1.88.0", digests)
        corrupt = False
        label_version = "1.89.0"
        with patch("builtins.print"), self.assertRaisesRegex(ValueError, "Unexpected forgepilot version"):
            images.smoke(Path("archives"), "1.89.0", digests)

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_versioned_publication_and_latest_guard(self, run):
        for latest in ("42", "43"):
            with self.subTest(latest=latest), tempfile.TemporaryDirectory() as directory:
                summary = Path(directory) / "summary"
                os.environ["GITHUB_STEP_SUMMARY"] = str(summary)
                run.reset_mock()
                run.side_effect = lambda cmd, **kw: subprocess.CompletedProcess(
                    cmd, 0, stdout=latest if cmd[0] == "gh" else INDEX)
                images.publish(Path(directory), "1.88.0", 42)
                copies = [call.args[0] for call in run.call_args_list if call.args[0][1] == "copy"]
                tags = ["1.88.0", "latest"] if latest == "42" else ["1.88.0"]
                expected = [f"ghcr.io/destoryd/forgepilot-{image}:{tag}"
                            for tag in tags for image in ("server", "runner", "gateway")]
                self.assertEqual([cmd[-1] for cmd in copies], ["docker://" + ref for ref in expected])
                for cmd, ref in zip(copies, expected):
                    self.assertIn("--all", cmd)
                    self.assertIn("--preserve-digests", cmd)
                    self.assertIn("docker pull " + ref, summary.read_text(encoding="utf-8"))

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_reject_partial_archive_set_and_changed_remote_digest(self, run):
        for broken in ("gateway.tar", "docker://"):
            def reply(cmd, **kwargs):
                data = INDEX
                if cmd[1] == "inspect" and broken in cmd[-1]:
                    data = INDEX + b" " if broken == "docker://" else index("linux/amd64")
                return subprocess.CompletedProcess(cmd, 0, stdout=data)

            run.reset_mock()
            run.side_effect = reply
            with self.subTest(broken=broken), self.assertRaises(ValueError):
                images.publish(Path("archives"), "1.88.0", 42)
            copies = [call for call in run.call_args_list if call.args[0][1] == "copy"]
            self.assertEqual(len(copies), int(broken == "docker://"))

    @patch.dict(os.environ, {"RUNNER_TEMP": ".", "GITHUB_EVENT_PATH": "event.json"})
    @patch("subprocess.run")
    def test_only_published_stable_releases_can_push(self, run):
        for name, action, draft, prerelease in (
            ("workflow_dispatch", "", False, False), ("push", "", False, False),
            ("release", "edited", False, False), ("release", "published", True, False),
            ("release", "published", False, True),
        ):
            os.environ["GITHUB_EVENT_NAME"] = name
            event = {"action": action, "release": {
                "draft": draft, "prerelease": prerelease, "tag_name": "v1.88.0",
            }}
            with patch.object(Path, "read_text", return_value=json.dumps(event)), self.assertRaises(ValueError):
                images.main("publish")
        run.assert_not_called()


if __name__ == "__main__":
    unittest.main()
