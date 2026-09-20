#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Check registry references after image-build garbage collection."""

import hashlib
import json
import sys
import urllib.error
import urllib.request


BASE = "http://localhost:32000/v2"
ACCEPT = ", ".join(
    [
        "application/vnd.oci.image.index.v1+json",
        "application/vnd.oci.image.manifest.v1+json",
        "application/vnd.docker.distribution.manifest.list.v2+json",
        "application/vnd.docker.distribution.manifest.v2+json",
    ]
)


def get(path):
    request = urllib.request.Request(BASE + path, headers={"Accept": ACCEPT})
    with urllib.request.urlopen(request, timeout=30) as response:
        return response.read(), response.headers


def verify():
    payload, headers = get("/_catalog")
    repositories = json.loads(payload)["repositories"]
    # The library contains fewer than 100 repositories/tags per repository.
    # Never silently accept a partial catalog if the registry grows past that.
    if headers.get("Link"):
        raise ValueError("registry catalog exceeds the verification page size")
    if "nico/nico-buildcontainer" in repositories:
        raise ValueError("NICo registry still contains the intermediate build container")
    manifests = set()
    blobs = set()

    def visit(repository, reference):
        payload, headers = get(f"/{repository}/manifests/{reference}")
        digest = "sha256:" + hashlib.sha256(payload).hexdigest()
        if headers.get("Docker-Content-Digest") != digest or (
            reference.startswith("sha256:") and reference != digest
        ):
            raise ValueError(f"registry manifest digest mismatch: {repository}@{reference}")
        if (repository, digest) in manifests:
            return
        manifests.add((repository, digest))
        document = json.loads(payload)
        for child in document.get("manifests", []):
            visit(repository, child["digest"])
        descriptors = document.get("layers", [])
        if "config" in document:
            descriptors += [document["config"]]
        for descriptor in descriptors:
            key = (repository, descriptor["digest"])
            if key in blobs:
                continue
            request = urllib.request.Request(
                f"{BASE}/{repository}/blobs/{descriptor['digest']}", method="HEAD"
            )
            with urllib.request.urlopen(request, timeout=30) as response:
                if int(response.headers["Content-Length"]) != descriptor["size"]:
                    raise ValueError(f"registry blob size mismatch: {repository}@{descriptor['digest']}")
            blobs.add(key)

    for repository in repositories:
        payload, headers = get(f"/{repository}/tags/list")
        if headers.get("Link"):
            raise ValueError(f"registry tags exceed the verification page size: {repository}")
        for tag in json.loads(payload).get("tags") or []:
            visit(repository, tag)
    print(
        f"NICo registry retains {len(repositories)} repositories, "
        f"{len(manifests)} referenced manifests, and {len(blobs)} blob references."
    )


if __name__ == "__main__":
    try:
        verify()
    except (OSError, ValueError, KeyError, TypeError, urllib.error.URLError) as error:
        print(f"NICo registry payload verification failed\n  system error: {error}", file=sys.stderr)
        sys.exit(1)
