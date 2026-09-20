# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Input: either the management DPUServiceInterface list or the target
# ServiceInterfaceSet list. Both must express the same native patch pairs.
def interface_spec:
  if .kind == "DPUServiceInterface" then .spec.template.spec.template.spec
  elif .kind == "ServiceInterfaceSet" then .spec.template.spec
  else error("unexpected host interface resource kind") end;
.items as $items |
all(range(-1;14); . as $vf |
  (if $vf == -1 then "c0pf0" else "c0pf0vf\($vf)" end) as $name |
  (if $vf == -1 then "br-vpc" else "br-vf\($vf)" end) as $bridge |
  (if $vf == -1 then "phost" else "pvf\($vf)" end) as $patch |
  [$items[] | select(.metadata.name == $name) | interface_spec] as $matching |
  ($matching | length) == 1 and
  $matching[0].interfaceType == "patch" and
  $matching[0].pf == null and $matching[0].vf == null and
  $matching[0].patch.peerBridge == $bridge and
  $matching[0].patch.peerPatchName == $patch)
