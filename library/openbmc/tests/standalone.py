#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Run an authenticated native OpenBMC power cycle against two offline fixtures."""
import argparse
import json
from pathlib import Path
import secrets
import textwrap
import subprocess
import tempfile
import time

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("--vm", default="vm")
parser.add_argument("--state-dir")
parser.add_argument("--image", default="library/openbmc-arm64:dev")
profiles = parser.add_mutually_exclusive_group()
profiles.add_argument("--host-profile", action="store_true", help="exercise the HPE host profile")
profiles.add_argument("--bluefield3", action="store_true", help="exercise the optional DPU profile")
parser.add_argument("--install-check", action="store_true", help="exercise failed DPU installer tasks")
args = parser.parse_args()
if args.install_check and not args.bluefield3:
    parser.error("--install-check requires --bluefield3")
vm = [args.vm] if args.state_dir is None else [args.vm, "--state-dir", args.state_dir]
prefix = "openbmc-test-" + secrets.token_hex(4)
password = secrets.token_urlsafe(24)


def call(command, **kwargs):
    return subprocess.run(command, text=True, capture_output=True, check=True,
                          timeout=kwargs.pop("timeout", 90), **kwargs).stdout.strip()


def state(role):
    return json.loads(call(vm + ["inspect", prefix + "-" + role]))["state"]


def until(check, name, timeout=180):
    end = time.monotonic() + timeout
    while True:
        try:
            if check():
                return
        except (subprocess.CalledProcessError, subprocess.TimeoutExpired):
            pass
        if time.monotonic() >= end:
            raise RuntimeError("Timed out waiting for " + name)
        time.sleep(2)


def http(path, payload=None, method=None, content_type="application/json"):
    # Curl reads credentials on stdin and connects through guest loopback.
    command = vm + ["shell", prefix + "-bmc", "--", "curl", "--config", "-",
                    "-kfsS", "--max-time", "20", "https://127.0.0.1" + path]
    if method:
        command += ["-X", method]
    if payload:
        command += ["-H", "Content-Type: " + content_type, "-d", json.dumps(payload)]
    return call(command, input='user = "root:' + password + '"\n')


