#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Consume only vmctl's environment file from the read-only NoCloud drive."""
import json
import os
from pathlib import Path
from pwd import getpwnam
import re
import shlex
import subprocess

import yaml

seed = Path("/run/vmctl-cidata")
state = Path("/var/lib/vmctl-seed")
config = yaml.safe_load((seed / "user-data").read_bytes())
entries = [entry["content"] for entry in config["write_files"]
           if entry["path"] == "/etc/vm/environment"]
if len(entries) != 1:
    raise ValueError("Expected one vmctl environment")
os.umask(0o077)
environment = Path("/etc/vm/environment")
environment.parent.mkdir(exist_ok=True)
environment.write_text(entries[0])
values = dict(word.split("=", 1) for word in shlex.split(entries[0]))
key = values["VM_SSH_AUTHORIZED_KEY"]
if not re.fullmatch(r"ssh-ed25519 [A-Za-z0-9+/=]+(?: [^\r\n]*)?", key):
    raise ValueError("Invalid vmctl SSH public key")
ssh = Path(getpwnam("root").pw_dir) / ".ssh"
ssh.mkdir(mode=0o700, exist_ok=True)
(ssh / "authorized_keys").write_text(key + "\n")
if "BMC_ROOT_PASSWORD_HASH" in values and not state.exists():
    hashed = values["BMC_ROOT_PASSWORD_HASH"]
    if not re.fullmatch(r"\$6\$[./A-Za-z0-9]{1,16}\$[./A-Za-z0-9]{86}", hashed):
        raise ValueError("Expected a SHA-512 crypt password hash")
    subprocess.run(["chpasswd", "-e"], input="root:" + hashed + "\n", text=True, check=True)
    state.touch(mode=0o600)

ipmi_lan = False
profile_name = values.get("BMC_HARDWARE_PROFILE", "")
if re.fullmatch(r"[A-Za-z0-9_-]+", profile_name):
    descriptor = Path("/usr/share/vmctl/profiles") / (profile_name + ".json")
    if descriptor.is_file():
        profile = json.loads(descriptor.read_text())
        key = profile["SerialEnvironment"]
        serial = values.get(key, "")
        if not re.fullmatch(r"[A-Za-z0-9_-]{1,64}", serial):
            raise ValueError(f"{key} must identify the bound device")
        profile["SerialNumber"] = serial
        version = values.get(profile.get("FirmwareVersionEnvironment", ""), "")
        if version:
            if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._+-]{0,63}", version):
                raise ValueError("Invalid board firmware inventory version")
            profile["FirmwareVersion"] = version
        runtime = Path("/run/vmctl")
        runtime.mkdir(exist_ok=True)
        ipmi_lan = profile.get("IpmiLan", False)
        if ipmi_lan:
            for path, value in ((Path("/etc/key_file"), os.urandom(8)),
                                (Path("/var/lib/vmctl-ipmi-guid"),
                                 Path("/proc/sys/kernel/random/uuid").read_bytes())):
                if not path.exists():
                    pending = path.with_suffix(".pending")
                    pending.write_bytes(value)
                    pending.replace(path)
            (runtime / "ipmi-lan").touch()
        for field, source in (("BaseMAC", "BaseMacEnvironment"), ("OobMAC", "OobMacEnvironment")):
            if source not in profile:
                continue
            mac = values.get(profile[source], "")
            if not re.fullmatch(r"(?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}", mac) or int(mac[:2], 16) & 1:
                raise ValueError(f"{profile[source]} must be a unicast MAC of the bound device")
            profile[field] = mac
        if "Hpe" in profile.get("ManagerOem", {}) and "BMC_HOST_BOOT_MAC" in values:
            mac = values["BMC_HOST_BOOT_MAC"]
            if not re.fullmatch(r"(?:[0-9A-Fa-f]{2}:){5}[0-9A-Fa-f]{2}", mac) or int(mac[:2], 16) & 1 or mac == "00:00:00:00:00:00":
                raise ValueError("Expected the unicast MAC of the host boot NIC")
            profile["HostBootMAC"] = mac.upper()
        registry = values.get("BMC_DPU_BFB_REGISTRY")
        if registry and profile.get("RshimControl"):
            if not re.fullmatch(r"[a-zA-Z0-9.-]+:[0-9]{1,5}", registry):
                raise ValueError("Invalid BMC_DPU_BFB_REGISTRY host and port")
            digest = values.get("BMC_DPU_INSTALLER_SHA256", "")
            if not re.fullmatch(r"[0-9a-f]{64}", digest):
                raise ValueError("Expected SHA-256 of the board EFI installer template")
            (runtime / "dpu-installer-sha256").write_text(digest)
            (runtime / "dpu-install-registry").write_text(registry)
        if "ManagerId" in profile:
            (runtime / "manager-id").write_text(profile["ManagerId"])
        (runtime / "system-id").write_text(profile["SystemId"])
        (runtime / "profile.json").write_text(json.dumps(profile))
        network = Path("/run/systemd/network/00-bmc-eth0.network.d")
        network.mkdir(parents=True, exist_ok=True)
        # networkd runs unprivileged; the seed's umask protects credentials.
        network.chmod(0o755)
        dropin = network / "90-vmctl-profile.conf"
        dropin.write_text(
            "[DHCPv4]\nClientIdentifier=mac\nVendorClassIdentifier="
            + profile["DHCPVendorClass"] + "\n"
        )
        dropin.chmod(0o644)
        subprocess.run(["networkctl", "reload"], check=True)

# Non-IPMI profiles retain their original password policy.
pam = Path("/etc/pam.d/common-password")
policy = "/usr/share/vmctl/password-" + ("ipmi" if ipmi_lan else "local")
if not pam.is_symlink() or os.readlink(pam) != policy:
    link = pam.with_suffix(".pending")
    link.unlink(missing_ok=True)
    link.symlink_to(policy)
    link.replace(pam)
