#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Enable CRI layer collection without rewriting MicroK8s template variables."""
import os
from pathlib import Path
import re
import stat
import sys
import tempfile
import tomllib


def render(text):
    versions = re.findall(r"(?m)^[ \t]*version[ \t]*=[ \t]*([23])[ \t]*(?:#.*)?$", text)
    if len(versions) != 1:
        raise ValueError("expected containerd configuration version 2 or 3")
    if versions[0] == "2":
        table = {"plugins": {"io.containerd.grpc.v1.cri": {"containerd": {}}}}
    else:
        table = {"plugins": {"io.containerd.cri.v1.images": {}}}
    headers = list(re.finditer(r"(?m)^[ \t]*\[[^\n]+\][ \t]*(?:#.*)?$", text))
    matches = []
    for i, header in enumerate(headers):
        if tomllib.loads(header.group()) == table:
            matches.append((header.end(), headers[i + 1].start() if i + 1 < len(headers) else len(text)))
    if len(matches) != 1:
        raise ValueError("expected exactly one CRI image storage table")
    start, end = matches[0]
    body = text[start:end]
    assignments = re.findall(r"(?m)^[ \t]*discard_unpacked_layers[ \t]*=", body)
    if len(assignments) > 1:
        raise ValueError("discard_unpacked_layers is defined more than once")
    if assignments:
        body, count = re.subn(
            r"(?m)^([ \t]*discard_unpacked_layers[ \t]*=[ \t]*)(?:true|false)([ \t]*(?:#.*)?)$",
            r"\g<1>true\g<2>", body)
        if count != 1:
            raise ValueError("discard_unpacked_layers must be a boolean")
    else:
        body = "\n    discard_unpacked_layers = true" + body
        if not body.endswith("\n"):
            body += "\n"
    return text[:start] + body + text[end:]


def configure(template, pending):
    original = template.read_text()
    updated = render(original)
    if updated == original:
        return
    metadata = template.stat()
    # Persist restart intent first. A failed edit/restart is retried on next boot.
    pending.parent.mkdir(parents=True, exist_ok=True)
    pending.touch(mode=0o600)
    with tempfile.TemporaryDirectory(prefix=".nico-containerd-", dir=template.parent) as directory:
        replacement = Path(directory) / "template"
        with replacement.open("w") as stream:
            stream.write(updated)
            stream.flush()
            os.fsync(stream.fileno())
        replacement.chmod(stat.S_IMODE(metadata.st_mode))
        owner = replacement.stat()
        if (owner.st_uid, owner.st_gid) != (metadata.st_uid, metadata.st_gid):
            os.chown(replacement, metadata.st_uid, metadata.st_gid)
        os.replace(replacement, template)


def main(args):
    if len(args) != 2:
        print("NICo containerd storage configuration needs two paths\n  usage: vm-nico-configure-containerd-storage TEMPLATE RESTART_MARKER", file=sys.stderr)
        return 2
    try:
        configure(Path(args[0]), Path(args[1]))
    except (OSError, ValueError) as exc:
        print(f"NICo containerd storage configuration failed\n  expected template: {args[0]}\n  system error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
