#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}
snap=${VM_NICO_SNAP_COMMAND:-snap}
api_server_args=${VM_NICO_KUBE_APISERVER_ARGS:-/var/snap/microk8s/current/args/kube-apiserver}

enabled_count=$(awk '$0 == "--enable-bootstrap-token-auth=true" { count++ } END { print count + 0 }' \
  "$api_server_args")
configured_count=$(awk '$0 ~ /^--enable-bootstrap-token-auth(=|$)/ { count++ } END { print count + 0 }' \
  "$api_server_args")

case "$enabled_count:$configured_count" in
  1:1)
    exit 0
    ;;
  0:0)
    printf '%s\n' '--enable-bootstrap-token-auth=true' >>"$api_server_args"
    ;;
  *)
    echo "MicroK8s kube-apiserver has a conflicting bootstrap-token authentication setting" >&2
    exit 1
    ;;
esac

timeout --foreground 900 "$snap" restart microk8s
timeout --foreground 900 "$snap" watch --last=service-control
timeout --foreground 900 "$microk8s" status --wait-ready
