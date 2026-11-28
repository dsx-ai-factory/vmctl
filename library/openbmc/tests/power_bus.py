#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Exercise bmcweb's property calls on a private D-Bus with a stand-in target."""
import asyncio
import json
import importlib.util
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

from dbus_next import DBusError, Variant
from dbus_next.aio import MessageBus

path = Path(__file__).resolve().parents[1] / "meta-vmctl/recipes-phosphor/vmctl-power/files/power.py"
spec = importlib.util.spec_from_file_location("vmctl_power", path)
power = importlib.util.module_from_spec(spec)
spec.loader.exec_module(power)


async def main():
    server = await MessageBus().connect()
    client = await MessageBus().connect()
    with patch.object(power, "target", return_value="running") as shim:
        for instance, node, prop, state, transition, verb in (
            (power.Host(), "host0", "RequestedHostTransition", "CurrentHostState", "On", "start"),
            (power.Chassis(), "chassis0", "RequestedPowerTransition", "CurrentPowerState", "Off", "destroy"),
        ):
            name = instance.name
            path = "/xyz/openbmc_project/state/" + node
            server.export(path, instance)
            await server.request_name(name)
            proxy = client.get_proxy_object(name, path, await client.introspect(name, path))
            properties = proxy.get_interface("org.freedesktop.DBus.Properties")
            value = await properties.call_get(name, state)
            assert value.value == (name + (".HostState.Running" if node == "host0" else ".PowerState.On"))
            await properties.call_set(name, prop, Variant("s", name + ".Transition." + transition))
            shim.assert_called_with(verb)
            shim.reset_mock()
            try:
                await properties.call_set(name, prop, Variant("s", "other.target"))
            except DBusError as error:
                assert error.type == "org.freedesktop.DBus.Error.InvalidArgs"
            else:
                raise AssertionError("Unexpectedly accepted invalid transition")
            shim.assert_not_called()
    descriptor = Path(__file__).resolve().parents[1] / "meta-vmctl/recipes-phosphor/vmctl-profile-bluefield3/files/bluefield3.json"
    fields = json.loads(descriptor.read_text())
    fields["SerialNumber"] = "MT020000010003"
    asset = power.BoardAsset(fields)
    asset_path = "/xyz/openbmc_project/inventory/system"
    server.export(asset_path, asset)
    name = power.HOST
    proxy = client.get_proxy_object(name, asset_path, await client.introspect(name, asset_path))
    fields = await proxy.get_interface("org.freedesktop.DBus.Properties").call_get_all(asset.name)
    assert fields["SerialNumber"].value == "MT020000010003"
    assert fields["Manufacturer"].value == "Nvidia"
    assert fields["Model"].value == "BlueField-3 DPU"
    firmware = power.BoardFirmware("BF-25.10-20")
    software_path = "/xyz/openbmc_project/software/BMC_Firmware"
    server.export(software_path, firmware)
    proxy = client.get_proxy_object(name, software_path, await client.introspect(name, software_path))
    properties = await proxy.get_interface("org.freedesktop.DBus.Properties").call_get_all(firmware.name)
    assert properties["Version"].value == "BF-25.10-20"
    assert properties["Purpose"].value == "xyz.openbmc_project.Software.Version.VersionPurpose.BMC"
    with TemporaryDirectory() as directory:
        state = Path(directory) / "bios.json"
        bios = power.BlueFieldBios(state)
        node = "/com/nvidia/Vmctl/Bios"
        server.export(node, bios)
        proxy = client.get_proxy_object(name, node, await client.introspect(name, node))
        api = proxy.get_interface(bios.name)
        await api.call_stage({"HostPrivilegeLevel": "Restricted"})
        assert (await api.call_read(False))["HostPrivilegeLevel"] == "Privileged"
        assert (await api.call_read(True))["HostPrivilegeLevel"] == "Restricted"
        try:
            await api.call_stage({"HostPrivilegeLevel": "Privileged", "InternalCPUModel": "invalid"})
        except DBusError as error:
            assert error.type == "org.freedesktop.DBus.Error.InvalidArgs"
        else:
            raise AssertionError("invalid mixed update succeeded")
        restored = power.BlueFieldBios(state)
        with patch.object(power, "target", return_value=""):
            power.Host(restored).RequestedHostTransition = name + ".Transition.ForceWarmReboot"
        assert await api.call_read(False) == {"HostPrivilegeLevel": "Restricted",
                                               "InternalCPUModel": "Embedded"}
        server.unexport(node)
        hpe = power.HpeBios(Path(directory) / "hpe-bios.json")
        server.export(node, hpe)
        proxy = client.get_proxy_object(name, node, await client.introspect(name, node))
        api = proxy.get_interface(hpe.name)
        await api.call_stage({"UsbBoot": "Enabled"})
        assert (await api.call_read(False))["UsbBoot"] == "Disabled"
        assert (await api.call_read(True))["UsbBoot"] == "Enabled"
        hpe.apply()
        assert (await api.call_read(False))["UsbBoot"] == "Enabled"

        with patch.object(power, "target", return_value="network") as bound:
            assert await api.call_get_boot_order() == ["NIC.1", "HD.1"]
            bound.assert_called_once_with("boot-order")
            await api.call_set_boot_order(["HD.1", "NIC.1"])
            bound.assert_called_with("boot-order-disk")
        firmware_modes = {"Dhcpv4": "Enabled", "HttpSupport": "Auto"}
        await api.call_stage(firmware_modes)
        assert firmware_modes.items() <= (await api.call_read(False)).items()
        try:
            await api.call_stage({"Dhcpv4": "Disabled"})
        except DBusError as error:
            assert error.type == "org.freedesktop.DBus.Error.InvalidArgs"
        else:
            raise AssertionError("accepted unsupported firmware mode")
        hpe.configure_simulated({"IntelProcVtd": "Enabled"})
        with patch.object(power, "target") as shim:
            await api.call_stage({"IntelProcVtd": "Enabled"})
            for pending in (False, True):
                assert (await api.call_read(pending))["IntelProcVtd"] == "Enabled"
            try:
                await api.call_stage({"IntelProcVtd": "Disabled", "UsbBoot": "Disabled"})
            except DBusError as error:
                assert error.type == "org.freedesktop.DBus.Error.InvalidArgs"
            else:
                raise AssertionError("accepted a conflicting simulated value")
            assert (await api.call_read(True))["UsbBoot"] == "Enabled"
            shim.assert_not_called()
        for invalid in ({"Tpm2Operation": "Clear"}, {"Dhcpv4": "Enabled"}, {"Other": 1}, []):
            try:
                hpe.configure_simulated(invalid)
            except ValueError:
                pass
            else:
                raise AssertionError("invalid field definition accepted")
        hpe.configure_simulated({})
        assert "IntelProcVtd" not in await api.call_read(False)

        manager = power.HpeManager(Path(directory) / "nic")
        node = "/com/nvidia/Vmctl/HpeManager"
        server.export(node, manager)
        proxy = client.get_proxy_object(name, node, await client.introspect(name, node))
        api = proxy.get_interface(manager.name)
        assert not await api.call_get_virtual_nic()
        await api.call_set_virtual_nic(True)
        assert await api.call_get_virtual_nic()
        await api.call_set_virtual_nic(False)
        assert not await api.call_get_virtual_nic()
    client.disconnect()
    server.disconnect()


if __name__ == "__main__":
    asyncio.run(main())
