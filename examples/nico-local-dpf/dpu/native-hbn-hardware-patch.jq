# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Input: the prepared PodTemplateSpec. Emit only example-owned additions for a
# strategic merge, not native images, arguments, resources, affinity, network
# annotations, or the sidecar. Argo retains ownership of the native chart.
def hardware_volume:
  . == "nico-hbn-ip" or . == "nico-platform-detect" or
  . == "nico-sf-inventory" or . == "nico-local-hbn-supervisor" or
  . == "nico-local-hbn-supervisor-script";
.spec | {
  hostPID,
  volumes:[.volumes[] | select(.name | hardware_volume)],
  containers:[.containers[] | select(.name == "doca-hbn") | {
    name, startupProbe, readinessProbe,
    volumeMounts:[.volumeMounts[] | select(.name | hardware_volume)]
  }],
  initContainers:[.initContainers[] |
    if .name == "nico-local-hbn-supervisor" then .
    elif .name == "hbn-init" then {
      name, volumeMounts:[.volumeMounts[] | select(.name | hardware_volume)]
    } else empty end]
} |
if (.containers | length) != 1 or
   (.initContainers | map(.name) | sort) != ["hbn-init","nico-local-hbn-supervisor"]
then error("expected native HBN containers and the example supervisor preparation")
else . end
