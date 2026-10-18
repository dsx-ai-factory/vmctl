#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Stage source inputs only. All compilation belongs to the image recipe.
set -euo pipefail
readonly IMAGE_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
source "$IMAGE_DIR/../nico/source.env"
revision=$("$IMAGE_DIR/../nico/resolve-revision.sh" "${NICO_VERSION:-$NICO_UPSTREAM_COMMIT}")
python3 "$IMAGE_DIR/../../scripts/stage-go-source.py" "$IMAGE_DIR/build/inputs/go-source" \
  library/dpu/shims/nvue/cmd/nico-hardware-shim \
  library/dpu/shims/flint/cmd/nico-flint \
  library/dpu/build/cmd/hardware-init library/dpu/build/cmd/firmware-media \
  library/dpu/build/cmd/firmware-installer devices/mlx5/cmd/mlx5-backend
install -d -m 0755 "$IMAGE_DIR/build/inputs/dma-driver"
for source in mlx5_packet_dma.c Makefile dkms.conf; do
  install -m 0644 "$IMAGE_DIR/../../devices/mlx5/guest/dma-driver/$source" \
    "$IMAGE_DIR/build/inputs/dma-driver/$source"
done
printf '%s\n' "$revision" >"$IMAGE_DIR/build/inputs/nico-revision"
# Remove obsolete binary inputs from pre-source-build checkouts.
rm -f -- "$IMAGE_DIR/build/inputs/"{nico_scout_binary,nico-hardware-shim,nico-flint,mlx5-backend,nico_local_hardware_init_binary,nico_local_firmware_media_binary,nico_local_firmware_installer_binary}
