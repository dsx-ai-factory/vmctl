#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

: "${VM_LIBRARY_TEST_VM_BINARY:?VM_LIBRARY_TEST_VM_BINARY is required}"
: "${VM_LIBRARY_TEST_STATE_DIR:?VM_LIBRARY_TEST_STATE_DIR is required}"
: "${VM_LIBRARY_TEST_HELPERS:?VM_LIBRARY_TEST_HELPERS is required}"

# shellcheck source=/dev/null
. "$VM_LIBRARY_TEST_HELPERS"

nico_library_image=${NICO_LIBRARY_IMAGE:-library/nico-deps-amd64:latest}
nico_library_arch=${NICO_LIBRARY_ARCH:-x86_64}

vm() {
  "$VM_LIBRARY_TEST_VM_BINARY" --state-dir "$VM_LIBRARY_TEST_STATE_DIR" "$@"
}

test_dir=$(cd -- "$(dirname -- "$0")" && pwd)
library_test_task 'validate APT cache cleanup retries' \
  env PYTHONDONTWRITEBYTECODE=1 python3 "$test_dir/test-clean-apt-cache.py"
library_test_task 'validate add-on creation and retry fixtures' \
  env PYTHONDONTWRITEBYTECODE=1 python3 "$test_dir/test-enable-addons.py"
library_test_task 'validate containerd storage fixtures' \
  env PYTHONDONTWRITEBYTECODE=1 python3 "$test_dir/test-containerd-storage.py"
library_test_task 'validate NICo dependency image layers' \
  validate_library_image_layers "$nico_library_image" 2 'NICo dependency image'
library_test_task 'validate NICo dependency toolchain' vm shell nico-deps -- \
  env NICO_LIBRARY_ARCH="$nico_library_arch" sh -ceu '
  . /etc/os-release
  test "$VERSION_ID" = 26.04
  test "$(uname -m)" = "$NICO_LIBRARY_ARCH"
  test -f /run/vm-nico-microk8s-ready
  test -x /usr/local/libexec/vm-nico-configure-containerd-storage
  test -x /usr/local/libexec/vm-nico-cleanup-containerd-image
  test ! -e /var/lib/vm/nico-containerd-storage-restart
  sudo python3 -c '\''import tomllib; from pathlib import Path; c = tomllib.loads(Path("/var/snap/microk8s/current/args/containerd.toml").read_text()); p = c["plugins"]; assert (p["io.containerd.grpc.v1.cri"]["containerd"] if c["version"] == 2 else p["io.containerd.cri.v1.images"])["discard_unpacked_layers"] is True'\''
  microk8s status --wait-ready >/dev/null
  microk8s kubectl get deployment coredns -n kube-system >/dev/null
  microk8s kubectl get storageclass microk8s-hostpath >/dev/null
  microk8s kubectl get customresourcedefinition network-attachment-definitions.k8s.cni.cncf.io >/dev/null
  kubectl version --client >/dev/null
  helm version --short >/dev/null
  curl --fail --silent http://localhost:32000/v2/ >/dev/null
'
