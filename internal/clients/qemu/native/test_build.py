#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Exercise the release build recipe without compiling or launching QEMU."""
import os
import pathlib
import shutil
import subprocess
import tempfile
import unittest


def write_patch_preimage(source, patch):
    """Create each patched file from the context and removed lines of its hunks."""
    path = None
    for line in patch.read_text().splitlines():
        if line.startswith("--- a/"):
            path = source / line[len("--- a/"):]
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("")
        elif path is not None and line[:1] in (" ", "-") and not line.startswith("--- "):
            with path.open("a") as output:
                output.write(line[1:] + "\n")


class ReleaseBuildTest(unittest.TestCase):
    def run_recipe(self, version):
        with tempfile.TemporaryDirectory(prefix="vmctl-release-test-") as temporary:
            root = pathlib.Path(temporary)
            source = root / "source"
            misc = source / "hw" / "misc"
            misc.mkdir(parents=True)
            (source / "VERSION").write_text(version + "\n")
            (misc / "meson.build").write_text("")
            recipe = pathlib.Path(__file__).with_name("build.sh")
            write_patch_preimage(source, recipe.with_name("aspeed-i2c-slave-slot.patch"))
            configure = source / "configure"
            configure.write_text('#!/bin/sh\nprintf "%s\\n" "$@" > configure.args\n')
            configure.chmod(0o755)
            tools = root / "bin"
            tools.mkdir()
            for command in ("cat", "cp", "dirname", "mkdir", "patch", "realpath"):
                tools.joinpath(command).symlink_to(shutil.which(command))
            ninja = tools / "ninja"
            ninja.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >> ninja.args\n')
            ninja.chmod(0o755)
            result = subprocess.run(
                ["/bin/bash", str(recipe), str(source), str(root / "install")],
                env=dict(os.environ, PATH=str(tools), VMCTL_QEMU_JOBS="2"),
                capture_output=True, text=True, check=False,
            )
            if version != "11.1.0":
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("expected QEMU 11.1.0 release source", result.stderr)
                self.assertFalse((source / "build-vmctl").exists())
                self.assertNotIn("aspeed_i2c_bus_new_update_slave_addr",
                                 (source / "hw/i2c/aspeed_i2c.c").read_text())
                return
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual((misc / "vmctl-pci.c").read_bytes(),
                             recipe.with_name("vmctl-pci.c").read_bytes())
            self.assertIn("files('vmctl-pci.c')", (misc / "meson.build").read_text())
            controller = (source / "hw/i2c/aspeed_i2c.c").read_text()
            self.assertEqual(controller.count("aspeed_i2c_bus_new_update_slave_addr(bus);"), 2)
            self.assertNotIn("i2c_slave_set_address(bus->slave, bus->regs[R_I2CS_DEV_ADDR]);",
                             controller)
            self.assertIn("FIELD(I2CS_DEV_ADDR, ADDR3_EN, 23, 1)",
                          (source / "include/hw/i2c/aspeed_i2c.h").read_text())
            build = source / "build-vmctl"
            arguments = (build / "configure.args").read_text().splitlines()
            self.assertIn("--target-list=x86_64-softmmu,aarch64-softmmu", arguments)
            self.assertIn("--enable-usb-redir", arguments)
            self.assertIn("--disable-download", arguments)
            self.assertEqual((build / "ninja.args").read_text().splitlines(),
                             ["-j 2", "install"])

    def test_builds_both_emulators_with_native_frontend_on_11_1_0(self):
        self.run_recipe("11.1.0")

    def test_rejects_old_release_without_arm_nested_kvm(self):
        self.run_recipe("9.2.4")


if __name__ == "__main__":
    unittest.main()
