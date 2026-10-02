# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
.machines as $machines |
[$machines[] | select(.name | test("^nico-local-dpf-(dpu-[0-9]+|tor)$"))] as $nodes |
if ($nodes | length) == 0 then $allow_empty else
  ($nodes | length) == ($count + 1) and
  all(range(1;$count + 1); . as $n |
    any($nodes[]; .name == ("nico-local-dpf-dpu-" + ($n|tostring)) and
      any(.nics[]; .slot == 1 and .network_name == ("nico-local-dpf-uplink-" + ($n|tostring))) and
      any(.nics[]; .slot == 2 and .network_name == ("nico-local-dpf-uplink-" + ($n|tostring) + "b")))) and
  any($nodes[]; .name == "nico-local-dpf-tor" and
    ([.nics[].network_name] | sort) ==
      ([range(1;$count + 1) | tostring as $n | "", "b" |
        "nico-local-dpf-uplink-" + $n + .] + ["nico-local-dpf-fabric"] | sort))
end
