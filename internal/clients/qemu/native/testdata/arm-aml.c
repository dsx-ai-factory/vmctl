/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT */
#include "qemu/osdep.h"
#include "hw/acpi/aml-build.h"
#include "../arm-aml.inc"

static bool has_platform;

void vmctl_visit_platforms(VMCTLPlatformVisitor visit, void *context)
{
    if (has_platform) {
        visit(context, "COM0", "VMCT0001", 0xb000000, 0x1000, 1, false);
        visit(context, "BFCT", "MLNXBF04", 0xb004000, 0x1000, 1, true);
    }
}

int main(void)
{
    init_aml_allocator();
    Aml *uart = aml_device("COM0");
    Aml *scope = aml_scope("\\_SB");
    aml_append(scope, uart);

    unsigned board_size = scope->buf->len;
    vmctl_arm_companions(scope);
    assert(scope->buf->len == board_size);

    has_platform = true;
    vmctl_arm_companions(scope);

    Aml *expected = aml_scope("\\_SB");
    aml_append(expected, uart);
    Aml *container = aml_device("VMCT");
    aml_append(container, aml_name_decl("_HID", aml_string("ACPI0004")));
    Aml *companion = aml_device("COM0");
    aml_append(companion, aml_name_decl("_HID", aml_string("VMCT0001")));
    aml_append(companion, aml_name_decl("_UID", aml_int(0xb000000)));
    Aml *resources = aml_resource_template();
    aml_append(resources, aml_memory32_fixed(0xb000000, 0x1000, AML_READ_WRITE));
    aml_append(companion, aml_name_decl("_CRS", resources));
    aml_append(container, companion);
    aml_append(expected, container);

    Aml *platform_bus = aml_device("VMPB");
    aml_append(platform_bus, aml_name_decl("_ADR", aml_int(0)));
    Aml *boot = aml_device("BFCT");
    aml_append(boot, aml_name_decl("_HID", aml_string("MLNXBF04")));
    aml_append(boot, aml_name_decl("_UID", aml_int(0xb004000)));
    Aml *boot_resources = aml_resource_template();
    aml_append(boot_resources, aml_memory32_fixed(0xb004000, 0x1000, AML_READ_WRITE));
    aml_append(boot, aml_name_decl("_CRS", boot_resources));
    aml_append(platform_bus, boot);
    aml_append(expected, platform_bus);

    assert(scope->buf->len == expected->buf->len);
    assert(memcmp(scope->buf->data, expected->buf->data, scope->buf->len) == 0);
    free_aml_allocator();
    return 0;
}
