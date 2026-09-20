/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
/* Exercise the actual frontend callbacks without launching a hypervisor. */
#include "qemu/osdep.h"
#include "qemu/module.h"
#undef type_init
#define type_init(function)
#include "../vmctl-pci.c"

static VMCTLPCI *active;
static unsigned intx_calls, reset_calls, msix_resets, polls;
static uint64_t pending_bits, delivered;

Object *object_dynamic_cast_assert(Object *obj, const char *name,
                                  const char *file, int line, const char *func)
{
    return obj;
}

void pci_set_irq(PCIDevice *dev, int level)
{
    assert(dev->config[PCI_INTERRUPT_PIN] >= 1);
    assert(dev->config[PCI_INTERRUPT_PIN] <= 4);
    intx_calls++;
}

int msix_enabled(PCIDevice *dev)
{
    return pci_get_word(dev->config + dev->msix_cap + PCI_MSIX_FLAGS) & PCI_MSIX_FLAGS_ENABLE;
}

void pcie_sriov_pf_reset(PCIDevice *dev) { abort(); }

void msix_reset(PCIDevice *dev) { msix_resets++; }
void msix_notify(PCIDevice *dev, unsigned vector)
{
    assert(vector < 64);
    delivered |= UINT64_C(1) << vector;
}

static void reset_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == active);
    pending_bits = 0;
    reset_calls++;
}

static uint32_t irq_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == active);
    return 1;
}

static uint64_t pending_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == active);
    polls++;
    uint64_t value = pending_bits;
    pending_bits = 0;
    return value;
}

int main(void)
{
    VMCTLPCI device = {0}, previous = {0};
    uint8_t config[PCI_CONFIG_SPACE_SIZE] = {0};
    device.parent_obj.config = config;
    device.parent_obj.msix_cap = 0x40;
    device.handle = 1;
    device.reset = reset_model;
    device.irq = irq_model;
    device.msix_pending = pending_model;
    device.no_intx = true;
    device.msix_vectors = 64;
    device.msix_initialized = true;
    active = &device;
    vmctl_dma_owner = &previous;
    vmctl_reset((DeviceState *)&device);
    assert(vmctl_dma_owner == &previous);
    assert(reset_calls == 1 && msix_resets == 1 && intx_calls == 0);

    vmctl_dma_owner = &device;
    pending_bits = UINT64_C(1) << 63 | 5;
    vmctl_update_irq(&device);
    assert(polls == 0 && pending_bits != 0); /* Disabled: do not consume. */
    pci_set_word(config + device.parent_obj.msix_cap + PCI_MSIX_FLAGS,
                 PCI_MSIX_FLAGS_ENABLE);
    vmctl_update_irq(&device);
    assert(polls == 1 && delivered == (UINT64_C(1) << 63 | 5));
    assert(pending_bits == 0 && intx_calls == 0);
    delivered = 0;
    device.msix_vectors = 2;
    pending_bits = UINT64_MAX;
    vmctl_update_irq(&device);
    assert(delivered == 3); /* Never dispatch undeclared vectors. */

    device.msix_vectors = 0;
    device.msix_initialized = false;
    vmctl_update_irq(&device);
    assert(intx_calls == 0); /* Polling-only device. */
    device.no_intx = false;
    config[PCI_INTERRUPT_PIN] = 1;
    vmctl_update_irq(&device);
    vmctl_reset((DeviceState *)&device);
    assert(intx_calls == 2 && reset_calls == 2 && msix_resets == 1);
    return 0;
}
