/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */
#include "hw/vmctl-arm-platform.h"

static void vmctl_arm_companion(void *scope, const char *name, const char *hid,
                                uint32_t base, uint32_t length, uint32_t count)
{
    Aml *companion = aml_device("%s", name);
    Aml *resources = aml_resource_template();
    uint32_t size = length / count;
    aml_append(companion, aml_name_decl("_HID", aml_string("%s", hid)));
    aml_append(companion, aml_name_decl("_UID", aml_int(base)));
    for (unsigned i = 0; i < count; i++) {
        aml_append(resources, aml_memory32_fixed(base + size * i, size, AML_READ_WRITE));
    }
    aml_append(companion, aml_name_decl("_CRS", resources));
    aml_append(scope, companion);
}
