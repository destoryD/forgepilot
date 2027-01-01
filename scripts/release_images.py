"""Build checked multi-platform OCI archives and publish the same bytes on a release."""

import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import subprocess
import sys


IMAGES = ("server", "runner", "gateway")
PLATFORMS = ("linux/amd64", "linux/arm64")


def version(source, tag):
    # Match the deployment wizard's canonical numeric release tags.
    match = re.search(r'^const SoftwareVersion = "((?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2})"$', source, re.M)
    if not match or len(match[1]) > 128 or tag not in ("", match[1], "v" + match[1]):
        raise ValueError("Release tag must match SoftwareVersion (X.Y.Z or vX.Y.Z)")
    return match[1]


def check_index(raw):
    index = json.loads(raw)
    platforms = set()
    for entry in index.get("manifests", []):
        platform = entry.get("platform", {})
        platforms.add(f"{platform.get('os')}/{platform.get('architecture')}")
    if not set(PLATFORMS).issubset(platforms):
        raise ValueError(f"Missing Linux platform in image index: {sorted(platforms)}")


def inspect(image):
    raw = subprocess.run(["skopeo", "inspect", "--raw", image], check=True, stdout=subprocess.PIPE).stdout
    check_index(raw)
    return "sha256:" + hashlib.sha256(raw).hexdigest()


def archive(directory, name):
    return f"oci-archive:{directory / (name + '.tar')}"


def copy_verified(source, destination, digest):
    subprocess.run([
        "skopeo", "copy", "--all", "--preserve-digests", source, destination,
    ], check=True)
    if inspect(destination) != digest:
        raise ValueError(f"Unexpected digest for {destination}")


def release_labels(component, release):
    return {
        "io.forgepilot.component": component,
        "org.opencontainers.image.source": "https://github.com/" + os.environ["GITHUB_REPOSITORY"],
        "org.opencontainers.image.revision": os.environ["GITHUB_SHA"],
        "org.opencontainers.image.version": release,
    }


def build(directory, release):
    directory.mkdir(parents=True, exist_ok=True)
    digests = {}
    for name in IMAGES:
        target = ["gateway"] if name == "gateway" else ["--target", name, "."]
        labels = []
        for key, value in release_labels(name, release).items():
            labels.extend(("--label", f"{key}={value}"))
        subprocess.run([
            "docker", "buildx", "build", "--platform", ",".join(PLATFORMS),
            *labels,
            "--output", f"type=oci,dest={directory / (name + '.tar')}", *target,
        ], check=True)
        digests[name] = inspect(archive(directory, name))
        print(name, digests[name], flush=True)
    return digests


def smoke(directory, release, digests):
    # Read back just the deployment metadata with the offline installer's
    # inspect template. This also catches lost labels in either OCI copy.
    installer = runpy.run_path(str(Path(__file__).with_name("maintenance.py")))
    pairs = {platform: {} for platform in PLATFORMS}
    for name, digest in digests.items():
        # Exercise the same full-index copy as GHCR, entirely on the build host.
        layout = f"oci:{directory / name}"
        copy_verified(archive(directory, name), layout, digest)
        for platform in PLATFORMS:
            print(f"Checking {name} {release} on {platform}", flush=True)
            arch = platform.split("/")[1]
            local = f"forgepilot-check-{name}:{arch}"
            subprocess.run([
                "skopeo", "--override-arch", arch, "copy",
                layout, f"docker-daemon:{local}",
            ], check=True)
            image = subprocess.check_output(["docker", "image", "inspect", "-f", "{{.Id}}", local], text=True).strip()
            if installer["release_labels"](image) != release_labels(name, release):
                raise ValueError(f"Unexpected {name} release labels on {platform}")
            if name in ("server", "runner"):
                pairs[platform]["forgepilot" if name == "server" else "runner"] = image
            command = [
                "docker", "run", "--rm", "--pull=never", "--network=none",
                "--read-only", "--platform", platform, local,
            ]
            if name == "gateway":
                subprocess.run(command + ["/opt/venv/bin/python", "-c", "import providers, server"], check=True)
            else:
                program = "forgepilot" if name == "server" else "forgepilot-runner"
                result = subprocess.run(command + ["-version"], check=True, stdout=subprocess.PIPE, text=True)
                if result.stdout.strip() != f"{program} {release}":
                    raise ValueError(f"Unexpected {program} version on {platform}")
    for platform, pair in pairs.items():
        print(f"Verifying the prebuilt server and runner pair on {platform}", flush=True)
        installer["check_prebuilt_release"](pair)


