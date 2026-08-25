#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import hashlib
import hmac
import json
import sys
from pathlib import Path


INVENTORY = Path("/usr/share/rms-local/build-inventory.json")


def sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def verify(path: Path, expected: str) -> None:
    if not path.is_file():
        raise SystemExit(f"inventoried file is missing: {path}")
    actual = sha256(path)
    if not hmac.compare_digest(actual, expected):
        raise SystemExit(f"inventoried file checksum mismatch: {path}")


def main() -> None:
    inventory = json.loads(INVENTORY.read_text())
    if inventory.get("schema_version") != 1:
        raise SystemExit("unsupported RMS local build inventory schema")
    for executable in inventory.get("executables", []):
        verify(Path(executable["path"]), executable["sha256"])
    packages = inventory["os_packages"]
    verify(Path(packages["path"]), packages["sha256"])
    print(f"verified {len(inventory['executables'])} application executables")


if __name__ == "__main__":
    main()
