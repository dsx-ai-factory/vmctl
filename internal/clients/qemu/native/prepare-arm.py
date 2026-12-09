#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Wire vmctl callbacks into the pinned Arm KVM and DSDT builders."""
from pathlib import Path
import shutil
import sys


def insert(lines, start, marker, addition, *, after=False):
    begin = next(index for index, line in enumerate(lines) if line.startswith(start))
    index = next(i for i in range(begin, len(lines)) if marker in lines[i])
    lines.insert(index + int(after), addition + "\n")


def prepare(root):
    assets = Path(__file__).resolve().parent
    shutil.copyfile(assets / "arm-platform.h", root / "include/hw/vmctl-arm-platform.h")
    for target, hook in (("target/arm/kvm.c", "arm-smc.inc"),
                         ("hw/arm/virt-acpi-build.c", "arm-aml.inc")):
        path = root / target
        shutil.copyfile(assets / hook, path.with_name(hook))
        lines = path.read_text().splitlines(keepends=True)
        if hook == "arm-smc.inc":
            insert(lines, "int kvm_arch_init(", "int kvm_arch_init(", '#include "arm-smc.inc"')
            insert(lines, "int kvm_arch_init(", "kvm_async_interrupts_allowed",
                   "    vmctl_install_smc = vmctl_arm_filter;")
            insert(lines, "int kvm_arch_handle_exit(", "switch (run->exit_reason)",
                   "    if (run->exit_reason == KVM_EXIT_HYPERCALL &&\n"
                   "        run->hypercall.nr <= UINT32_MAX && vmctl_has_smc(run->hypercall.nr)) {\n"
                   "        return vmctl_arm_hypercall(cs, run->hypercall.nr);\n    }")
        else:
            # build_dsdt has its return type on the preceding line.
            index = next(i for i, line in enumerate(lines) if line.startswith("build_dsdt("))
            lines.insert(index - 1, '#include "arm-aml.inc"\n')
            insert(lines, "build_dsdt(", "aml_append(dsdt, scope)",
                   "    vmctl_visit_platforms(vmctl_arm_companion, scope);")
        path.write_text("".join(lines))


if __name__ == "__main__":
    prepare(Path(sys.argv[1]))
