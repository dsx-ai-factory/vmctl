# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Runtime native NIC slots are assigned by vmctl; match their device binding.
def uplink($network; $slot; $port):
  . as $machine |
  [.nics[]? | select(.network_name == $network)] as $matches |
  ($matches | length) == 1 and
  ($matches[0] as $nic |
    if ($nic.native_device // "") == "" then $nic.slot == $slot
    else any($machine.devices[]?;
      .name == $nic.native_device and .port == $port and
      .descriptor.ports[$port].network == true)
    end);
.machines as $machines |
[$machines[] | select(.name | test("^nico-local-dpf-(dpu-[0-9]+|tor)$"))] as $nodes |
if ($nodes | length) == 0 then $allow_empty else
  ($nodes | length) == ($count + 1) and
  all(range(1;$count + 1); . as $n |
    any($nodes[]; .name == ("nico-local-dpf-dpu-" + ($n|tostring)) and
      uplink("nico-local-dpf-uplink-" + ($n|tostring); 1; "dpu") and
      uplink("nico-local-dpf-uplink-" + ($n|tostring) + "b"; 2; "dpu-b"))) and
  any($nodes[]; .name == "nico-local-dpf-tor" and
    ([.nics[].network_name] | sort) ==
      ([range(1;$count + 1) | tostring as $n | "", "b" |
        "nico-local-dpf-uplink-" + $n + .] + ["nico-local-dpf-fabric"] | sort))
end
