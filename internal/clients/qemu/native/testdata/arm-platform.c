/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT */
#include "qemu/osdep.h"
#include "qemu/module.h"
#undef type_init
#define type_init(function)
#include "../vmctl-pci.c"

static int respond(uint64_t handle, uint32_t id, uint64_t *args, uint64_t *results)
{
    results[0] = handle;
    results[1] = args[6];
    return 0;
}

int main(void)
{
    VMCTLPCI first = { .handle = 9, .smc_ids = {0x82000001}, .smc = respond };
    VMCTLPCI second = { .handle = 17, .smc_ids = {0x83000001}, .smc = respond };
    arm_platforms = g_slist_prepend(arm_platforms, &first);
    arm_platforms = g_slist_prepend(arm_platforms, &second);
    uint64_t args[7] = {0}, result[4] = {0};
    args[6] = 37;
    assert(vmctl_dispatch_smc(0x82000001, args, result) == 0 && result[0] == 9);
    assert(vmctl_dispatch_smc(0x83000001, args, result) == 0 && result[0] == 17);
    assert(result[1] == 37 && !vmctl_has_smc(0));
    assert(vmctl_dispatch_smc(0x84000001, args, result) == -ENOENT);
    g_slist_free(arm_platforms);
    return 0;
}
