"""Read component versions and publish the complete set of signed release assets."""

import base64
import json
import os
from pathlib import Path
import re
import subprocess
import sys


DIST = Path("dist")
TARGETS = {
    "agent": ("darwin-arm64", "linux-amd64", "linux-arm64", "linux-mipsle-softfloat", "windows-amd64"),
    "server": ("linux-amd64",),
}
STABLE = r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}"
TAG = re.compile(rf"(?:(?:agent|server)-)?v({STABLE})")


def component_versions():
    versions = json.loads(Path("release-versions.json").read_text())
    if versions.keys() != TARGETS.keys() or not all(re.fullmatch(STABLE, v) for v in versions.values()):
        sys.exit("release-versions.json requires stable X.Y.Z versions for agent and server")
    return versions


def view(*tag):
    # Without a tag, gh reads the same /releases/latest endpoint as the updater.
    result = subprocess.run(["gh", "release", "view", *tag, "--json", "tagName,isDraft,assets"],
                            capture_output=True, text=True)
    if result.returncode and result.stderr.strip() == "release not found":
        return None
    if result.returncode:
        sys.exit(result.stderr.strip() or "could not read GitHub Release")
    return json.loads(result.stdout)


def publish(tag):
    match = TAG.fullmatch(tag)
    if not match:
        sys.exit(f"unsupported release tag: {tag}")
    versions = component_versions()
    current = view(tag)
    if current is not None and not current["isDraft"]:
        if any(a["name"] == "release.json" and a["state"] == "uploaded" for a in current["assets"]):
            print(f"{tag} is already published")
            return
        sys.exit(f"{tag} is already public without a release.json attachment")

    latest = view()
    previous = TAG.fullmatch(latest["tagName"]) if latest else None
    promote = previous is None or tuple(map(int, match[1].split("."))) >= tuple(map(int, previous[1].split(".")))
    signatures = json.loads((DIST / "release-signatures.json").read_text())
    names = [line.split()[1] for line in (DIST / "SHA256SUMS").read_text().splitlines()]
    if current is None:
        subprocess.run(["gh", "release", "create", tag, "--draft", "--verify-tag",
                        "--title", tag, "--generate-notes"], check=True)
    files = [str(DIST / name) for name in [*names, "SHA256SUMS", "release-signatures.json"]]
    subprocess.run(["gh", "release", "upload", tag, *files, "--clobber"], check=True)
    uploaded = {asset["name"]: asset for asset in view(tag)["assets"]}
    # Draft attachment URLs may contain a temporary untagged-* identifier.
    base = f"{os.environ['GITHUB_SERVER_URL']}/{os.environ['GITHUB_REPOSITORY']}/releases/download/{tag}"
    index = {}
    for name, targets in TARGETS.items():
        assets = {}
        for target in targets:
            filename = f"probex-{name}-{target}" + (".exe" if target.startswith("windows-") else "")
            asset, signed = uploaded[filename], signatures[filename]
            if asset["state"] != "uploaded" or asset["digest"] != "sha256:" + signed["sha256"]:
                sys.exit(f"{tag}: uploaded {filename} does not match the signed binary")
            if len(base64.b64decode(signed["signature"], validate=True)) != 64:
                sys.exit(f"{tag}: invalid signature for {filename}")
            assets[target] = {"url": f"{base}/{filename}", "sha256": signed["sha256"], "signature": signed["signature"]}
        index[name] = {"version": versions[name], "assets": assets}
    manifest = DIST / "release.json"
    manifest.write_text(json.dumps(index, indent=2) + "\n")
    subprocess.run(["gh", "release", "upload", tag, str(manifest), "--clobber"], check=True)
    subprocess.run(["gh", "release", "edit", tag, "--draft=false", f"--latest={str(promote).lower()}"], check=True)


if __name__ == "__main__":
    if sys.argv[1:] == ["versions"]:
        versions = component_versions()
        print(versions["agent"], versions["server"])
    elif len(sys.argv) == 3 and sys.argv[1] == "publish":
        publish(sys.argv[2])
    else:
        sys.exit("usage: release.py versions | publish TAG")
