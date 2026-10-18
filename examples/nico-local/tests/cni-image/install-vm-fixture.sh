#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
[[ $1 == shell && $2 == nico-local-dpf-nico && $3 == -- ]]
shift 3
case "$*" in
  'mktemp -d /tmp/nico-cni-install.XXXXXXXX')
    printf '/tmp/nico-cni-install.TEST1234\n' ;;
  'tar -C /tmp/nico-cni-install.TEST1234 -xf -')
    tar -tf - > "$CNI_TEST_INSTALL_ARCHIVE" ;;
  'sudo bash /tmp/nico-cni-install.TEST1234/publish.sh /tmp/nico-cni-install.TEST1234')
    exit "${CNI_TEST_INSTALL_PUBLISH_STATUS:-0}" ;;
  'cat /tmp/nico-cni-install.TEST1234/cni-cluster.ref')
    printf '%s\n' "$CNI_TEST_INSTALL_IMAGE" ;;
  'sudo rm -r -- /tmp/nico-cni-install.TEST1234')
    touch "$CNI_TEST_INSTALL_CLEANUP" ;;
  'sudo /snap/bin/microk8s kubectl '*)
    shift 3
    exec "$(dirname -- "$0")/kubectl-fixture.sh" "$@" ;;
  *) echo "unexpected vm invocation: $*" >&2; exit 2 ;;
esac
