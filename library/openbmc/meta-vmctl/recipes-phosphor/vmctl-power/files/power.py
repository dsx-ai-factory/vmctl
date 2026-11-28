#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Expose vmctl's bound target on the OpenBMC host and chassis state interfaces."""
import asyncio
import json
from pathlib import Path
import subprocess
import shlex

from dbus_next import BusType, DBusError, PropertyAccess
from dbus_next.aio import MessageBus
from dbus_next.service import ServiceInterface, dbus_property, method

HOST = "xyz.openbmc_project.State.Host"
CHASSIS = "xyz.openbmc_project.State.Chassis"


def target(command):
    try:
        return subprocess.run(
            ["/usr/libexec/vm-bmc-virsh", command, "power-target"],
            check=True, capture_output=True, text=True, timeout=20,
        ).stdout.strip()
    except (OSError, subprocess.SubprocessError) as error:
        raise DBusError("org.freedesktop.DBus.Error.Failed",
                        f"Bound target operation {command} failed") from error


def powered():
    state = target("domstate")
    if state not in ("running", "shut off"):
        raise DBusError("org.freedesktop.DBus.Error.Failed", "Unknown target power state")
    return state == "running"


class BoardBios(ServiceInterface):
    """Pending board settings become current on the next bound target startup."""
    fixed = {}

    def __init__(self, path):
        super().__init__("com.nvidia.Vmctl.Bios")
        self.path = path
        self.simulated = {}

    def configure_simulated(self, attributes):
        if not isinstance(attributes, dict) or any(
                not isinstance(key, str) or not key or key in self.allowed or key in self.defaults or key in self.fixed
                or not isinstance(value, str) for key, value in attributes.items()):
            raise ValueError("Expected additional string BIOS attributes")
        self.simulated = attributes.copy()

    def load(self):
        if self.path.exists():
            return json.loads(self.path.read_text())
        return {"active": self.defaults.copy(), "pending": {}}

    def save(self, state):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text(json.dumps(state))
        tmp.replace(self.path)

    @method()
    def Read(self, pending: 'b') -> 'a{ss}':
        state = self.load()
        return state["active"] | (state["pending"] if pending else {}) | self.simulated | self.fixed

    @method()
    def Stage(self, attributes: 'a{ss}'):
        fixed = self.simulated | self.fixed
        if not attributes or any(value != fixed.get(key) and value not in self.allowed.get(key, ())
                                 for key, value in attributes.items()):
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", "Unsupported BIOS attribute")
        native = {key: value for key, value in attributes.items() if key not in fixed}
        if not native:
            return
        state = self.load()
        state["pending"].update(self.stage_settings(native))
        self.save(state)

    def stage_settings(self, attributes):
        return attributes

    @method()
    def ArmNetworkBoot(self):
        target("boot-once-network")

    def apply(self):
        state = self.load()
        if state["pending"]:
            state["active"].update(state["pending"])
            state["pending"].clear()
            self.save(state)


class BlueFieldBios(BoardBios):
    defaults = {"HostPrivilegeLevel": "Privileged", "InternalCPUModel": "Embedded"}
    allowed = {"HostPrivilegeLevel": ("Privileged", "Restricted"),
               "InternalCPUModel": ("Embedded",)}

    def __init__(self, path=Path("/var/lib/vmctl-bluefield-bios.json")):
        super().__init__(path)


