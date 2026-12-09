/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */
#include "hw/vmctl-arm-platform.h"

static void vmctl_arm_companion(void *context, const char *name, const char *hid,
                                uint32_t base, uint32_t length, uint32_t count)
{
    Aml **container = context;
    if (!*container) {
        /* Keep names supplied by devices out of the board's namespace. */
        *container = aml_device("VMCT");
        aml_append(*container, aml_name_decl("_HID", aml_string("ACPI0004")));
    }
    Aml *companion = aml_device("%s", name);
    Aml *resources = aml_resource_template();
    uint32_t size = length / count;
    aml_append(companion, aml_name_decl("_HID", aml_string("%s", hid)));
    aml_append(companion, aml_name_decl("_UID", aml_int(base)));
    for (unsigned i = 0; i < count; i++) {
        aml_append(resources, aml_memory32_fixed(base + size * i, size, AML_READ_WRITE));
    }
    aml_append(companion, aml_name_decl("_CRS", resources));
    aml_append(*container, companion);
}

static void vmctl_arm_companions(Aml *scope)
{
    Aml *container = NULL;
    vmctl_visit_platforms(vmctl_arm_companion, &container);
    if (container) {
        aml_append(scope, container);
    }
}
