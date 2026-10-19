#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run against the disposable guest after installation. The former unsupported
# rollout --all invocation failed before creating the completion marker.
set -euo pipefail
guest=${1:-nico-netris-bootstrap-test}
vm shell "$guest" -- sudo test -f /var/lib/netris-bootstrap/installed
vm shell "$guest" -- sudo systemctl is-active --quiet netris-bootstrap.service
vm shell "$guest" -- sudo /usr/local/libexec/netris/ready.sh
echo 'Netris bootstrap completion, deployment availability, and HTTPS checks passed.'
