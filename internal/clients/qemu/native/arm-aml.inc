/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 */
#include "hw/vmctl-arm-platform.h"

typedef struct {
    Aml *container;
    Aml *platform_bus;
} VMCTLArmScopes;

static void vmctl_arm_companion(void *context, const char *name, const char *hid,
                                uint32_t base, uint32_t length, uint32_t count,
                                bool platform_bus)
{
    VMCTLArmScopes *scopes = context;
    Aml **container = platform_bus ? &scopes->platform_bus : &scopes->container;
    if (!*container) {
        if (platform_bus) {
            /* An address-only parent leaves its children on the platform bus. */
            *container = aml_device("VMPB");
            aml_append(*container, aml_name_decl("_ADR", aml_int(0)));
        } else {
            *container = aml_device("VMCT");
            aml_append(*container, aml_name_decl("_HID", aml_string("ACPI0004")));
        }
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
    VMCTLArmScopes scopes = {0};
    vmctl_visit_platforms(vmctl_arm_companion, &scopes);
    if (scopes.container) {
        aml_append(scope, scopes.container);
    }
    if (scopes.platform_bus) {
        aml_append(scope, scopes.platform_bus);
    }
}
