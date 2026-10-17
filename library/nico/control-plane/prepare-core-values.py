# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import ipaddress
import os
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


def required_ip(name: str) -> str:
    value = os.environ.get(name, "")
    try:
        return str(ipaddress.ip_address(value))
    except ValueError as error:
        raise ValueError(f"{name} must be an IP address: {value}") from error


def upstream_dns_servers() -> list[str]:
    configured = os.environ.get("NICO_SITE_UPSTREAM_DNS", "auto")
    if configured != "auto":
        return [required_ip("NICO_SITE_UPSTREAM_DNS")]

    # The VM receives host-backed DNS through DHCP. Use the upstream list,
    # not systemd-resolved's loopback stub, which is unreachable from Unbound.
    resolver_file = pathlib.Path("/run/systemd/resolve/resolv.conf")
    if not resolver_file.exists():
        resolver_file = pathlib.Path("/etc/resolv.conf")
    servers = []
    for line in resolver_file.read_text(encoding="utf-8").splitlines():
        fields = line.split()
        if len(fields) < 2 or fields[0] != "nameserver":
            continue
        address = ipaddress.ip_address(fields[1])
        if address.is_loopback or address.is_unspecified or address.is_link_local:
            continue
        value = str(address)
        if value not in servers:
            servers.append(value)
    if not servers:
        raise ValueError(
            f"no pod-reachable upstream DNS servers in {resolver_file}; "
            "check the control-plane VM's DHCP resolver configuration"
        )
    return servers


def required_network(name: str) -> str:
    value = os.environ.get(name, "")
    try:
        network = ipaddress.ip_network(value, strict=True)
    except ValueError as error:
        raise ValueError(f"{name} must be a canonical IP prefix: {value}") from error
    return str(network)


def required_ip_list(name: str, count: int) -> list[str]:
    raw = os.environ.get(name, "")
    values = raw.split(",") if raw else []
    if len(values) != count:
        raise ValueError(f"{name} must contain exactly {count} comma-separated IP addresses")
    return [required_ip_value(name, value) for value in values]


def required_ip_value(name: str, value: str) -> str:
    try:
        return str(ipaddress.ip_address(value))
    except ValueError as error:
        raise ValueError(f"{name} contains an invalid IP address: {value}") from error


def required_ip_range(name: str) -> tuple[str, str]:
    raw = os.environ.get(name, "")
    values = raw.split("-") if raw else []
    if len(values) != 2:
        raise ValueError(f"{name} must be an inclusive START-END IP range")
    start = required_ip_value(name, values[0])
    end = required_ip_value(name, values[1])
    if ipaddress.ip_address(start) > ipaddress.ip_address(end):
        raise ValueError(f"{name} starts after it ends: {raw}")
    return start, end


def required_registry(name: str, *, oci: bool = False) -> str:
    value = os.environ.get(name, "").rstrip("/")
    prefix = "oci://" if oci else ""
    candidate = value.removeprefix(prefix)
    if not value.startswith(prefix) or not re.fullmatch(
        r"[A-Za-z0-9][A-Za-z0-9._:-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)+",
        candidate,
    ):
        raise ValueError(f"{name} must be a valid {'OCI ' if oci else ''}registry path")
    return value


def dpf_intercept_bridging() -> str:
    """Use NICo's typed inventory; retain the existing fourteen VF endpoints."""
    lines = [
        '      [vmaas_config.bridging]',
        '      hbn_bridge = "br-hbn"',
    ]
    for vf in [None, *range(14)]:
        name = "pf0hpf" if vf is None else f"pf0vf{vf}"
        bridge = "br-vpc" if vf is None else f"br-vf{vf}"
        # DPF uses these names as OVSDB named UUIDs; hyphens are invalid.
        patch = "phost" if vf is None else f"pvf{vf}"
        identity = "controller_id = 0, pf_id = 0"
        if vf is not None:
            identity += f", vf_id = {vf}"
        lines.extend([
            f'      [vmaas_config.bridging.host_representor_intercept_bridging.{name}]',
            f'      bridge = "{bridge}"',
            f'      patch_port = "{patch}"',
            f'      dpf_interface = {{ {identity} }}',
        ])
    return "\n".join(lines) + "\n\n"


