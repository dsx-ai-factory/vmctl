#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import argparse
import ipaddress
import json
import re
from pathlib import Path


DEVICE_PROFILES = {
    "gb200-nvl-switch-tray": {
        "rack": "gb200-nvl72-rack",
        "power_shelf": "gb200-power-shelf-33kw",
        "busbar": "gb200-rack-busbar-1400a",
    },
    "gb300-nvl-switch-tray": {
        "rack": "gb300-nvl72-rack",
        "power_shelf": "gb300-power-shelf-33kw",
        "busbar": "gb300-rack-busbar-1400a",
    },
    "vera-rubin-nvl-switch-tray": {
        "rack": "vera-rubin-nvl72-rack",
        "power_shelf": "vera-rubin-power-shelf-110kw",
        "busbar": "vera-rubin-rack-busbar-5000a",
    },
}
SAFE_TEXT = re.compile(r"^[A-Za-z0-9][A-Za-z0-9_. -]{0,127}$")
EQUIPMENT_LABEL = re.compile(r"^[a-z0-9](?:[a-z0-9-]{0,126}[a-z0-9])?$")
MAC = re.compile(r"^(?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}$")
BMC_LISTENER_PORT = 18443
NVUE_LISTENER_PORT = 10443
SSH_LISTENER_PORT = 10022
NMXC_LISTENER_PORT = 19370
GNMI_LISTENER_PORT = 19339


def text(value: str, field: str) -> str:
    if not SAFE_TEXT.fullmatch(value):
        raise ValueError(f"{field} contains unsupported characters")
    return value


def mac(value: str, field: str) -> str:
    if not MAC.fullmatch(value):
        raise ValueError(f"{field} is not a MAC address")
    return value.lower()


def equipment_label(value: str) -> str:
    if not EQUIPMENT_LABEL.fullmatch(value):
        raise ValueError("label must be lowercase alphanumeric with internal hyphens")
    return value


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--device-type", required=True, choices=sorted(DEVICE_PROFILES))
    parser.add_argument("--label", required=True)
    parser.add_argument("--name", required=True)
    parser.add_argument("--bmc-address", required=True)
    parser.add_argument("--bmc-mac", required=True)
    parser.add_argument("--nvos-address", required=True)
    parser.add_argument("--nvos-mac", required=True)
    parser.add_argument("--hostname", required=True)
    parser.add_argument("--serial-number", required=True)
    parser.add_argument("--chassis-serial", required=True)
    parser.add_argument("--slot-number", required=True)
    parser.add_argument("--tray-index", required=True)
    parser.add_argument("--topology-id", required=True)
    args = parser.parse_args()

    bmc = ipaddress.ip_interface(args.bmc_address)
    nvos = ipaddress.ip_interface(args.nvos_address)
    if bmc.version != 4 or nvos.version != 4:
        raise ValueError("RMS local switch addresses must be IPv4")

    label = equipment_label(args.label)
    rack_label = f"{label}-rack"
    power_shelf_label = f"{label}-power-shelf"
    busbar_label = f"{label}-busbar"
    profile = DEVICE_PROFILES[args.device_type]
    config = {
        "name": f"RMS local {args.device_type}",
        "description": "One source-built StratumSim switch appliance.",
        "management_networks": [
            {"label": "bmc", "family": "ipv4", "cidr": str(bmc.network), "mtu": 1500},
            {"label": "nvos", "family": "ipv4", "cidr": str(nvos.network), "mtu": 1500},
        ],
        "equipment": [
            {
                "label": rack_label,
                "name": f"{text(args.name, 'name')} rack context",
                "type": profile["rack"],
                "location": "RMS Local Lab",
                "category": "Nvidia",
                "children": [],
                "protocols": [],
            },
            {
                "label": power_shelf_label,
                "name": f"{args.name} power shelf context",
                "type": profile["power_shelf"],
                "location": "RMS Local Lab",
                "category": "Nvidia",
                "container": rack_label,
                "children": [busbar_label],
                "protocols": [],
            },
            {
                "label": busbar_label,
                "name": f"{args.name} busbar context",
                "type": profile["busbar"],
                "location": "RMS Local Lab",
                "category": "Nvidia",
                "parent": power_shelf_label,
                "container": rack_label,
                "children": [label],
                "protocols": [],
            },
            {
                "label": label,
                "name": text(args.name, "name"),
                "type": args.device_type,
                "location": "RMS Local Lab",
                "category": "Nvidia",
                "parent": busbar_label,
                "container": rack_label,
                "management_interfaces": [
                    {
                        "id": "bmc",
                        "kind": "bmc",
                        "network": "bmc",
                        "mac": mac(args.bmc_mac, "bmc-mac"),
                        "assignment": {
                            "type": "static",
                            "address": str(bmc.ip),
                            "prefix": bmc.network.prefixlen,
                        },
                    },
                    {
                        "id": "nvos",
                        "kind": "nvos",
                        "network": "nvos",
                        "mac": mac(args.nvos_mac, "nvos-mac"),
                        "assignment": {
                            "type": "static",
                            "address": str(nvos.ip),
                            "prefix": nvos.network.prefixlen,
                        },
                    },
                ],
                "protocols": [
                    {
                        "type": "Redfish",
                        "address": str(bmc.ip),
                        "port": BMC_LISTENER_PORT,
                        "scheme": "https",
                        "management_interface": "bmc",
                        "endpoint_mode": "direct",
                    },
                    {
                        "type": "NVOS",
                        "address": str(nvos.ip),
                        "nvue_port": NVUE_LISTENER_PORT,
                        "ssh_port": SSH_LISTENER_PORT,
                        "nmxc_port": NMXC_LISTENER_PORT,
                        "hostname": text(args.hostname, "hostname"),
                        "serial_number": text(args.serial_number, "serial-number"),
                        "management_mac": mac(args.nvos_mac, "nvos-mac"),
                        "chassis_location": {
                            "tray_index": text(args.tray_index, "tray-index"),
                            "slot_number": text(args.slot_number, "slot-number"),
                            "chassis_sn": text(args.chassis_serial, "chassis-serial"),
                            "topology_id": text(args.topology_id, "topology-id"),
                        },
                        "tls": {"generated_self_signed": True},
                        "nmxc": {"enabled": True, "accepted_minor_versions": [20, 5]},
                        "gnmi": {"enabled": True, "port": GNMI_LISTENER_PORT},
                        "remote_transfer": {
                            "enabled": True,
                            "allowed_schemes": ["http", "https", "scp", "sftp"],
                        },
                        "profile_selection": {
                            "nvos_version": "25.02",
                            "hardware_platform": args.device_type,
                        },
                        "management_interface": "nvos",
                        "endpoint_mode": "direct",
                    },
                ],
            }
        ],
    }
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(config, indent=2, sort_keys=True) + "\n")


if __name__ == "__main__":
    main()
