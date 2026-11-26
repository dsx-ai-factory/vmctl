#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Exercise bmcweb's property calls on a private D-Bus with a stand-in target."""
import asyncio
import importlib.util
from pathlib import Path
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
    client.disconnect()
    server.disconnect()


if __name__ == "__main__":
    asyncio.run(main())