def main() -> None:
    if len(sys.argv) != 6:
        raise ValueError(
            "usage: prepare-core-values.py INPUT OUTPUT IMAGE_REGISTRY IMAGE_TAG ARCHITECTURE"
        )

    source = pathlib.Path(sys.argv[1])
    destination = pathlib.Path(sys.argv[2])
    image_registry = sys.argv[3].rstrip("/")
    image_tag = sys.argv[4]
    architecture = sys.argv[5]
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/-]*", image_registry):
        raise ValueError(f"invalid NICo image registry: {image_registry}")
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", image_tag):
        raise ValueError(f"invalid NICo image tag: {image_tag}")
    hook_library_paths = {
        "amd64": "/usr/lib/x86_64-linux-gnu/kea/hooks/libdhcp.so",
        "arm64": "/usr/lib/aarch64-linux-gnu/kea/hooks/libdhcp.so",
    }
    try:
        hook_library_path = hook_library_paths[architecture]
    except KeyError as error:
        raise ValueError(
            f"unsupported NICo control-plane architecture: {architecture}"
        ) from error
    admin_prefix = required_network("NICO_SITE_ADMIN_PREFIX")
    admin_gateway = required_ip("NICO_SITE_ADMIN_GATEWAY")
    bmc_prefix = required_network("NICO_SITE_BMC_PREFIX")
    bmc_gateway = required_ip("NICO_SITE_BMC_GATEWAY")
    fabric_prefix = required_network("NICO_SITE_FABRIC_PREFIX")
    loopback_start = required_ip("NICO_SITE_LOOPBACK_START")
    loopback_end = required_ip("NICO_SITE_LOOPBACK_END")
    dhcp_vip = required_ip("NICO_SITE_DHCP_VIP")
    api_vip = required_ip("NICO_SITE_API_VIP")
    dns_vips = required_ip_list("NICO_SITE_DNS_VIPS", 2)
    pxe_vip = required_ip("NICO_SITE_PXE_VIP")
    ssh_vip = required_ip("NICO_SITE_SSH_VIP")
    ntp_vips = required_ip_list("NICO_SITE_NTP_VIPS", 3)
    unbound_vip = required_ip("NICO_SITE_UNBOUND_VIP")
    upstream_dns = upstream_dns_servers()
    required_ip_range("NICO_SITE_METALLB_INTERNAL_RANGE")
    required_ip_range("NICO_SITE_METALLB_EXTERNAL_RANGE")
    provisioning_mode = os.environ.get("NICO_PROVISIONING_MODE", "pxe")
    if provisioning_mode not in {"dpf", "pxe"}:
        raise ValueError("NICO_PROVISIONING_MODE must be dpf or pxe")
    use_dpf = provisioning_mode == "dpf"
    if use_dpf:
        dpf_helm_repository = required_registry("NICO_DPF_HELM_REPOSITORY", oci=True)
        dpf_service_registry = required_registry("NICO_DPF_SERVICE_REGISTRY")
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
        f'      allow_insecure_discovery = {"false" if use_dpf else "true"}\n'
        '      tpm_required = false',
        "attestation setting",
    )
    contents = replace_line(
        contents,
        '      dhcp_servers = []                          # REQUIRED: e.g. ["<dhcp-vip>"]',
        f'      dhcp_servers = ["{dhcp_vip}"]',
        "DHCP servers",
    )
    contents = replace_line(
        contents,
        '      site_fabric_prefixes = []                  # REQUIRED: your fabric CIDR(s)',
        f'      site_fabric_prefixes = ["{fabric_prefix}"]',
        "site fabric prefixes",
    )
    contents = replace_line(
        contents,
        '      deny_prefixes = []                         # your OOB / control-plane / underlay CIDRs',
        f'      deny_prefixes = ["{admin_prefix}", "{bmc_prefix}"]',
        "denied prefixes",
    )
    contents = replace_line(
        contents,
        '      ranges = []                                # REQUIRED: e.g. [{ start = "...", end = "..." }]',
        f'      ranges = [{{ start = "{loopback_start}", end = "{loopback_end}" }}]',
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
    contents = replace_line(
        contents,
        '      [fnn.admin_vpc]',
        '      [fnn]\n'
        '      use_vpc_vrf_loopback = true\n'
        '\n'
        '      [fnn.admin_vpc]',
        "FNN VPC VRF loopback setting",
    )
    if use_dpf:
        contents = replace_once(
            contents,
            '      #dpf# [dpf]\n'
            '      #dpf# enabled = true\n'
            '      #dpf# docker_image_pull_secret = "nico-pull-secret"',
            dpf_intercept_bridging() + '      [dpf]\n'
            '      enabled = true\n'
            '\n'
            '      # NICo owns the DPF service templates/configurations generated below.\n'
            '      # Configure supported chart values here so reconciliation preserves them.\n'
            '      [dpf.dpu_agent_bootstrap_ca]\n'
            '      source = "mounted"\n'
            '      object_kind = "secret"\n'
            '      name = "nico-local-site-root"\n'
            '      key = "ca.crt"\n'
            '\n'
            '      [dpf.services.doca_hbn]\n'
            '      helm_repo_url = "https://helm.ngc.nvidia.com/nvidia/doca"\n'
            '      helm_chart = "doca-hbn"\n'
            '      helm_version = "3.4.0"\n'
            '      docker_repo_url = "nvcr.io/nvidia/doca/doca_hbn"\n'
            '      docker_image_tag = "3.4.0-doca3.4.0"\n'
            '\n'
            '      # NICo derives SF counts and startupYAMLJ2 from its interface inventory.\n'
            '      [dpf.services.doca_hbn.extra_helm_values.resources]\n'
            '      memory = "6Gi"\n'
            '\n'
            '      [dpf.services.doca_hbn.extra_helm_values.docaHbn]\n'
            '      imagePullPolicy = "IfNotPresent"\n'
            '      [dpf.services.doca_hbn.extra_helm_values.hbnInit]\n'
            '      imagePullPolicy = "IfNotPresent"\n'
            '      [dpf.services.doca_hbn.extra_helm_values.hbnSidecar]\n'
            '      imagePullPolicy = "IfNotPresent"\n'
            '\n'
            '      [dpf.services.doca_hbn.extra_helm_values.configuration.user]\n'
            '      create = true\n'
            '      username = "carbide"\n'
            '      [dpf.services.doca_hbn.extra_helm_values.configuration.user.password]\n'
            '      secretName = "hbn-user-password"\n'
            '      secretKey = "password"\n'
            '\n'
            '      [dpf.services.dpu_agent]\n'
            f'      helm_repo_url = "{dpf_helm_repository}"\n'
            '      helm_chart = "nico-dpu-agent"\n'
            '      helm_version = "0.1.0"\n'
            f'      docker_repo_url = "{dpf_service_registry}/forge-dpu-agent"\n'
            f'      docker_image_tag = "{image_tag}"\n'
            '\n'
            '      [dpf.services.dpu_agent.extra_helm_values]\n'
            '      certsDir = "/opt/forge"\n'
            '      [dpf.services.dpu_agent.extra_helm_values.image]\n'
            '      pullPolicy = "IfNotPresent"\n'
            '      # This selects credentials only; NICo generates the HBN service address.\n'
            '      [dpf.services.dpu_agent.extra_helm_values.hbn]\n'
            '      nvue_credentials_secret_name = "hbn-user-password"\n'
            '      nvue_password_key = "password"\n'
            '\n'
            '      [dpf.services.dhcp_server]\n'
            f'      helm_repo_url = "{dpf_helm_repository}"\n'
            '      helm_chart = "nico-dhcp-server"\n'
            '      helm_version = "0.1.0"\n'
            f'      docker_repo_url = "{dpf_service_registry}/forge-dhcp-server"\n'
            f'      docker_image_tag = "{image_tag}"\n'
            '\n'
            '      [dpf.services.fmds]\n'
            f'      helm_repo_url = "{dpf_helm_repository}"\n'
            '      helm_chart = "nico-fmds"\n'
            '      helm_version = "0.1.0"\n'
            f'      docker_repo_url = "{dpf_service_registry}/carbide-fmds"\n'
            f'      docker_image_tag = "{image_tag}"\n'
            '\n'
            '      # Native cloud-init phone-home URLs use 7777; metadata discovery uses 80.\n'
            '      [dpf.services.fmds.extra_helm_values]\n'
            '      compatibilityRestAddress = "0.0.0.0:7777"\n'
            '      # Include wait-for-certs: the agent keeps /opt/forge root-only.\n'
            '      [dpf.services.fmds.extra_helm_values.podSecurityContext]\n'
            '      runAsUser = 0\n'
            '      runAsGroup = 0\n'
            '\n'
            '      [dpf.services.otel]\n'
            f'      helm_repo_url = "{dpf_helm_repository}"\n'
            '      helm_chart = "nico-otelcol"\n'
            '      helm_version = "0.1.0"\n'
            f'      docker_repo_url = "{dpf_service_registry}/otelcol-contrib"\n'
            f'      docker_image_tag = "{image_tag}"\n'
            '\n'
            '      [dpf.services.otel.extra_helm_values.transceiverExporter.image]\n'
            f'      repository = "{dpf_service_registry}/transceiver-exporter"\n'
            f'      tag = "{image_tag}"',
            "DPF site configuration",
        )
    contents = replace_once(
        contents,
        '      # -----------------------------------------------------------------------\n'
        '      # InfiniBand (disabled unless your site has an IB fabric)',
        '      [networks.admin]\n'
        '      type = "admin"\n'
        f'      prefix = "{admin_prefix}"\n'
        f'      gateway = "{admin_gateway}"\n'
        '      mtu = 1500\n'
        '      reserve_first = 5\n'
        '\n'
        '      [networks.nico-local-bmc-underlay]\n'
        '      type = "underlay"\n'
        f'      prefix = "{bmc_prefix}"\n'
        f'      gateway = "{bmc_gateway}"\n'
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
            f'      metallb.universe.tf/loadBalancerIPs: "{api_vip}"',
            "nico-api VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""',
            f'      metallb.universe.tf/loadBalancerIPs: "{dhcp_vip}"',
            "DHCP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: DNS instance-0 VIP (external pool)',
            f'      - metallb.universe.tf/loadBalancerIPs: "{dns_vips[0]}"',
            "first DNS VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: DNS instance-1 VIP (external pool)',
            f'      - metallb.universe.tf/loadBalancerIPs: "{dns_vips[1]}"',
            "second DNS VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: PXE VIP (internal pool)',
            f'      metallb.universe.tf/loadBalancerIPs: "{pxe_vip}"',
            "PXE VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: SSH console VIP (internal pool)',
            f'      metallb.universe.tf/loadBalancerIPs: "{ssh_vip}"',
            "SSH console VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-0 VIP (internal pool)',
            f'      - metallb.universe.tf/loadBalancerIPs: "{ntp_vips[0]}"',
            "first NTP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-1 VIP (internal pool)',
            f'      - metallb.universe.tf/loadBalancerIPs: "{ntp_vips[1]}"',
            "second NTP VIP",
        ),
        (
            '      - metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: NTP instance-2 VIP (internal pool)',
            f'      - metallb.universe.tf/loadBalancerIPs: "{ntp_vips[2]}"',
            "third NTP VIP",
        ),
        (
            '      metallb.universe.tf/loadBalancerIPs: ""  # REQUIRED: unbound VIP (internal pool)',
            f'      metallb.universe.tf/loadBalancerIPs: "{unbound_vip}"',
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
        f'        nameservers: "{unbound_vip}"',
        "DHCP nameserver",
    )
    contents = replace_line(
        contents,
        '        ntpServer: ""             # REQUIRED: nico-ntp per-pod VIPs, comma-separated',
        f'        ntpServer: "{",".join(ntp_vips)}"',
        "DHCP NTP servers",
    )
    contents = replace_line(
        contents,
        '        provisioningServer: ""    # REQUIRED: nico-pxe VIP',
        f'        provisioningServer: "{pxe_vip}"',
        "DHCP provisioning server",
    )
    contents = replace_once(
        contents,
        "  config:\n    kea:\n      hookParameters:",
        "  config:\n"
        "    kea:\n"
        f'      hookLibraryPath: "{hook_library_path}"\n'
        "      hookParameters:",
        "Kea hook configuration",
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
        '\n'.join(f'          forward-addr: {server}' for server in upstream_dns),
        "upstream DNS resolver",
    )

    local_addresses = {
        "carbide-api.forge": f'["{api_vip}"]',
        "nico-api.forge": f'["{api_vip}"]',
        "carbide-pxe.forge": f'["{pxe_vip}"]',
        "nico-pxe.forge": f'["{pxe_vip}"]',
        "carbide-static-pxe.forge": f'["{pxe_vip}"]',
        "carbide-ntp.forge": "[" + ", ".join(f'\"{value}\"' for value in ntp_vips) + "]",
        "nico-ntp.forge": "[" + ", ".join(f'\"{value}\"' for value in ntp_vips) + "]",
        "unbound.forge": f'["{unbound_vip}"]',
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
