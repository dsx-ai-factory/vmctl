# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
.machines as $machines |
[$machines[] | select(.name | test("^nico-local-dpf-(dpu-[123]|tor)$"))] as $nodes |
if ($nodes | length) == 0 then $allow_empty else
  ($nodes | length) == 4 and
  all(range(1;4); . as $n |
    any($nodes[]; .name == ("nico-local-dpf-dpu-" + ($n|tostring)) and
      any(.nics[]; .slot == 1 and .network_name == ("nico-local-dpf-uplink-" + ($n|tostring))) and
      any(.nics[]; .slot == 3 and .network_name == ("nico-local-dpf-uplink-" + ($n|tostring) + "b")))) and
  any($nodes[]; .name == "nico-local-dpf-tor" and
    ([.nics[].network_name] | sort) ==
      ["nico-local-dpf-uplink-1", "nico-local-dpf-uplink-1b",
       "nico-local-dpf-uplink-2", "nico-local-dpf-uplink-2b",
       "nico-local-dpf-uplink-3", "nico-local-dpf-uplink-3b"])
end
