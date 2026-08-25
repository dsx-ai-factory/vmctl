#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import datetime
import hashlib
import json
import subprocess
import sys
from pathlib import Path


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def main() -> None:
    if len(sys.argv) != 5:
        raise SystemExit("usage: finalize-inventory TEMPLATE RUSTC_VERSION CARGO_VERSION OUTPUT")
    template, rustc_version, cargo_version, output = map(Path, sys.argv[1:])
    inventory = json.loads(template.read_text())
    inventory["generated_at"] = datetime.datetime.now(datetime.timezone.utc).isoformat()
    inventory["build"]["rustc"] = rustc_version.read_text().strip()
    inventory["build"]["cargo"] = cargo_version.read_text().strip()
    for executable in inventory["executables"]:
        path = Path(executable["path"])
        if not path.is_file():
            raise SystemExit(f"inventoried executable is missing: {path}")
        executable["sha256"] = sha256(path)
        executable["size_bytes"] = path.stat().st_size
        version_args = executable.pop("version_args", None)
        if version_args:
            result = subprocess.run(
                [str(path), *version_args], check=True, text=True,
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            )
            executable["version"] = result.stdout.strip()
    packages = Path(inventory["os_packages"]["path"])
    inventory["os_packages"]["sha256"] = sha256(packages)
    output.write_text(json.dumps(inventory, indent=2, sort_keys=True) + "\n")


if __name__ == "__main__":
    main()
