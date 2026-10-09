#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
case "$(basename -- "$0")" in
  cloud-init) echo 'fixture assembly failure'; exit 23 ;;
  network-diagnostics|registration-diagnostics)
    test "$KUBECONFIG" = /var/snap/microk8s/current/credentials/client.config
    basename -- "$0"
    exit "${DIAGNOSTIC_STATUS:-0}"
    ;;
  *) echo 'unexpected fixture command' >&2; exit 2 ;;
esac
