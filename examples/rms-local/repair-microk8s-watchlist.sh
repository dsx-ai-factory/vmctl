#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

if [[ $EUID -ne 0 ]]; then
  echo "run this script with sudo" >&2
  exit 1
fi

apiserver_args=/var/snap/microk8s/current/args/kube-apiserver
args_backup=${apiserver_args}.rms-local-backup
runtime_override=/run/systemd/system/snap.microk8s.daemon-kubelite.service.d/90-watch-list-client.conf
kubelite_service=snap.microk8s.daemon-kubelite.service

[[ -f $apiserver_args ]] || {
  echo "MicroK8s API-server arguments are missing: $apiserver_args" >&2
  exit 1
}

if [[ ! -e $args_backup ]]; then
  cp -a -- "$apiserver_args" "$args_backup"
  echo "backed up API-server arguments to $args_backup"
fi

if grep -qE '(^--feature-gates=WatchList=|,WatchList=)' "$apiserver_args"; then
  sed -i -E \
    '/^--feature-gates=/ s/(^--feature-gates=|,)WatchList=[^,]*/\1WatchList=false/' \
    "$apiserver_args"
elif grep -q '^--feature-gates=' "$apiserver_args"; then
  sed -i '/^--feature-gates=/ s/$/,WatchList=false/' "$apiserver_args"
else
  printf '%s\n' '--feature-gates=WatchList=false' >>"$apiserver_args"
fi

# The earlier client-side environment override is ineffective through snap run.
# Remove only this rms-local override now that the server-side gate is explicit.
rm -f -- "$runtime_override"

systemctl daemon-reload
systemctl restart "$kubelite_service"

grep '^--feature-gates=' "$apiserver_args"
systemctl --no-pager --full is-active "$kubelite_service"
echo "MicroK8s restarted with WatchList disabled"
