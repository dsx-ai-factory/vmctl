# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Read-only contract check. The chart, not this check, owns these fields.
.spec.template as $pod |
$pod.metadata.annotations["nico-local.nvidia.com/hbn-hardware"] == "v1" and
($pod.spec | (.hostPID // false) == false and (.shareProcessNamespace // false) == false and
  (.hostNetwork // false) == false and
  any(.containers[]; .name == "doca-hbn" and
    (.startupProbe.exec.command | index("/run/nvue/nvue.sock")) != null and
    (.readinessProbe.exec.command | index("/run/nvue/nvue.sock")) != null and
    ([.volumeMounts[] | select(.name | startswith("nico-"))] |
      length == 3 and all(.[]; .readOnly == true) and
      any(.[]; .name == "nico-local-hbn-supervisor-script" and
        .mountPath == "/etc/logrotate.d/nvued" and .subPath == "nvued-logrotate.conf"))) and
  (.initContainers | map(.name)) as $init |
  ($init | index("hbn-init")) != null and
  ($init | index("nico-local-hbn-supervisor")) != null and
  ($init | index("hbn-sidecar")) != null and
  ($init | index("hbn-init")) < ($init | index("nico-local-hbn-supervisor")) and
  ($init | index("nico-local-hbn-supervisor")) < ($init | index("hbn-sidecar")))
