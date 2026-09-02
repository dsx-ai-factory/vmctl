#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

podman_binary=${VM_NICO_PODMAN_BINARY:-/usr/bin/podman}
sync_binary=${VM_NICO_SYNC_BINARY:-/usr/bin/sync}

: "${NICO_DHCP_SERVER_IMAGE:?NICO_DHCP_SERVER_IMAGE is required}"
: "${NICO_DPU_AGENT_IMAGE:?NICO_DPU_AGENT_IMAGE is required}"

# A Redfish ForceOff can leave stopped container records pointing at damaged
# overlay layers. Remove only the two disposable NICo containers so Podman can
# repair their layers. If the remaining store cannot be repaired, rebuild it;
# both required images are pulled again below.
"$podman_binary" rm --force --ignore \
  vm-nico-dhcp-server \
  vm-nico-dpu-agent
if ! "$podman_binary" system check --repair --force; then
  echo "Podman storage repair failed; resetting the disposable DPU container store" >&2
  "$podman_binary" system reset --force
fi

"$podman_binary" pull "$NICO_DHCP_SERVER_IMAGE"
"$podman_binary" pull "$NICO_DPU_AGENT_IMAGE"
"$sync_binary"