class HpeBios(BoardBios):
    defaults = {"UsbBoot": "Disabled"}
    # On the qualified EDK2/MLX5 host, HTTPv4 obtains the boot URI via DHCP.
    # These fixed firmware modes are independent of the next boot device.
    fixed = {"Dhcpv4": "Enabled", "HttpSupport": "Auto"}
    # The HPE board presents its single virtual console under the iLO BIOS names.
    serial = {
        "EmbeddedSerialPort": "Com2Irq3",
        "EmsConsole": "Virtual",
        "SerialConsoleBaudRate": "BaudRate115200",
        "SerialConsoleEmulation": "Vt100Plus",
        "SerialConsolePort": "Virtual",
        "UefiSerialDebugLevel": "ErrorsOnly",
        "VirtualSerialPort": "Com1Irq4",
    }
    allowed = {key: (value,) for key, value in serial.items()}
    allowed["UsbBoot"] = ("Enabled", "Disabled")
    allowed["Tpm2Operation"] = ("Clear",)
    allowed["TpmVisibility"] = ("Visible",)

    @method()
    def GetBootOrder(self) -> 'as':
        device = target("boot-order")
        if device == "disk":
            return ["HD.1", "NIC.1"]
        if device == "network":
            return ["NIC.1", "HD.1"]
        raise DBusError("org.freedesktop.DBus.Error.Failed", "Unknown bound host boot order")

    @method()
    def SetBootOrder(self, order: 'as'):
        if order == ["NIC.1", "HD.1"]:
            target("boot-order-network")
        elif order == ["HD.1", "NIC.1"]:
            target("boot-order-disk")
        else:
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", "Invalid boot order")

    def stage_settings(self, attributes):
        settings = dict(attributes)
        if "TpmVisibility" in settings and "Tpm2Operation" not in settings:
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs",
                            "TPM visibility requires a bound TPM clear request")
        if settings.pop("Tpm2Operation", None) == "Clear":
            target("tpm-clear-on-reset")
        return settings


class HpeManager(ServiceInterface):
    def __init__(self, path):
        super().__init__("com.nvidia.Vmctl.HpeManager")
        self.path = path

    @method()
    def GetVirtualNic(self) -> 'b':
        return self.path.exists() and self.path.read_text() == "enabled"

    @method()
    def SetVirtualNic(self, enabled: 'b'):
        tmp = self.path.with_suffix(".tmp")
        tmp.write_text("enabled" if enabled else "disabled")
        tmp.replace(self.path)


class Host(ServiceInterface):
    def __init__(self, bios=None):
        super().__init__(HOST)
        self.bios = bios
        self.requested = HOST + ".Transition.Off"

    @dbus_property(access=PropertyAccess.READ)
    def CurrentHostState(self) -> 's':
        return HOST + (".HostState.Running" if powered() else ".HostState.Off")

    @dbus_property()
    def RequestedHostTransition(self) -> 's':
        return self.requested

    @RequestedHostTransition.setter
    def RequestedHostTransition(self, value: 's'):
        verbs = {"On": "start", "Off": "shutdown", "ForceWarmReboot": "reset",
                 "GracefulWarmReboot": "reboot", "Reboot": "reset"}
        command = verbs.get(value.removeprefix(HOST + ".Transition."))
        if not value.startswith(HOST + ".Transition.") or not command:
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", "Unsupported host transition")
        target(command)
        if self.bios and command in ("start", "reset", "reboot"):
            self.bios.apply()
        self.requested = value


class Chassis(ServiceInterface):
    def __init__(self):
        super().__init__(CHASSIS)
        self.requested = CHASSIS + ".Transition.Off"

    @dbus_property(access=PropertyAccess.READ)
    def CurrentPowerState(self) -> 's':
        return CHASSIS + (".PowerState.On" if powered() else ".PowerState.Off")

    @dbus_property()
    def RequestedPowerTransition(self) -> 's':
        return self.requested

    @RequestedPowerTransition.setter
    def RequestedPowerTransition(self, value: 's'):
        if value != CHASSIS + ".Transition.Off":
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", "Unsupported chassis transition")
        target("destroy")
        self.requested = value


class BoardAsset(ServiceInterface):
    def __init__(self, fields):
        super().__init__("xyz.openbmc_project.Inventory.Decorator.Asset")
        self.fields = fields

    @dbus_property(access=PropertyAccess.READ)
    def Manufacturer(self) -> 's':
        return self.fields["Manufacturer"]

    @dbus_property(access=PropertyAccess.READ)
    def Model(self) -> 's':
        return self.fields["Model"]

    @dbus_property(access=PropertyAccess.READ)
    def SerialNumber(self) -> 's':
        return self.fields["SerialNumber"]

    @dbus_property(access=PropertyAccess.READ)
    def PartNumber(self) -> 's':
        return self.fields["PartNumber"]


class BoardGuid(ServiceInterface):
    def __init__(self, guid):
        super().__init__("xyz.openbmc_project.Common.UUID")
        self.guid = guid

    @dbus_property(access=PropertyAccess.READ)
    def UUID(self) -> 's':
        return self.guid


