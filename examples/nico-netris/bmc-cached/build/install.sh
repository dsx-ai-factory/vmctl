#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
cloud-init status --wait
# The shared BMC parent owns and verifies the pinned application build.
. /etc/vm/bmc-defaults
source_image=$BMC_MOCK_IMAGE
podman image exists "$source_image"
cached_image=localhost/nico-netris/bmc-mock:nico-local-5bd234db9575-vm
[[ $(podman image inspect "$source_image" --format '{{.Architecture}}') == arm64 ]]
podman tag "$source_image" "$cached_image"
podman image inspect "$cached_image" --format '{{.Id}}' >/etc/vm/bmc-cached-image-id
printf "BMC_MOCK_IMAGE='%s'\n" "$cached_image" >>/etc/vm/nico-local-defaults
touch /etc/vm/bmc-offline
cloud-init clean --logs
rm -f /var/lib/dbus/machine-id
truncate -s 0 /etc/machine-id
