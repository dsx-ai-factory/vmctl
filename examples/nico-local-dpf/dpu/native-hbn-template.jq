# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Input/output: a PodTemplateSpec. The inventory DIRECTORY must be mounted:
# mlnx-sf atomically replaces sfs.json as DPF allocates/releases SFs.
def mounts:
  [{name:"nico-hbn-ip", mountPath:"/usr/local/sbin/ip", readOnly:true},
   {name:"nico-platform-detect", mountPath:"/usr/bin/platform-detect", readOnly:true},
   {name:"nico-sf-inventory", mountPath:"/var/lib/nico-local/hardware", readOnly:true}];
def add_mounts:
  .volumeMounts = ((.volumeMounts // [] | map(select(
    .name != "nico-hbn-ip" and .name != "nico-platform-detect" and .name != "nico-sf-inventory"))) + mounts);
if ([.spec.containers[] | select(.name == "doca-hbn")] | length) != 1
then error("expected one native doca-hbn container") else . end |
.spec.volumes = ((.spec.volumes // [] | map(select(
  .name != "nico-hbn-ip" and .name != "nico-platform-detect" and .name != "nico-sf-inventory"))) + [
    {name:"nico-hbn-ip", hostPath:{path:"/usr/local/libexec/nico-local-hbn-ip", type:"File"}},
    {name:"nico-platform-detect", hostPath:{path:"/usr/local/libexec/nico-local-platform-detect", type:"File"}},
    {name:"nico-sf-inventory", hostPath:{path:"/var/lib/nico-local/hardware", type:"Directory"}}
  ]) |
.spec.containers |= map(if .name == "doca-hbn" then
  add_mounts |
  .startupProbe = {
    exec:{command:["curl", "--fail", "--silent", "--show-error", "--max-time", "3",
      "--unix-socket", "/run/nvue/nvue.sock", "http://localhost/nvue_v1/system"]},
    periodSeconds:5, timeoutSeconds:4, failureThreshold:120} |
  .readinessProbe = {
    exec:{command:["curl", "--fail", "--silent", "--show-error", "--max-time", "3",
      "--unix-socket", "/run/nvue/nvue.sock", "http://localhost/nvue_v1/system"]},
    periodSeconds:10, timeoutSeconds:4, failureThreshold:3}
else . end) |
.spec.initContainers |= map(if .name == "hbn-init" then add_mounts else . end)