class BoardFirmware(ServiceInterface):
    def __init__(self, version):
        super().__init__("xyz.openbmc_project.Software.Version")
        self.version = version

    @dbus_property(access=PropertyAccess.READ)
    def Version(self) -> 's':
        return self.version

    @dbus_property(access=PropertyAccess.READ)
    def Purpose(self) -> 's':
        return self.name + ".VersionPurpose.BMC"


class RshimControl(ServiceInterface):
    """Select the virtual board's RShim management endpoint."""
    def __init__(self):
        super().__init__("com.nvidia.Vmctl.Rshim")
        self.path = Path("/var/lib/vmctl-rshim-owner")
        self.owner = self.path.read_text().strip() if self.path.exists() else "Host"
        if self.owner not in ("Host", "Bmc", "None"):
            raise ValueError("Invalid stored RShim owner")

    def select(self, endpoint, enable):
        owner = endpoint if enable else ("None" if self.owner == endpoint else self.owner)
        if owner != self.owner:
            pending = self.path.with_suffix(".tmp")
            pending.write_text(owner + "\n")
            pending.replace(self.path)
            self.owner = owner
            self.emit_properties_changed({"HostEnabled": owner == "Host", "BmcEnabled": owner == "Bmc"})

    @dbus_property()
    def HostEnabled(self) -> 'b':
        return self.owner == "Host"

    @HostEnabled.setter
    def HostEnabled(self, value: 'b'):
        self.select("Host", value)

    @dbus_property()
    def BmcEnabled(self) -> 'b':
        return self.owner == "Bmc"

    @BmcEnabled.setter
    def BmcEnabled(self, value: 'b'):
        self.select("Bmc", value)


async def main():
    powered()
    bus = await MessageBus(bus_type=BusType.SYSTEM).connect()
    inventory = "/xyz/openbmc_project/inventory"
    # Mapper subtree queries require the parent path itself to be registered.
    bus.export(inventory, ServiceInterface("com.nvidia.Vmctl.Inventory"))
    bus.export(inventory + "/system", ServiceInterface("xyz.openbmc_project.Inventory.Item.System"))
    descriptor = Path("/run/vmctl/profile.json")
    fields = json.loads(descriptor.read_text()) if descriptor.exists() else {}
    if fields.get("IpmiLan"):
        guid = Path("/var/lib/vmctl-ipmi-guid").read_text().strip()
        bus.export(inventory + "/bmc", BoardGuid(guid))
    if "FirmwareVersion" in fields:
        software = "/xyz/openbmc_project/software"
        bus.export(software, ServiceInterface("com.nvidia.Vmctl.SoftwareInventory"))
        bus.export(software + "/" + fields["FirmwareInventoryId"],
                   BoardFirmware(fields["FirmwareVersion"]))
    bios = None
    if fields.get("SystemId") == "Bluefield":
        bios = BlueFieldBios()
    elif "Hpe" in fields.get("ManagerOem", {}):
        bios = HpeBios(Path("/var/lib/vmctl-hpe-bios.json"))
        bus.export("/com/nvidia/Vmctl/HpeManager", HpeManager(Path("/var/lib/vmctl-hpe-nic")))
    if bios:
        environment = Path("/etc/vm/environment")
        if environment.exists():
            values = dict(word.split("=", 1) for word in shlex.split(environment.read_text()))
            bios.configure_simulated(json.loads(values.get("BMC_SIMULATED_BIOS_ATTRIBUTES", "{}")))
        bus.export("/com/nvidia/Vmctl/Bios", bios)
    if fields.get("RshimControl"):
        bus.export("/com/nvidia/Vmctl/Rshim", RshimControl())
    chassis_path = inventory + "/" + fields.get("ChassisId", "chassis")
    bus.export(chassis_path, ServiceInterface("xyz.openbmc_project.Inventory.Item.Chassis"))
    if fields:
        for item in (inventory + "/system", chassis_path):
            bus.export(item, BoardAsset(fields))
    for path, interface in (("host0", Host(bios)), ("chassis0", Chassis())):
        bus.export("/xyz/openbmc_project/state/" + path, interface)
        await bus.request_name(interface.name)
    await bus.wait_for_disconnect()


if __name__ == "__main__":
    asyncio.run(main())
