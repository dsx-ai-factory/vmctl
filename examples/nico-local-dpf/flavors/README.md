<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU flavors

Both DPF v26.4.0 flavor definitions live with the example:

| Definition | Resource name | DPU mode | Intended install interface |
|---|---|---|---|
| [zero-trust.yaml](zero-trust.yaml) | `nico-local-zero-trust-v1` | `zero-trust` | Redfish |
| [trusted-host.yaml](trusted-host.yaml) | `nico-local-trusted-host-v1` | `dpu` | Host agent |

Both use the example's software OVS dataplane, two modeled uplinks, 16 VFs,
and 63 SF capacity. These are versioned reference resources for standalone
fixtures. The normal NICo deployment continues to generate and select its
own hash-named zero-trust flavor; these files do not change that selection.

The zero-trust definition captures the pinned NICo BF3 configuration from
`cefabca687c50384d52161eea744349b947fb7ba`, with the example's current
[software OVS configuration](../../../library/nico/lab/configure-static-dpf.sh).
It includes NICo's PF/VF tenant intercept bridges, DHCP filtering, and
`oob_net0` encapsulation address configuration. Keep this reference aligned
when the NICo pin or example hardware configuration changes.

The trusted-host definition is experimental. It leaves VF0 available for
DPF management and creates no tenant intercept bridges or VF0 tenant rules.
The annotations record the intended installation interface and management
VF; the operator, service chains, and allocation policies must enforce them.
Host-agent/DMS/RShim, host-visible PCI/VF behavior, compatible installation
media, DPU image startup changes, and NICo lifecycle integration remain
unimplemented. See the [investigation](../trusted-host-investigation.md).

To register both definitions in a fresh local lab, from the repository root:

```sh
for flavor in zero-trust trusted-host; do
  ./examples/nico-local-dpf/guest-kubectl.sh create -f - \
    < "examples/nico-local-dpf/flavors/$flavor.yaml"
done
```

The helper streams each manifest through `vm` from PATH. Creating the
resources does not change the operator's install interface or reassign DPUs.
Selecting a flavor is a separate provisioning-owner operation. Trusted-host
provisioning requires `installViaHostAgent` in the DPFOperatorConfig.

`DPUFlavor.spec` is immutable. Skip creation if an identical resource already
exists; use a new versioned name when changing an existing spec. Migrate any
consumers through their provisioning owner instead of force-replacing an
in-use flavor.
