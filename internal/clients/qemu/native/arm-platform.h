/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT
 * Internal interface between the common PCI frontend and Arm target code.
 */
#ifndef VMCTL_ARM_PLATFORM_H
#define VMCTL_ARM_PLATFORM_H

typedef void (*VMCTLPlatformVisitor)(void *, const char *, const char *,
                                     uint32_t, uint32_t, uint32_t, bool);
void vmctl_visit_platforms(VMCTLPlatformVisitor visit, void *context);
extern int (*vmctl_install_smc)(uint32_t);
bool vmctl_has_smc(uint32_t id);
int vmctl_dispatch_smc(uint32_t id, uint64_t args[7], uint64_t results[4]);

#endif
