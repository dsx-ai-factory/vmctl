#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Release a preloaded image's compressed layers through containerd GC."""
import hashlib
import json
import os
import re
import subprocess
import sys
import uuid

LAYER_LABEL = "containerd.io/gc.ref.content.l."
CONFIG_LABEL = "containerd.io/gc.ref.content.config"
SNAPSHOT_LABEL = "containerd.io/gc.ref.snapshot.overlayfs"


def digest(value):
    if not isinstance(value, str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", value):
        raise ValueError("expected a SHA-256 content digest")
    return value


def run_ctr(*args):
    command = [os.environ.get("VM_NICO_MICROK8S_COMMAND", "/snap/bin/microk8s"), "ctr", *args]
    return subprocess.check_output(command, timeout=180, stderr=subprocess.PIPE)


class Cleanup:
    def __init__(self, run=run_ctr):
        self.run = run

    def document(self, reference):
        raw = self.run("content", "get", digest(reference))
        if "sha256:" + hashlib.sha256(raw).hexdigest() != reference:
            raise ValueError("containerd content does not match its digest")
        return json.loads(raw)

    def labels(self, reference):
        output = self.run("content", "label", reference).decode().strip()
        return dict(item.split("=", 1) for item in output.split(",") if item)

    def plan(self, reference, architecture):
        rows = self.run("images", "ls", "name==" + reference).decode().splitlines()[1:]
        rows = [row.split() for row in rows if row.strip()]
        if len(rows) != 1 or len(rows[0]) < 3 or rows[0][0] != reference:
            raise ValueError("expected exactly one preloaded image reference")
        manifest = digest(rows[0][2])
        for _ in range(8):
            document = self.document(manifest)
            if "manifests" not in document:
                break
            platforms = [child for child in document["manifests"]
                         if child.get("platform", {}).get("architecture") == architecture
                         and child.get("platform", {}).get("os") == "linux"]
            if len(platforms) != 1:
                raise ValueError("expected exactly one image manifest for linux/" + architecture)
            manifest = digest(platforms[0]["digest"])
        else:
            raise ValueError("image index nesting exceeds the supported depth")
        config_digest = digest(document["config"]["digest"])
        config = self.document(config_digest)
        if config.get("architecture") != architecture or config.get("os") != "linux":
            raise ValueError("image config does not match linux/" + architecture)
        diffs = config["rootfs"]["diff_ids"]
        layers = document["layers"]
        if config["rootfs"].get("type") != "layers" or not diffs or len(diffs) != len(layers):
            raise ValueError("image config and manifest layer counts differ")
        chain = None
        for value in diffs:
            value = digest(value)
            chain = value if chain is None else "sha256:" + hashlib.sha256((chain + " " + value).encode()).hexdigest()
        snapshot = json.loads(self.run("snapshots", "--snapshotter", "overlayfs", "info", chain))
        if snapshot.get("Kind") != "Committed" or snapshot.get("Name") != chain:
            raise ValueError("image has no matching committed overlayfs snapshot")
        if self.labels(config_digest).get(SNAPSHOT_LABEL) != chain:
            raise ValueError("image config does not retain its unpacked snapshot")
        labels = self.labels(manifest)
        if labels.get(CONFIG_LABEL) != config_digest:
            raise ValueError("manifest does not retain its image config")
        layer_digests = {digest(layer["digest"]) for layer in layers}
        release = {key: value for key, value in labels.items() if key.startswith(LAYER_LABEL)}
        if any(not re.fullmatch(re.escape(LAYER_LABEL) + r"[0-9]+", key) for key in release) or not set(release.values()) <= layer_digests:
            raise ValueError("manifest contains an unexpected layer retention label")
        return manifest, config_digest, chain, release, {key: value for key, value in labels.items() if key not in release}

    def discard(self, reference, architecture):
        manifest, config, chain, release, retained = self.plan(reference, architecture)
        if release:
            self.run("content", "label", manifest, *(key + "=" for key in sorted(release)))
        if self.labels(manifest) != retained or self.labels(config).get(SNAPSHOT_LABEL) != chain:
            raise ValueError("image retention references changed during cleanup")
        # Even a retry with no labels left must complete the previous collection.
        # This empty lease owns no resources and expires if the API becomes unavailable.
        lease = "nico-image-cache-" + uuid.uuid4().hex
        self.run("leases", "create", "--id", lease, "--expires", "5m")
        self.run("leases", "delete", "--sync", lease)


def main(args):
    if len(args) != 2:
        print("NICo containerd cache cleanup needs an image and architecture\n  usage: vm-nico-cleanup-containerd-image IMAGE ARCHITECTURE", file=sys.stderr)
        return 2
    image, architecture = args
    if architecture not in ("amd64", "arm64"):
        print(f"NICo containerd cache cleanup has an unsupported architecture\n  architecture: {architecture}\n  expected architectures: amd64, arm64", file=sys.stderr)
        return 2
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9./:_@-]*", image):
        print("NICo containerd cache cleanup has an invalid image reference", file=sys.stderr)
        return 2
    try:
        Cleanup().discard(image, architecture)
    except (OSError, ValueError, KeyError, TypeError, AttributeError, subprocess.SubprocessError) as exc:
        print(f"NICo containerd cache cleanup failed\n  image: {image}\n  system error: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
