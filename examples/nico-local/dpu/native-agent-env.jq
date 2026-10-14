# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Restore the chart's environment, including its secret reference, after an
# older example overrode the running DaemonSet with the host-side NVUE shim.
# Never resolve the secret or construct a replacement password here.
.metadata.annotations["kubectl.kubernetes.io/last-applied-configuration"] |
fromjson | [.spec.template.spec.containers[] |
  select(.name == "nico-dpu-agent") | .env[] |
  select(.name | startswith("NVUE_"))] |
if length != 3 or
  ([.[] | .name] | sort) != ["NVUE_HTTPS_ADDRESS", "NVUE_PASSWORD", "NVUE_USERNAME"] or
  (any(.[]; .name == "NVUE_HTTPS_ADDRESS" and
    (.value | test("^[a-z0-9-]+\\.[a-z0-9-]+\\.svc\\.cluster\\.local:8765$"))) | not) or
  (any(.[]; .name == "NVUE_PASSWORD" and .value == null and
    .valueFrom.secretKeyRef.name == "hbn-user-password" and
    .valueFrom.secretKeyRef.key == "password") | not)
then error("native NVUE chart environment is unavailable; resync the NICo DPU-agent Application before provisioning")
else map({value:null, valueFrom:null} + .) end
