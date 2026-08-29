# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import pathlib
import re
import sys


def replace_once(contents: str, old: str, new: str, description: str) -> str:
    count = contents.count(old)
    if count != 1:
        raise ValueError(
            f"upstream NICo values contain {count} {description} blocks; expected exactly one"
        )
    return contents.replace(old, new)


def replace_line(
    contents: str, old: str, new: str, description: str
) -> str:
    return replace_once(contents, f"{old}\n", f"{new}\n", description)


def main() -> None:
    if len(sys.argv) != 5:
        raise ValueError(
            "usage: prepare-core-values.py INPUT OUTPUT IMAGE_REGISTRY IMAGE_TAG"
        )

    source = pathlib.Path(sys.argv[1])
    destination = pathlib.Path(sys.argv[2])
    image_registry = sys.argv[3].rstrip("/")
    image_tag = sys.argv[4]
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/-]*", image_registry):
        raise ValueError(f"invalid NICo image registry: {image_registry}")
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", image_tag):
        raise ValueError(f"invalid NICo image tag: {image_tag}")
    contents = source.read_text(encoding="utf-8")

    contents = replace_once(
        contents,
        '  imagePullSecrets:\n'
        '    - name: imagepullsecret',
        '  imagePullSecrets: []',
        "Core image pull secret setting",
    )

    contents = replace_once(
        contents,
        'nico-api:\n  hostname: ""',
        'nico-api:\n'
        '  hostname: "nico-api.nico-local.test"\n'
        '  componentManager:\n'
        '    enabled: false\n'
        '  rms:\n'
        '    enabled: false\n'
        '  legacyAlias:\n'
        '    enabled: false',
        "nico-api hostname",
    )
    contents = replace_line(
        contents,
        '      - ""                             # REQUIRED: your external hostname (match nico-api.hostname above)',
        '      - "nico-api.nico-local.test"',
        "nico-api certificate hostname",
    )
    contents = replace_line(
        contents,
        '      sitename = ""                              # REQUIRED: short site identifier',
        '      sitename = "nico-local-dns-lab"',
        "site name",
    )
    contents = replace_line(
        contents,
        '      initial_domain_name = ""                   # REQUIRED: base DNS domain for the site',
        '      initial_domain_name = "nico-local.test"',
        "initial domain",
    )
    contents = replace_line(
        contents,
        '      attestation_enabled = false',
        '      attestation_enabled = false\n'
        '      allow_insecure_discovery = true\n'
        '      tpm_required = false',
        "attestation setting",
    )
    contents = replace_line(
        contents,
        '      dhcp_servers = []                          # REQUIRED: e.g. ["<dhcp-vip>"]',
        '      dhcp_servers = ["192.168.49.200"]',
        "DHCP servers",
    )
    contents = replace_line(
        contents,
        '      site_fabric_prefixes = []                  # REQUIRED: your fabric CIDR(s)',
        '      site_fabric_prefixes = ["10.120.0.0/24"]',
        "site fabric prefixes",
    )
    contents = replace_line(
        contents,
        '      deny_prefixes = []                         # your OOB / control-plane / underlay CIDRs',
        '      deny_prefixes = ["192.168.49.0/24", "192.168.50.0/24"]',
        "denied prefixes",
    )
    contents = replace_line(
        contents,
        '      ranges = []                                # REQUIRED: e.g. [{ start = "...", end = "..." }]',
        '      ranges = [{ start = "10.120.0.240", end = "10.120.0.249" }]',
        "loopback pool",
    )
    contents = replace_line(
        contents,
        '      ranges = []                                # REQUIRED: your VLAN ID range, e.g. [{ start = "100", end = "501" }]',
        '      ranges = [{ start = "100", end = "199" }]',
        "VLAN pool",
    )
    contents = replace_line(
        contents,
        '      ranges = []                                # REQUIRED: your VXLAN VNI range, e.g. [{ start = "1024500", end = "1024800" }]',
        '      ranges = [{ start = "1024500", end = "1024599" }]',
        "VNI pool",
    )
    contents = replace_line(
        contents,
        '      ranges = []',
        '      ranges = [{ start = "62000", end = "62099" }]',
        "VPC VNI pool",
    )
    contents = replace_once(
        contents,
        '      # -----------------------------------------------------------------------\n'
        '      # InfiniBand (disabled unless your site has an IB fabric)',
        '      [networks.admin]\n'
        '      type = "admin"\n'
        '      prefix = "192.168.49.0/24"\n'
        '      gateway = "192.168.49.1"\n'
        '      mtu = 1500\n'
        '      reserve_first = 5\n'
        '\n'
        '      [networks.nico-local-bmc-underlay]\n'
        '      type = "underlay"\n'
        '      prefix = "192.168.50.0/24"\n'
        '      gateway = "192.168.50.1"\n'
        '      mtu = 1500\n'
        '      reserve_first = 5\n'
        '\n'
        '      # -----------------------------------------------------------------------\n'
        '      # InfiniBand (disabled unless your site has an IB fabric)',
        "network insertion point",
    )

    vip_lines = (
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: nico-api external VIP',
            '      metallb.universe.tf/loadBalancerIPs: "192.168.49.221"',
            "nico-api VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""',
            '      metallb.universe.tf/loadBalancerIPs: "192.168.49.200"',
            "DHCP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: DNS instance-0 VIP (external pool)',
            '      - metallb.universe.tf/loadBalancerIPs: "192.168.49.222"',
            "first DNS VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: DNS instance-1 VIP (external pool)',
            '      - metallb.universe.tf/loadBalancerIPs: "192.168.49.223"',
            "second DNS VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: PXE VIP (internal pool)',
            '      metallb.universe.tf/loadBalancerIPs: "192.168.49.201"',
            "PXE VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: SSH console VIP (internal pool)',
            '      metallb.universe.tf/loadBalancerIPs: "192.168.49.202"',
            "SSH console VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-0 VIP (internal pool)',
            '      - metallb.universe.tf/loadBalancerIPs: "192.168.49.203"',
            "first NTP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-1 VIP (internal pool)',
            '      - metallb.universe.tf/loadBalancerIPs: "192.168.49.204"',
            "second NTP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-2 VIP (internal pool)',
            '      - metallb.universe.tf/loadBalancerIPs: "192.168.49.205"',
            "third NTP VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: unbound VIP (internal pool)',
            '      metallb.universe.tf/loadBalancerIPs: "192.168.49.206"',
            "Unbound VIP",
        ),
    )
    for old, new, description in vip_lines:
        contents = replace_line(contents, old, new, description)

    contents = replace_once(
        contents,
        'nico-pxe:\n  externalService:',
        'nico-pxe:\n'
        '  legacyAlias:\n'
        '    enabled: false\n'
        '  externalService:',
        "nico-pxe legacy alias",
    )

    contents = replace_line(
        contents,
        '        nameservers: ""           # REQUIRED: unbound VIP (must serve .forge)',
        '        nameservers: "192.168.49.206"',
        "DHCP nameserver",
    )
    contents = replace_line(
        contents,
        '        ntpServer: ""             # REQUIRED: nico-ntp per-pod VIPs, comma-separated',
        '        ntpServer: "192.168.49.203,192.168.49.204,192.168.49.205"',
        "DHCP NTP servers",
    )
    contents = replace_line(
        contents,
        '        provisioningServer: ""    # REQUIRED: nico-pxe VIP',
        '        provisioningServer: "192.168.49.201"',
        "DHCP provisioning server",
    )

    contents = replace_once(
        contents,
        '  image:\n'
        '    repository: ""    # REQUIRED: unbound image repository\n'
        '    tag: ""           # REQUIRED: unbound image tag\n'
        '  exporterImage:',
        '  image:\n'
        f'    repository: "{image_registry}/nico-unbound"\n'
        f'    tag: "{image_tag}"\n'
        '  exporter:\n'
        '    enabled: false\n'
        '  command: ["/bin/sh", "-c"]\n'
        '  args:\n'
        '    - |\n'
        "      printf 'server:\\n  interface: 0.0.0.0\\n  interface: ::0\\n  access-control: 0.0.0.0/0 allow\\ninclude: \"/etc/unbound/local.conf.d/*.conf\"\\n' > /tmp/unbound.conf\n"
        '      exec unbound -d -c /tmp/unbound.conf\n'
        '  exporterImage:',
        "Unbound image",
    )
    contents = replace_line(
        contents,
        '          forward-addr:       # REQUIRED: your upstream DNS resolver IP',
        '          forward-addr: 1.1.1.1',
        "upstream DNS resolver",
    )

    local_addresses = {
        "carbide-api.forge": '["192.168.49.221"]',
        "nico-api.forge": '["192.168.49.221"]',
        "carbide-pxe.forge": '["192.168.49.201"]',
        "nico-pxe.forge": '["192.168.49.201"]',
        "carbide-static-pxe.forge": '["192.168.49.201"]',
        "carbide-ntp.forge": '["192.168.49.203", "192.168.49.204", "192.168.49.205"]',
        "nico-ntp.forge": '["192.168.49.203", "192.168.49.204", "192.168.49.205"]',
        "unbound.forge": '["192.168.49.206"]',
    }
    for name, addresses in local_addresses.items():
        contents = replace_once(
            contents,
            f"    - name: {name}\n      addresses: []",
            f"    - name: {name}\n      addresses: {addresses}",
            f"{name} addresses",
        )

    destination.write_text(contents, encoding="utf-8")


if __name__ == "__main__":
    main()
