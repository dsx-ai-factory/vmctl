# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Input: the example's DPUFlavor. Only hardware endpoints for this fixture
# are added; native HBN/DPF still allocate the four SFs and own all policy.
if .kind != "DPUFlavor" then error("expected a DPUFlavor") else . end |
([
  range(0;2) as $pf |
  {path:("/etc/nico-local/vfs/pf\($pf)vf3.conf"), permissions:"0644",
   raw:("SIDE=dpu\nWIRE=host0\nPF=\($pf)\nVF=3\n")}
] + [
  {path:"/etc/systemd/system/nico-local-hardware-init.service.d/40-hbn-vfs.conf",
   permissions:"0644", raw:"[Unit]\nWants=nico-local-vf-link@pf0vf3.service nico-local-vf-link@pf1vf3.service\n"}
]) as $files |
# The rebuilt OS owns serialized startup; retire the retained-BFB unit override.
.spec.configFiles = ((.spec.configFiles // [] | map(select(.path as $path |
  $path != "/etc/systemd/system/nico-local-vf-link@.service.d/40-wire-lock.conf" and
  all($files[]; .path != $path)))) + $files) |
# The standalone fixture overrides the example-owned first-boot script in its
# flavor. Keep the image's reload-before-restart fix in that override too.
.spec.configFiles |= map(if .path=="/usr/local/libexec/vm-first-boot" then
  if (.raw|contains("systemctl daemon-reload\nsystemctl restart nico-local-hardware-init.service")) then .
  elif (.raw|contains("systemctl restart nico-local-hardware-init.service")) then
    .raw |= sub("systemctl restart nico-local-hardware-init\\.service";
      "systemctl daemon-reload\nsystemctl restart nico-local-hardware-init.service")
  else error("example first-boot override has no hardware restart") end
else . end)
