#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Expose vmctl's bound target on the OpenBMC host and chassis state interfaces."""
import asyncio
import json
from pathlib import Path
import subprocess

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


class BlueFieldBios(ServiceInterface):
    """Pending board settings become current on the next bound target startup."""
    defaults = {"HostPrivilegeLevel": "Privileged", "InternalCPUModel": "Embedded"}
    allowed = {"HostPrivilegeLevel": ("Privileged", "Restricted"),
               "InternalCPUModel": ("Embedded",)}

    def __init__(self, path=Path("/var/lib/vmctl-bluefield-bios.json")):
        super().__init__("com.nvidia.Vmctl.Bios")
        self.path = path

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
        return state["active"] | (state["pending"] if pending else {})

    @method()
    def Stage(self, attributes: 'a{ss}'):
        if not attributes or any(value not in self.allowed.get(key, ())
                                 for key, value in attributes.items()):
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", "Unsupported BIOS attribute")
        state = self.load()
        state["pending"].update(attributes)
        self.save(state)

    @method()
    def ArmNetworkBoot(self):
        target("boot-once-network")

    def apply(self):
        state = self.load()
        if state["pending"]:
            state["active"].update(state["pending"])
            state["pending"].clear()
            self.save(state)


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
    if "FirmwareVersion" in fields:
        software = "/xyz/openbmc_project/software"
        bus.export(software, ServiceInterface("com.nvidia.Vmctl.SoftwareInventory"))
        bus.export(software + "/" + fields["FirmwareInventoryId"],
                   BoardFirmware(fields["FirmwareVersion"]))
    bios = None
    if fields.get("SystemId") == "Bluefield":
        bios = BlueFieldBios()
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
