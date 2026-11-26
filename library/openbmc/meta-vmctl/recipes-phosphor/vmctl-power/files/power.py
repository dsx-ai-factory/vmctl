#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Expose vmctl's bound target on the OpenBMC host and chassis state interfaces."""
import asyncio
import subprocess

from dbus_next import BusType, DBusError, PropertyAccess
from dbus_next.aio import MessageBus
from dbus_next.service import ServiceInterface, dbus_property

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


class Host(ServiceInterface):
    def __init__(self):
        super().__init__(HOST)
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


async def main():
    powered()
    bus = await MessageBus(bus_type=BusType.SYSTEM).connect()
    inventory = "/xyz/openbmc_project/inventory"
    # Mapper subtree queries require the parent path itself to be registered.
    bus.export(inventory, ServiceInterface("com.nvidia.Vmctl.Inventory"))
    bus.export(inventory + "/system", ServiceInterface("xyz.openbmc_project.Inventory.Item.System"))
    bus.export(inventory + "/chassis", ServiceInterface("xyz.openbmc_project.Inventory.Item.Chassis"))
    for path, interface in (("host0", Host()), ("chassis0", Chassis())):
        bus.export("/xyz/openbmc_project/state/" + path, interface)
        await bus.request_name(interface.name)
    await bus.wait_for_disconnect()


if __name__ == "__main__":
    asyncio.run(main())
