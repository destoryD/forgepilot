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
PUSH = {"ref": "refs/heads/main", "before": "b" * 40, "after": ENV["GITHUB_SHA"],
        "created": False, "deleted": False, "forced": False}
PUSH_ENV = dict(ENV, GITHUB_REF=PUSH["ref"], GITHUB_EVENT_NAME="push", GITHUB_EVENT_PATH="event.json")


def index(*platforms):
    manifests = [{"platform": {"os": system, "architecture": arch}}
                 for system, arch in (name.split("/") for name in platforms)]
    return json.dumps({"schemaVersion": 2, "manifests": manifests}).encode()


INDEX = index("linux/arm64", "unknown/unknown", "linux/amd64")
INDEXES = {name: INDEX + b" " * i for i, name in enumerate(images.IMAGES)}


def archive_set(directory):
    directory.mkdir(exist_ok=True)
    for name in images.IMAGES:
        (directory / (name + ".tar")).write_bytes(b"archive-" + name.encode())
    return {name: "sha256:" + hashlib.sha256(raw).hexdigest() for name, raw in INDEXES.items()}


def raw_index(reference):
    return next(raw for name, raw in INDEXES.items()
                if reference.endswith(name + ".tar") or f"-{name}:" in reference or f"-{name}@" in reference)


def workflow(command, directory, number="1.88.0"):
    env = {"RUNNER_TEMP": str(directory), "GITHUB_EVENT_PATH": "event.json",
           "GITHUB_EVENT_NAME": "workflow_dispatch"}
    with patch.dict(os.environ, env), patch.object(Path, "read_text", side_effect=[
        "{}", SOURCE.replace("1.88.0", number),
    ]):
        images.main(command)