with tempfile.TemporaryDirectory(prefix="openbmc-standalone-") as temp:
    stack_file = Path(temp) / "vm.yaml"
    password_hash = call(["openssl", "passwd", "-6", "-stdin"], input=password + "\n")
    roles = {}
    for role in ("target", "control", "bmc", "unbound"):
        roles[prefix + "-" + role] = {
            "image": args.image if role in ("bmc", "unbound") else "library/ubuntu-26.04-arm64:latest",
            "arch": "aarch64", "accelerator": "kvm", "cpu_model": "host",
            "firmware": "/usr/share/qemu-efi-aarch64/QEMU_EFI.fd", "cpus": 1,
            "memory_mib": 1024, "nics": [], "allow_egress": False, "wait_ready": False,
        }
    roles[prefix + "-bmc"]["power_target"] = prefix + "-target"
    for role in ("bmc", "unbound"):
        roles[prefix + "-" + role]["env"] = {"BMC_ROOT_PASSWORD_HASH": {"value": password_hash}}
    manifest = {"version": "0.6", "name": prefix, "vms": roles}
    if args.bluefield3 or args.host_profile:
        network_name = prefix + "-oob"
        manifest["networks"] = {network_name: {}}
        bmc = roles[prefix + "-bmc"]
        bmc["nics"] = [{"network": network_name, "mac": "02:00:00:01:00:01"}]
    if args.bluefield3:
        for key, value in {"BMC_HARDWARE_PROFILE": "bluefield3",
                           "BMC_DPU_SERIAL": "MT020000010003",
                           "BMC_DPU_BMC_FIRMWARE": "BF-25.10-20",
                           "BMC_DPU_PF0_MAC": "02:00:00:01:00:02",
                           "BMC_DPU_OOB_MAC": "02:00:00:01:00:03"}.items():
            bmc["env"][key] = {"value": value}
    if args.host_profile:
        roles[prefix + "-bmc"]["env"].update(
            BMC_HARDWARE_PROFILE={"value": "hpe_proliant_dl380a_gen11"},
            BMC_HOST_SERIAL={"value": "020000010004"},
            BMC_HOST_BOOT_MAC={"value": "02:00:00:01:00:02"})
    if args.install_check:
        bmc["env"]["BMC_DPU_BFB_REGISTRY"] = {"value": "127.0.0.1:1"}
        bmc["env"]["BMC_DPU_INSTALLER_SHA256"] = {"value": "0" * 64}
    stack_file.write_text(json.dumps(manifest))
    stack = vm + ["stack", "-f", str(stack_file)]
    call(stack + ["validate"])
    try:
        call(stack + ["up"], timeout=600)
        until(lambda: bool(json.loads(http("/redfish/v1/Systems"))["Members"]), "Redfish")
        def unbound_refused():
            command = ('test "$(systemctl show vmctl-power -p ExecMainStatus --value)" = 1 '
                       "&& ! systemctl is-active --quiet bmcweb")
            call(vm + ["shell", prefix + "-unbound", "--", "sh", "-ec", command])
            return True

        # bmcweb asks the mapper for children relative to the inventory root.
        inventory = call(vm + ["shell", prefix + "-bmc", "--", "busctl", "call",
                               "xyz.openbmc_project.ObjectMapper", "/xyz/openbmc_project/object_mapper",
                               "xyz.openbmc_project.ObjectMapper", "GetSubTreePaths", "sias",
                               "/xyz/openbmc_project/inventory", "0", "1",
                               "xyz.openbmc_project.Inventory.Item.System"])
        assert '"/xyz/openbmc_project/inventory/system"' in inventory, inventory
        until(unbound_refused, "unbound startup refusal")
        print("PASS unbound BMC refused target control", flush=True)
        root = json.loads(http("/redfish/v1"))
        if args.bluefield3:
            call(vm + ["shell", prefix + "-bmc", "--", "sh", "-ec",
                       "test ! -e /run/vmctl/ipmi-lan && "
                       "! systemctl is-active --quiet phosphor-ipmi-net@eth0.socket"])
            assert root["Vendor"] == "Nvidia" and root["Product"] == "BlueField-3 DPU"
            system = json.loads(http("/redfish/v1/Systems/Bluefield"))
            assert system["SerialNumber"] == "MT020000010003"
            collection_uri = "/redfish/v1/UpdateService/FirmwareInventory"
            firmware_uri = collection_uri + "/BMC_Firmware"
            inventory = json.loads(http(collection_uri))
            assert {"@odata.id": firmware_uri} in inventory["Members"]
            firmware = json.loads(http(firmware_uri))
            assert (firmware["Id"], firmware["Version"]) == ("BMC_Firmware", "BF-25.10-20")
            print("PASS board firmware inventory", flush=True)
            assert "SecureBoot" not in system
            secure_boot = "/redfish/v1/Systems/Bluefield/SecureBoot"
            status = call(vm + ["shell", prefix + "-bmc", "--", "curl", "-ksS",
                                "--config", "-", "-o", "/dev/null", "-w", "%{http_code}",
                                "https://127.0.0.1" + secure_boot],
                          input='user = "root:' + password + '"\n')
            assert status == "503", status
            # A delegate with a pending change distinguishes the two Redfish fields.
            delegate = textwrap.dedent("""
                import asyncio
                from dbus_next import BusType, PropertyAccess
                from dbus_next.aio import MessageBus
                from dbus_next.service import ServiceInterface, dbus_property
                class Fixture(ServiceInterface):
                    @dbus_property(access=PropertyAccess.READ)
                    def Enabled(self) -> 'b':
                        return True
                    @dbus_property(access=PropertyAccess.READ)
                    def CurrentBootEnabled(self) -> 'b':
                        return False
                async def main():
                    bus = await MessageBus(bus_type=BusType.SYSTEM).connect()
                    bus.export('/com/nvidia/Vmctl/TargetFirmware', Fixture('com.nvidia.Vmctl.SecureBoot'))
                    await bus.request_name('com.nvidia.Vmctl.TargetFirmware')
                    await bus.wait_for_disconnect()
                asyncio.run(main())
            """)
            fixture = "/run/secure-boot-test.py"
            call(vm + ["shell", prefix + "-bmc", "--", "tee", fixture], input=delegate)
            call(vm + ["shell", prefix + "-bmc", "--", "systemd-run",
                       "--unit=secure-boot-test", "/usr/bin/python3", fixture])
            until(lambda: bool(http(secure_boot)), "SecureBoot provider")
            assert json.loads(http("/redfish/v1/Systems/Bluefield"))["SecureBoot"]["@odata.id"] == secure_boot
            secure = json.loads(http(secure_boot))
            assert secure["SecureBootEnable"] is True
            assert secure["SecureBootCurrentBoot"] == "Disabled"
            print("PASS SecureBoot delegated read and missing-provider response", flush=True)
            manager = "/redfish/v1/Managers/Bluefield_BMC"
            assert {"@odata.id": manager} in json.loads(http("/redfish/v1/Managers"))["Members"]
            ca = Path(temp) / "ca.pem"
            ca_key = Path(temp) / "ca.key"
            call(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                  "-keyout", str(ca_key), "-out", str(ca), "-days", "1",
                  "-subj", "/CN=vmctl test CA", "-addext", "basicConstraints=critical,CA:TRUE"])
            store = manager + "/Truststore/Certificates"
            installed = json.loads(http(store, {"CertificateType": "PEM", "CertificateString": ca.read_text()}))
            cert_uri = installed["@odata.id"]
            assert cert_uri.startswith(store + "/")
            assert json.loads(http(cert_uri))["CertificateString"].strip() == ca.read_text().strip()
            print("PASS native BlueField truststore CA install and readback", flush=True)
            system_uri = system["@odata.id"]
            bios = system_uri + "/Bios"
            settings = json.loads(http(bios))["@Redfish.Settings"]["SettingsObject"]["@odata.id"]
            password_fields = {"CurrentUefiPassword": "old-test-value", "UefiPassword": "new-test-value"}
            http(settings, {"Attributes": password_fields}, "PATCH")
            for path in (bios, settings):
                fields = json.loads(http(path))["Attributes"]
                assert all(fields[key] == "" for key in password_fields)
            http(settings, {"Attributes": {**password_fields, "HostPrivilegeLevel": "Restricted"}}, "PATCH")
            assert json.loads(http(settings))["Attributes"]["HostPrivilegeLevel"] == "Restricted"
            assert json.loads(http(bios))["Attributes"]["HostPrivilegeLevel"] == "Privileged"
            print("PASS BlueField stages BIOS configuration", flush=True)
            rshim_action = system_uri + "/Oem/Nvidia/Actions/HostRshim.Set"
            manager_oem = manager + "/Oem/Nvidia"
            def rshim_side(property_name):
                return call(vm + ["shell", prefix + "-bmc", "--", "busctl", "get-property",
                                  "xyz.openbmc_project.State.Host", "/com/nvidia/Vmctl/Rshim",
                                  "com.nvidia.Vmctl.Rshim", property_name])
            http(rshim_action, {"HostRshim": "Disabled"}, content_type="text/plain; charset=utf-8")
            assert rshim_side("HostEnabled") == "b false"
            http(manager_oem, {"BmcRShim": {"BmcRShimEnabled": True}}, "PATCH")
            assert rshim_side("BmcEnabled") == "b true"
            http(rshim_action, {"HostRshim": "Enabled"})
            assert rshim_side("HostEnabled") == "b true" and rshim_side("BmcEnabled") == "b false"
            print("PASS BlueField RShim ownership changes", flush=True)
            if args.install_check:
                http(manager_oem, {"BmcRShim": {"BmcRShimEnabled": True}}, "PATCH")
                action = "/redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate"
                body = {"ImageURI": "127.0.0.1:1/bfb/??test.bfb,bfcfg/test?/bfb-to-install",
                        "TransferProtocol": "HTTP", "Targets": ["redfish/v1/UpdateService/FirmwareInventory/DPU_OS"]}
                task = json.loads(http(action, body))
                until(lambda: json.loads(http(task["@odata.id"]))["TaskState"] == "Exception",
                      "registry failure reported through Redfish")
                print("PASS delegated SimpleUpdate reports failed transfer as a task exception", flush=True)
            https_store = manager + "/NetworkProtocol/HTTPS/Certificates"
            actions = "/redfish/v1/CertificateService/Actions/CertificateService."
            csr = json.loads(http(actions + "GenerateCSR", {
                "CommonName": "127.0.0.1", "City": "Santa Clara", "Country": "US",
                "Organization": "NVIDIA", "OrganizationalUnit": "NBU", "State": "CA",
                "CertificateCollection": {"@odata.id": https_store},
                "AlternativeNames": ["IP: 127.0.0.1", "DNS: localhost"],
            }))
            extensions = Path(temp) / "server.ext"
            extensions.write_text("subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth\n")
            signed = call(["openssl", "x509", "-req", "-CA", str(ca), "-CAkey", str(ca_key),
                           "-set_serial", "2", "-days", "1", "-extfile", str(extensions)],
                          input=csr["CSRString"])
            http(actions + "ReplaceCertificate", {
                "CertificateType": "PEM", "CertificateString": signed,
                "CertificateUri": {"@odata.id": https_store + "/1"},
            })
            guest = vm + ["shell", prefix + "-bmc", "--"]
            call(guest + ["tee", "/run/test-ca.pem"], input=ca.read_text())
            until(lambda: bool(call(guest + ["curl", "-fsS", "--cacert", "/run/test-ca.pem",
                                             "https://127.0.0.1/redfish/v1/"])),
                  "TLS server certificate signed by test CA")
            print("PASS BlueField CSR, server certificate replacement and TLS verification", flush=True)
            oem = json.loads(http(system["Oem"]["Nvidia"]["@odata.id"]))
            assert (oem["Mode"], oem["BaseMAC"]) == ("DpuMode", "020000010002")
            nics = json.loads(http(system["EthernetInterfaces"]["@odata.id"]))
            nic = json.loads(http(nics["Members"][0]["@odata.id"]))
            assert nic["MACAddress"] == "02:00:00:01:00:03"
            print("PASS BlueField system, serial, PF0 and out-of-band MAC", flush=True)
        else:
            assert root.get("Product") != "BlueField-3 DPU"
            system_uri = json.loads(http("/redfish/v1/Systems"))["Members"][0]["@odata.id"]
            assert "SecureBoot" not in json.loads(http(system_uri))
            if args.host_profile:
                assert root["Vendor"] == "HPE"
                bios = json.loads(http(system_uri + "/Bios"))
                assert bios["@odata.context"].endswith("#Bios.Bios")
                assert bios["Attributes"]["UsbBoot"] == "Disabled"
                boot = json.loads(http(system_uri))["Boot"]
                options = json.loads(http(boot["BootOptions"]["@odata.id"]))
                members = [json.loads(http(ref["@odata.id"])) for ref in options["Members"]]
                assert {m["BootOptionReference"] for m in members} == set(boot["BootOrder"])
                assert next(m["DisplayName"] for m in members if m["Id"] == "NIC.1") == "UEFI HTTP IPv4 02:00:00:01:00:02"
                for path in (system_uri, "/redfish/v1/Chassis/1"):
                    assert json.loads(http(path))["SerialNumber"] == "020000010004"
                manager = json.loads(http("/redfish/v1/Managers/1"))
                assert "FirmwareVersion" not in manager
                assert manager["Oem"]["Hpe"]["VirtualNICEnabled"] is False
                for enabled in (True, False):
                    http("/redfish/v1/Managers/1/", {"Oem": {"Hpe": {"VirtualNICEnabled": enabled}}}, "PATCH")
                    observed = json.loads(http("/redfish/v1/Managers/1"))
                    assert observed["Oem"]["Hpe"]["VirtualNICEnabled"] is enabled
                protocol = manager["NetworkProtocol"]["@odata.id"]
                # srvcfg-manager discovers the protocol after systemd finishes booting.
                for enabled in (False, True):
                    until(lambda: http(protocol, {"IPMI": {"ProtocolEnabled": enabled}},
                                       "PATCH") is not None, "Redfish IPMI service control")
                    until(lambda: json.loads(http(protocol))["IPMI"]["ProtocolEnabled"] == enabled,
                          f"IPMI LAN enabled={enabled}")
                print("PASS HPE Redfish IPMI LAN service control", flush=True)
                print("PASS HPE host inventory and manager virtual NIC state", flush=True)
        if args.install_check:
            guest = vm + ["shell", prefix + "-bmc", "--", "systemctl"]
            call(guest + ["stop", "vmctl-dpu-install.service"])
            call(guest + ["restart", "vmctl-power.service"])
            until(lambda: call(guest + ["is-active", "vmctl-dpu-install.service"]) == "active",
                  "installer recovery after power provider restart")
        def boot_id(role):
            return call(vm + ["shell", prefix + "-" + role, "--", "cat",
                              "/proc/sys/kernel/random/boot_id"])
        until(lambda: bool(boot_id("target")), "target SSH")
        before = boot_id("bmc")
        target_boot = boot_id("target")
        manager = json.loads(http("/redfish/v1/Managers"))["Members"][0]["@odata.id"]
        http(manager + "/Actions/Manager.Reset", {"ResetType": "GracefulRestart"})
        until(lambda: boot_id("bmc") != before and bool(http("/redfish/v1")), "BMC reboot")
        assert boot_id("target") == target_boot
        print("PASS BMC reset preserved target boot ID", flush=True)
        system = json.loads(http("/redfish/v1/Systems"))["Members"][0]["@odata.id"]
        for action, expected in (("ForceOff", "stopped"), ("On", "running")):
            http(system + "/Actions/ComputerSystem.Reset", {"ResetType": action})
            until(lambda: state("target") == expected, "target " + expected)
            assert state("control") == "running"
            observed = json.loads(http(system))["PowerState"]
            assert observed == ("Off" if expected == "stopped" else "On"), observed
            print(f"PASS {action}: target={expected}, control=running", flush=True)
    finally:
        call(stack + ["down", "--force"], timeout=600)