def build_receipt(directory, release, digests):
    # Keep this output separate from the artifact. The index identifies what
    # Docker pulls. Hashing the whole archive also covers each stored layer.
    archives = {}
    for name in IMAGES:
        checksum = hashlib.sha256()
        with (directory / (name + ".tar")).open("rb") as source:
            for chunk in iter(lambda: source.read(1024 * 1024), b""):
                checksum.update(chunk)
        archives[name] = {"index": digests[name], "tar": checksum.hexdigest()}
    return json.dumps({
        "repository": os.environ["GITHUB_REPOSITORY"],
        "revision": os.environ["GITHUB_SHA"],
        "version": release,
        "images": archives,
    }, sort_keys=True, separators=(",", ":"))


def verify_archives(directory, release):
    expected = os.environ.get("FORGEPILOT_VERIFIED_IMAGES")
    if not expected:
        raise ValueError("Missing verified image metadata from the build job")
    digests = {name: inspect(archive(directory, name)) for name in IMAGES}
    if build_receipt(directory, release, digests) != expected:
        raise ValueError("Release archives do not match the tested build. Re-run the complete workflow.")
    print(f"Verified all three release archives for {release}", flush=True)
    return digests


def publish(directory, release, release_id):
    repo = os.environ["GITHUB_REPOSITORY"]
    root = "ghcr.io/" + repo.lower()
    # Validate the complete set again before changing any registry tags.
    digests = verify_archives(directory, release)

    def upload(tag):
        for name, digest in digests.items():
            image = f"{root}-{name}"
            destination = f"docker://{image}:{tag}"
            copy_verified(archive(directory, name), destination, digest)
        # List a tag only once all components have passed remote inspection.
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            print(f"### Verified images for `{tag}`\n", file=summary)
            for name, digest in digests.items():
                image = f"{root}-{name}"
                package = image.rsplit("/", 1)[1]
                page = f"https://github.com/{repo}/pkgs/container/{package}"
                print(f"- [{package}]({page}) · `docker pull {image}:{tag}` · `{digest}`", file=summary)
                if tag == release:
                    print(f"  - `docker pull {image}@{digest}`", file=summary)
            print(file=summary)

    upload(release)
    # Re-running an older release must not move the rolling tag backwards.
    latest = subprocess.run(
        ["gh", "api", f"repos/{repo}/releases/latest", "--jq", ".id"],
        check=True, stdout=subprocess.PIPE, text=True,
    ).stdout.strip()
    if latest == str(release_id):
        upload("latest")


def main(command):
    directory = Path(os.environ["RUNNER_TEMP"]) / "release-images"
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text(encoding="utf-8"))
    name = os.environ["GITHUB_EVENT_NAME"]
    tag = ""
    if name == "release":
        release = event["release"]
        tag = release["tag_name"]
        if event["action"] != "published" or release["draft"] or release["prerelease"] or not tag:
            raise ValueError("Expected a published stable release")
    elif name not in ("workflow_dispatch", "push") or command not in ("build", "verify"):
        raise ValueError("Only a published release can push images")
    source = Path("internal/pilot/settings.go").read_text(encoding="utf-8")
    number = version(source, tag)
    if command == "build":
        digests = build(directory, number)
        receipt = build_receipt(directory, number, digests)
        smoke(directory, number, digests)
        if os.environ.get("GITHUB_OUTPUT"):
            with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
                print("verified_images=" + receipt, file=output)
    elif command == "verify":
        verify_archives(directory, number)
    elif command == "publish":
        publish(directory, number, release["id"])
    else:
        raise ValueError("Expected build, verify or publish")


if __name__ == "__main__":
    main(sys.argv[1])