class ReleaseImagesTest(unittest.TestCase):
    def test_release_and_manual_versions(self):
        for tag in ("v1.88.0", "1.88.0", ""):
            with self.subTest(tag=tag):
                self.assertEqual(images.version(SOURCE, tag), "1.88.0")

    def test_refuse_mismatched_or_malformed_versions(self):
        for tag in ("v1.87.0", "1.88.0-rc.1", "latest", "v1.88.0\n", "refs/tags/v1.88.0"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                images.version(SOURCE, tag)
        for source in ("", SOURCE.replace("1.88.0", "1.88"), SOURCE.replace("1.88.0", "01.88.0"),
                       SOURCE.replace("1.88.0", "1.８８.0"), SOURCE.replace("1.88.0", "1" * 125 + ".0.0")):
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
    def test_build_emits_receipt_only_after_smoke_and_verify_never_publishes(self, run):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory, output = root / "release-images", root / "output"
            os.environ["GITHUB_OUTPUT"] = str(output)
            digests = archive_set(directory)
            receipt = images.build_receipt(directory, "1.88.0", digests)
            self.assertEqual(receipt.splitlines(), [receipt])
            with patch.object(images, "build", return_value=digests), patch.object(images, "smoke") as smoke:
                smoke.side_effect = ValueError("smoke failed")
                with self.assertRaisesRegex(ValueError, "smoke failed"):
                    workflow("build", root)
                self.assertFalse(output.exists() and output.stat().st_size)
                smoke.side_effect = None
                workflow("build", root)
                smoke.assert_called_with(directory, "1.88.0", digests)
            self.assertEqual(output.read_text(encoding="utf-8"), "verified_images=" + receipt + "\n")
            os.environ["FORGEPILOT_VERIFIED_IMAGES"] = receipt
            # A separate job receives identical bytes under a different runner path.
            publisher = root / "publisher"
            publisher.mkdir()
            downloaded = publisher / "release-images"
            archive_set(downloaded)
            run.side_effect = lambda cmd, **kw: subprocess.CompletedProcess(cmd, 0, stdout=raw_index(cmd[-1]))
            workflow("verify", publisher)
            self.assertCountEqual([c.args[0] for c in run.call_args_list], [
                ["skopeo", "inspect", "--raw", images.archive(downloaded, name)] for name in images.IMAGES
            ])

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_verify_and_publish_refuse_mismatched_build_before_first_copy(self, run):
        for case in ("missing", "empty", "newline", "missing tar", "swapped", "layer",
                     "index", "version", "commit", "repo"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, ENV):
                root = Path(tmp)
                directory, summary = root / "release-images", root / "summary"
                os.environ["GITHUB_STEP_SUMMARY"] = str(summary)
                receipt = images.build_receipt(directory, "1.88.0", archive_set(directory))
                os.environ["FORGEPILOT_VERIFIED_IMAGES"] = receipt
                number = "1.88.0"
                if case == "missing":
                    del os.environ["FORGEPILOT_VERIFIED_IMAGES"]
                elif case == "empty":
                    os.environ["FORGEPILOT_VERIFIED_IMAGES"] = ""
                elif case == "newline":
                    os.environ["FORGEPILOT_VERIFIED_IMAGES"] += "\n"
                elif case == "missing tar":
                    (directory / "gateway.tar").unlink()
                elif case == "swapped":
                    a, b = directory / "server.tar", directory / "runner.tar"
                    first = a.read_bytes()
                    a.write_bytes(b.read_bytes())
                    b.write_bytes(first)
                elif case == "layer":
                    # Keep the reported index unchanged, even for the final archive.
                    last = directory / "gateway.tar"
                    last.write_bytes(last.read_bytes()[:-1] + b"!")
                elif case == "version":
                    number = "1.89.0"
                elif case == "commit":
                    os.environ["GITHUB_SHA"] = "b" * 40
                elif case == "repo":
                    os.environ["GITHUB_REPOSITORY"] = "other/forgepilot"

                def inspect(cmd, **kwargs):
                    raw = raw_index(cmd[-1])
                    if case == "index" and cmd[-1].endswith("gateway.tar"):
                        raw += b" "
                    return subprocess.CompletedProcess(cmd, 0, stdout=raw)

                run.reset_mock()
                run.side_effect = inspect
                failure = (ValueError, FileNotFoundError) if case == "missing tar" else ValueError
                with self.assertRaises(failure):
                    workflow("verify", root, number)
                with self.assertRaises(failure):
                    images.publish(directory, number, 42)
                self.assertFalse(any("copy" in c.args[0] for c in run.call_args_list))
                self.assertFalse(summary.exists() and summary.stat().st_size)

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_versioned_publication_and_latest_guard(self, run):
        for latest in ("42", "43"):
            with self.subTest(latest=latest), tempfile.TemporaryDirectory() as directory:
                summary = Path(directory) / "summary"
                os.environ["GITHUB_STEP_SUMMARY"] = str(summary)
                digests = archive_set(Path(directory))
                os.environ["FORGEPILOT_VERIFIED_IMAGES"] = images.build_receipt(Path(directory), "1.88.0", digests)
                run.reset_mock()
                run.side_effect = lambda cmd, **kw: subprocess.CompletedProcess(
                    cmd, 0, stdout=latest if cmd[0] == "gh" else raw_index(cmd[-1]))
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
                for name, digest in digests.items():
                    self.assertIn(f"https://github.com/destoryD/forgepilot/pkgs/container/forgepilot-{name}",
                                  summary.read_text(encoding="utf-8"))
                    self.assertIn(f"docker pull ghcr.io/destoryd/forgepilot-{name}@{digest}",
                                  summary.read_text(encoding="utf-8"))

    @patch.dict(os.environ, ENV)
    @patch("subprocess.run")
    def test_reject_partial_archive_set_and_changed_remote_digest(self, run):
        for broken in ("gateway.tar", "docker://"):
            def reply(cmd, **kwargs):
                data = raw_index(cmd[-1])
                if cmd[1] == "inspect" and broken in cmd[-1]:
                    data = data + b" " if broken == "docker://" else index("linux/amd64")
                return subprocess.CompletedProcess(cmd, 0, stdout=data)

            run.reset_mock()
            run.side_effect = reply
            with self.subTest(broken=broken), tempfile.TemporaryDirectory() as tmp:
                directory, summary = Path(tmp), Path(tmp) / "summary"
                os.environ["GITHUB_STEP_SUMMARY"] = str(summary)
                os.environ["FORGEPILOT_VERIFIED_IMAGES"] = images.build_receipt(
                    directory, "1.88.0", archive_set(directory))
                with self.assertRaises(ValueError):
                    images.publish(directory, "1.88.0", 42)
                self.assertFalse(summary.exists() and summary.stat().st_size)
            copies = [call for call in run.call_args_list if call.args[0][1] == "copy"]
            self.assertEqual(len(copies), int(broken == "docker://"))

    @patch.dict(os.environ, {"RUNNER_TEMP": ".", "GITHUB_EVENT_PATH": "event.json"})
    @patch("subprocess.run")
    def test_published_release_uploads_only_downloaded_packages(self, run):
        event = {"action": "published", "release": {
            "id": 42, "tag_name": "v1.88.0", "draft": False, "prerelease": False,
        }}
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, ENV):
            root = Path(tmp)
            directory = root / "release-images"
            summary = root / "summary"
            os.environ.update(RUNNER_TEMP=tmp, GITHUB_EVENT_NAME="release",
                              GITHUB_STEP_SUMMARY=str(summary))
            digests = archive_set(directory)
            os.environ["FORGEPILOT_VERIFIED_IMAGES"] = images.build_receipt(directory, "1.88.0", digests)
            run.side_effect = lambda cmd, **kw: subprocess.CompletedProcess(
                cmd, 0, stdout="43" if cmd[0] == "gh" else raw_index(cmd[-1]))
            with patch.object(Path, "read_text", side_effect=[json.dumps(event), SOURCE]):
                images.main("publish")
            commands = [c.args[0] for c in run.call_args_list]
            self.assertEqual([cmd for cmd in commands if cmd[0] == "docker"], [
                ["docker", "pull", f"ghcr.io/destoryd/forgepilot-{name}@{digest}"]
                for name, digest in digests.items()
            ])
            copies = [cmd[-2:] for cmd in commands if cmd[1] == "copy"]
            self.assertEqual(copies, [[images.archive(directory, name),
                                       f"docker://ghcr.io/destoryd/forgepilot-{name}:1.88.0"]
                                      for name in images.IMAGES])
            self.assertEqual(summary.read_text(encoding="utf-8").count("docker pull "), 6)

    @patch.dict(os.environ, {"RUNNER_TEMP": ".", "GITHUB_EVENT_PATH": "event.json"})
    @patch("subprocess.run")
    def test_reject_unqualified_publication_events(self, run):
        for name, action, draft, prerelease in (
            ("workflow_dispatch", "", False, False), ("push", "", False, False),
            ("release", "edited", False, False), ("release", "published", True, False),
            ("release", "published", False, True),
        ):
            os.environ["GITHUB_EVENT_NAME"] = name
            event = {"action": action, "release": {
                "draft": draft, "prerelease": prerelease, "tag_name": "v1.88.0",
            }}
            with patch.object(Path, "read_text", side_effect=[json.dumps(event), SOURCE]), self.assertRaises(ValueError):
                images.main("publish")
        run.assert_not_called()

    @patch.dict(os.environ, PUSH_ENV)
    @patch("subprocess.check_output")
    @patch("subprocess.run")
    def test_main_version_change_uploads_only_a_commit_specific_preview(self, run, git):
        git.return_value = SOURCE.replace("1.88.0", "1.87.0")
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            directory, output, summary = root / "release-images", root / "output", root / "summary"
            os.environ.update(RUNNER_TEMP=tmp, GITHUB_OUTPUT=str(output), GITHUB_STEP_SUMMARY=str(summary))
            digests = archive_set(directory)
            with patch.object(images, "build", return_value=digests), patch.object(images, "smoke"), \
                    patch.object(Path, "read_text", side_effect=[json.dumps(PUSH), SOURCE]):
                images.main("build")
            result = dict(line.split("=", 1) for line in output.read_text(encoding="utf-8").splitlines())
            self.assertEqual(result["publish"], "true")
            os.environ["FORGEPILOT_VERIFIED_IMAGES"] = result["verified_images"]
            run.side_effect = lambda cmd, **kw: subprocess.CompletedProcess(cmd, 0, stdout=raw_index(cmd[-1]))
            with patch.object(Path, "read_text", side_effect=[json.dumps(PUSH), SOURCE]):
                images.main("publish")
            self.assertEqual(git.call_count, 2)
            git.assert_called_with(["git", "show", PUSH["before"] + ":internal/pilot/settings.go"], encoding="utf-8")
            commands = [call.args[0] for call in run.call_args_list]
            self.assertFalse(any(cmd[0] == "gh" for cmd in commands))
            tag = "1.88.0-preview-aaaaaaaaaaaa"
            self.assertEqual([cmd[-1] for cmd in commands if cmd[1] == "copy"], [
                f"docker://ghcr.io/destoryd/forgepilot-{name}:{tag}" for name in images.IMAGES
            ])
            self.assertEqual([cmd for cmd in commands if cmd[0] == "docker"], [
                ["docker", "pull", f"ghcr.io/destoryd/forgepilot-{name}@{digest}"]
                for name, digest in digests.items()
            ])
            text = summary.read_text(encoding="utf-8")
            self.assertNotIn("latest", text)
            self.assertEqual(text.count("docker pull "), 6)
            self.assertEqual(text.count(":" + tag), 3)

    @patch.dict(os.environ, dict(PUSH_ENV, RUNNER_TEMP="."))
    @patch("subprocess.check_output", return_value=SOURCE)
    @patch("subprocess.run")
    def test_unchanged_version_invalid_push_and_wrong_ref_cannot_publish(self, run, git):
        for change in ({}, {"ref": "refs/heads/test"}, {"created": True}, {"deleted": True},
                       {"forced": True}, {"before": "0" * 40}, {"before": "HEAD^"}, {"after": "c" * 40}):
            with self.subTest(change=change), patch.object(Path, "read_text", side_effect=[
                json.dumps(dict(PUSH, **change)), SOURCE,
            ]), self.assertRaisesRegex(ValueError, "main version change"):
                images.main("publish")
        os.environ["GITHUB_REF"] = "refs/tags/v1.88.0"
        self.assertEqual(images.preview_tag(PUSH, "1.89.0"), "")
        git.assert_called_once()
        run.assert_not_called()

    @patch.dict(os.environ, PUSH_ENV)
    @patch("subprocess.run")
    def test_failed_pull_suppresses_summary_and_latest(self, run):
        def reply(cmd, **kwargs):
            if cmd[:2] == ["docker", "pull"]:
                raise subprocess.CalledProcessError(1, cmd)
            return subprocess.CompletedProcess(cmd, 0, stdout=raw_index(cmd[-1]))

        run.side_effect = reply
        with tempfile.TemporaryDirectory() as tmp:
            directory, summary = Path(tmp), Path(tmp) / "summary"
            os.environ["GITHUB_STEP_SUMMARY"] = str(summary)
            os.environ["FORGEPILOT_VERIFIED_IMAGES"] = images.build_receipt(
                directory, "1.88.0", archive_set(directory))
            with self.assertRaises(subprocess.CalledProcessError):
                images.publish(directory, "1.88.0", 42)
            self.assertFalse(summary.exists())
            self.assertFalse(any(c.args[0][0] == "gh" for c in run.call_args_list))


if __name__ == "__main__":
    unittest.main()
