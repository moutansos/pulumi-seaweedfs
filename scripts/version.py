#!/usr/bin/env python3
"""Release versions.

  version.py next <patch|minor|major> <true|false>
      Print the next version from the repository's v* tags. The second
      argument asks for a release candidate, X.Y.Z-rc.N.

  version.py set <version>
      Write <version> everywhere the repository records it, except the
      generated schema and SDKs; run `make codegen VERSION=<version>` after.

Releases are X.Y.Z or X.Y.Z-rc.N. Release candidates count up from rc.1 for
each target version and do not move the stable baseline: after 0.2.0-rc.1, a
minor release is 0.2.0.
"""
import re
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
N = r"(0|[1-9]\d*)"
VERSION_RE = re.compile(rf"^{N}\.{N}\.{N}(?:-rc\.([1-9]\d*))?$")
GO_MODULE = "github.com/moutansos/pulumi-seaweedfs/sdk"


def parse(version):
    m = VERSION_RE.match(version)
    if not m:
        raise ValueError(f"{version!r} is not X.Y.Z or X.Y.Z-rc.N")
    major, minor, patch, rc = m.groups()
    return int(major), int(minor), int(patch), (int(rc) if rc else None)


def go_module(root=ROOT):
    m = re.search(r"^module (\S+)$", (root / "sdk" / "go.mod").read_text(), re.MULTILINE)
    return m.group(1)


def next_version(tags, bump, candidate, module=GO_MODULE):
    """Compute the next version from existing tags (with or without the v)."""
    releases = []
    for tag in tags:
        try:
            releases.append(parse(tag.removeprefix("v")))
        except ValueError:
            continue
    stable = [r[:3] for r in releases if r[3] is None]
    major, minor, patch = max(stable, default=(0, 0, 0))
    if bump == "major":
        target = (major + 1, 0, 0)
    elif bump == "minor":
        target = (major, minor + 1, 0)
    elif bump == "patch":
        target = (major, minor, patch + 1)
    else:
        raise ValueError(f"unknown bump {bump!r}; use patch, minor, or major")
    base = "%d.%d.%d" % target
    if target[0] >= 2 and not module.endswith(f"/v{target[0]}"):
        # Go requires the module path to end in /vN from v2 on.
        raise ValueError(f"v{base} needs the Go SDK module path changed to {GO_MODULE}/v{target[0]} first")
    if target in stable:
        raise ValueError(f"v{base} is already released")
    if not candidate:
        return base
    rcs = [r[3] for r in releases if r[:3] == target and r[3] is not None]
    return f"{base}-rc.{max(rcs, default=0) + 1}"


def pep440(version):
    """The Python package version: 1.2.3-rc.4 becomes 1.2.3rc4."""
    major, minor, patch, rc = parse(version)
    return f"{major}.{minor}.{patch}" + (f"rc{rc}" if rc is not None else "")


# (file, pattern with one group for the old version, formatter)
LOCATIONS = [
    ("Makefile", r"^VERSION\s*\?= (\S+)$", str),
    ("provider/cmd/pulumi-resource-seaweedfs/main.go", r'^var Version = "([^"]+)"$', str),
    ("examples/typescript/package.json", r'"@moutansos/pulumi-seaweedfs": "([^"]+)"', str),
    ("examples/javascript/package.json", r'"@moutansos/pulumi-seaweedfs": "([^"]+)"', str),
    ("examples/python/requirements.txt", r"^pulumi-seaweedfs==(\S+)$", pep440),
    ("examples/csharp/SeaweedfsExample.csproj", r'Include="Moutansos.Seaweedfs" Version="([^"]+)"', str),
    ("examples/fsharp/SeaweedfsExample.fsproj", r'Include="Moutansos.Seaweedfs" Version="([^"]+)"', str),
    ("examples/java/build.gradle", r'"io\.github\.moutansos:seaweedfs:([^"]+)"', str),
    ("examples/hcl/main.tf", r'^\s*version = "([^"]+)"$', str),
    ("docs/_index.md", r'^\s*version = "([^"]+)"$', str),
    ("examples/go/go.mod", r"^\tgithub\.com/moutansos/pulumi-seaweedfs/sdk v(\S+)$", str),
]


def set_version(version, root=ROOT):
    parse(version)
    for name, pattern, fmt in LOCATIONS:
        path = root / name
        text = path.read_text()
        regex = re.compile(pattern, re.MULTILINE)
        matches = list(regex.finditer(text))
        if len(matches) != 1:
            raise ValueError(f"{name}: expected one version, found {len(matches)}")
        m = matches[0]
        text = text[: m.start(1)] + fmt(version) + text[m.end(1):]
        path.write_text(text)


def main(argv):
    if len(argv) == 4 and argv[1] == "next":
        tags = subprocess.run(["git", "tag", "--list", "v*"], cwd=ROOT, check=True,
                              capture_output=True, text=True).stdout.split()
        print(next_version(tags, argv[2], argv[3] == "true", go_module()))
    elif len(argv) == 3 and argv[1] == "set":
        set_version(argv[2])
    else:
        sys.exit(__doc__)


if __name__ == "__main__":
    try:
        main(sys.argv)
    except ValueError as e:
        sys.exit(f"error: {e}")
