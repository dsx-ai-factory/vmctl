/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 * Included in the Arm KVM translation unit.
 */
#include "hw/vmctl-arm-platform.h"

static int vmctl_arm_filter(uint32_t id)
{
    struct kvm_smccc_filter filter = {
        .base = id, .nr_functions = 1, .action = KVM_SMCCC_FILTER_FWD_TO_USER,
    };
    struct kvm_device_attr attr = {
        .group = KVM_ARM_VM_SMCCC_CTRL, .attr = KVM_ARM_VM_SMCCC_FILTER,
        .addr = (uintptr_t)&filter,
    };
    return kvm_vm_ioctl(kvm_state, KVM_SET_DEVICE_ATTR, &attr);
}

static int vmctl_arm_hypercall(CPUState *cpu, uint32_t id)
{
    uint64_t args[7], results[4] = {0};
    uint64_t reg = KVM_REG_ARM64 | KVM_REG_SIZE_U64 | KVM_REG_ARM_CORE |
                   KVM_REG_ARM_CORE_REG(regs.regs[0]);
    /* KVM core-register IDs count 32-bit words. */
    for (unsigned i = 0; i < ARRAY_SIZE(args); i++) {
        int rc = kvm_get_one_reg(cpu, reg + 2 * (i + 1), &args[i]);
        if (rc < 0) {
            return rc;
        }
    }
    bql_lock();
    int rc = vmctl_dispatch_smc(id, args, results);
    bql_unlock();
    if (rc < 0) {
        return rc;
    }
    for (unsigned i = 0; i < ARRAY_SIZE(results); i++) {
        rc = kvm_set_one_reg(cpu, reg + 2 * i, &results[i]);
        if (rc < 0) {
            return rc;
        }
    }
    return 0;
}
