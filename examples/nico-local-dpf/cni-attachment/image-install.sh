#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Sourced ONLY by disposable-guest.sh after whole-VM ownership checks.
install_packaged_cni() {
  local payload=$1 image image_id
  image=$(< "$payload/cni-image.ref")
  [[ $image =~ ^localhost/nico-local-ovs-cni:[a-f0-9]{16}$ ]]
  podman load -i "$payload/cni-image.tar.gz" > "$payload/results/image-load.log"
  image_id=$(podman image inspect --format '{{.Id}}' "$image")
  [[ sha256:${image_id#sha256:} == "$(< "$payload/cni-image.id")" ]]
  # Exact install command from DPF v26.4.0 ovs-cni chart values. No extra
  # delegate executable, chart edit, entrypoint override shim, or host service.
  podman run --rm --network none --entrypoint /bin/sh \
    -v /opt/cni/bin:/host/opt/cni/bin "$image" -c \
    'cp /ovs /host/opt/cni/bin/ovs && cp /ovs-mirror-producer /host/opt/cni/bin/ovs-mirror-producer && cp /ovs-mirror-consumer /host/opt/cni/bin/ovs-mirror-consumer'
  cmp "$payload/ovs" /opt/cni/bin/ovs
  (cd /opt/cni/bin && awk '$2 == "ovs" || $2 == "ovs-mirror-producer" || $2 == "ovs-mirror-consumer"' "$payload/image-files.sha256" | sha256sum -c -)
  [[ $(find /opt/cni/bin -maxdepth 1 -type f | wc -l) == 4 ]] # Three installed plugins plus test static IPAM.
  CNI_COMMAND=VERSION /opt/cni/bin/ovs < /dev/null > "$payload/results/linked-version.json"
  CNI_COMMAND=VERSION "$payload/ovs-upstream" < /dev/null > "$payload/results/stock-version.json"
  CNI_COMMAND=VERSION "$payload/ovs-stock-rebuilt" < /dev/null > "$payload/results/rebuilt-version.json"
  cmp "$payload/results/linked-version.json" "$payload/results/stock-version.json"
  cmp "$payload/results/rebuilt-version.json" "$payload/results/stock-version.json"
  # The linked entrypoint must not attempt to read a delegate path at all.
  export NICO_OVS_CNI_UPSTREAM=/must-not-be-used-by-linked-cni
  export CNI_TEST_STOCK=$payload/ovs-upstream CNI_TEST_ADAPTER=/opt/cni/bin/ovs
  echo 'PASS: stock chart copy command installed the self-contained CNI; VERSION matches stock'
}
