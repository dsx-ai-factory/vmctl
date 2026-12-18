#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT

set -euo pipefail

if [[ $# != 3 || -z "$2" || -z "$3" || ( "$1" != build && "$1" != pack ) ]]; then
  printf 'Usage: %s build CACHE_DIRECTORY OUTPUT.tar.gz\n       %s pack RUNTIME_DIRECTORY OUTPUT.tar.gz\n' \
    "${0##*/}" "${0##*/}" >&2
  exit 2
fi
if [[ -e "$3" || -L "$3" ]]; then
  printf 'VMM archive already exists.\n  output path: %s\n  hint: choose a new output path\n' "$3" >&2
  exit 1
fi
command -v python3 >/dev/null || { printf 'VMM packaging requires Python 3.\n' >&2; exit 1; }
runtime=$2
if [[ "$1" == build ]]; then
  command -v vm >/dev/null || { printf 'VMM build requires vm in PATH.\n' >&2; exit 1; }
  runtime=$(vm host qemu-build "$2")
  if [[ -z "$runtime" ]]; then
    printf 'The VMM build returned no runtime directory.\n' >&2
    exit 1
  fi
fi

python3 - "$runtime" "$3" <<'PY'
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tarfile
import tempfile


class CheckedReader:
    """Hash exactly the bytes written to the archive."""
    def __init__(self, source):
        self.source = source
        self.digest = hashlib.sha256()

    def read(self, size):
        data = self.source.read(size)
        self.digest.update(data)
        return data


def package(runtime, output):
    root = runtime.resolve(strict=True)
    if root in output.resolve().parents:
        raise ValueError("choose an archive path outside the runtime directory")
    manifest = root / "vmctl-runtime.json"
    if manifest.is_symlink() or not manifest.is_file():
        raise ValueError(f"expected a regular file at {manifest}")
    raw = manifest.read_bytes()
    metadata = json.loads(raw)
    if not isinstance(metadata, dict) or not isinstance(metadata.get("files"), dict):
        raise ValueError("expected a runtime manifest with a file inventory")
    for key in ("build_id", "version", "host_architecture"):
        if not isinstance(metadata.get(key), str) or not metadata[key].strip():
            raise ValueError(f"missing runtime manifest value for {key}")
    if not re.fullmatch("[0-9a-f]{64}", metadata["build_id"]):
        raise ValueError("expected a 64-character lowercase hexadecimal build ID")
    for guest in ("x86_64", "aarch64"):
        executable = root / "bin" / f"qemu-system-{guest}"
        if not executable.is_file() or not executable.stat().st_mode & 0o111:
            raise ValueError(f"expected an executable at {executable}")
    inventory = dict(metadata["files"])
    if manifest.name in inventory:
        raise ValueError("the file inventory cannot include its own manifest")
    inventory[manifest.name] = hashlib.sha256(raw).hexdigest()
    remaining = 8 << 30  # Match the installer extraction limit.

    def add_directory(archive, directory):
        nonlocal remaining
        for path in sorted(directory.iterdir()):
            name = path.relative_to(root).as_posix()
            # Fresh headers normalize owners and timestamps. Store regular
            # files independently because the installer rejects hard links.
            header = tarfile.TarInfo(name)
            if path.is_symlink():
                target = os.readlink(path)
                relative = os.path.normpath(os.path.join(os.path.dirname(name), target))
                if (os.path.isabs(target) or relative == ".." or relative.startswith("../")
                        or root not in path.resolve(strict=True).parents):
                    raise ValueError(f"unsafe runtime symlink at {name}")
                header.type, header.linkname, header.mode = tarfile.SYMTYPE, target, 0o777
                archive.addfile(header)
                actual = hashlib.sha256(b"symlink:" + os.fsencode(target)).hexdigest()
            elif path.is_dir():
                header.type, header.mode = tarfile.DIRTYPE, 0o755
                archive.addfile(header)
                add_directory(archive, path)
                continue
            elif path.is_file():
                info = path.stat()
                header.mode = 0o755 if info.st_mode & 0o111 else 0o644
                header.size = info.st_size
                remaining -= header.size
                if remaining < 0:
                    raise ValueError("runtime exceeds the 8 GiB extraction limit")
                with path.open("rb") as source:
                    reader = CheckedReader(source)
                    archive.addfile(header, reader)
                    actual = reader.digest.hexdigest()
            else:
                raise ValueError(f"unsupported runtime entry at {name}")
            if inventory.pop(name, None) != actual:
                raise ValueError(f"runtime inventory mismatch at {name}")

    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=output.parent) as staged:
        with gzip.GzipFile(filename="", fileobj=staged, mode="wb", mtime=0) as zipped:
            with tarfile.open(mode="w|", fileobj=zipped) as archive:
                add_directory(archive, root)
        if inventory:
            raise ValueError(f"missing runtime file {min(inventory)}")
        staged.seek(0)
        digest = hashlib.sha256()
        for chunk in iter(lambda: staged.read(1 << 20), b""):
            digest.update(chunk)
        os.link(staged.name, output)  # Publish atomically without replacing a prior build.
    return dict(archive=str(output), sha256=digest.hexdigest(), build_id=metadata["build_id"],
                version=metadata["version"], host_architecture=metadata["host_architecture"])


try:
    print(json.dumps(package(Path(sys.argv[1]), Path(sys.argv[2]))))
except (OSError, RuntimeError, ValueError, tarfile.TarError) as error:
    raise SystemExit(f"VMM archive could not be created.\n  runtime directory: {sys.argv[1]}\n  problem: {error}")
PY
