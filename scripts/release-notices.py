#!/usr/bin/env python3
"""Run from the repo root: python3 scripts/release-notices.py > THIRD_PARTY_NOTICES.txt"""

import os
from pathlib import Path
import re
import subprocess
import sys


TARGETS = ("linux/amd64", "linux/arm64", "windows/amd64")
PACKAGE = (
    "{{if .Standard}}Go\t\t{{.Dir}}"
    "{{else if not .Module.Main}}"
    "{{.Module.Path}} {{.Module.Version}}\t{{.Module.Dir}}\t{{.Dir}}"
    "{{end}}"
)
LICENSE = re.compile(r"(?:licen[cs]e|copying)(?:\.(?:txt|md|rst))?", re.I)
NOTICE = re.compile(r"(?:go-license|copyright|notice|patents|authors)(?:\.(?:txt|md|rst))?", re.I)


def dependencies():
    goroot, version = subprocess.check_output(["go", "env", "GOROOT", "GOVERSION"], text=True).splitlines()
    modules = {}
    for target in TARGETS:
        goos, goarch = target.split("/")
        packages = subprocess.check_output(
            ["go", "list", "-mod=readonly", "-deps", "-f", PACKAGE, "./cmd/hostmesh-mcp"],
            env=dict(os.environ, GOOS=goos, GOARCH=goarch, CGO_ENABLED="0"),
            text=True,
        )
        for line in packages.splitlines():
            if not line:
                continue
            name, root, directory = line.split("\t")
            if name == "Go":
                name, root = f"Go runtime and standard library ({version})", goroot
            root = Path(root)
            # Include package-specific licenses and Go's vendored dependencies.
            relative = Path(directory).relative_to(root)
            directories = modules.setdefault((name, root), set())
            directories.add(relative)
            directories.update(relative.parents)
    return modules


def main():
    sections = ["hostmesh-mcp third-party notices", "Release targets: " + ", ".join(TARGETS)]
    for (name, root), directories in sorted(dependencies().items()):
        sections.append("=" * 72 + "\n" + name)
        licensed = False
        for directory in sorted(directories):
            for path in sorted((root / directory).iterdir()):
                if not (LICENSE.fullmatch(path.name) or NOTICE.fullmatch(path.name)) or not path.is_file():
                    continue
                text = path.read_text(encoding="utf-8")
                if path.parent == root and LICENSE.fullmatch(path.name) and text.strip():
                    licensed = True
                sections.append(f"--- {path.relative_to(root).as_posix()} ---\n{text}")
        if not licensed:
            raise SystemExit(f"Missing root license for {name}")
    sys.stdout.buffer.write(("\n\n".join(sections) + "\n").encode("utf-8"))


if __name__ == "__main__":
    main()
