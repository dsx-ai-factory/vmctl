/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include "qemu/osdep.h"
#include "qemu/module.h"
#undef type_init
#define type_init(function)
#include "../vmctl-pci.c"

void qemu_bh_schedule(QEMUBH *bh) { abort(); }
void qemu_bh_cancel(QEMUBH *bh) { abort(); }
int msix_enabled(PCIDevice *dev) { return 0; }

static bool ready_value, fail_vf;
static uint16_t capacity_value, active_vfs;
static unsigned capacity_calls, resets;
static VMCTLPCI *active;
Object *object_dynamic_cast_assert(Object *obj, const char *name,
                                  const char *file, int line, const char *func)
{
    return obj;
}
uint32_t pci_default_read_config(PCIDevice *dev, uint32_t address, int length)
{
    uint32_t value = 0;
    for (unsigned i = 0; i < length; i++) {
        value |= (uint32_t)dev->config[address + i] << (8 * i);
    }
    return value;
}
uint16_t pcie_sriov_num_vfs(PCIDevice *dev) { return active_vfs; }
void pci_default_write_config(PCIDevice *dev, uint32_t address,
                              uint32_t value, int length)
{
    for (unsigned i = 0; i < length; i++) {
        dev->config[address + i] = value >> (8 * i);
    }
    const unsigned control = 0x100 + PCI_SRIOV_CTRL;
    if (address <= control && address + length > control) {
        if (pci_get_word(dev->config + control) & PCI_SRIOV_CTRL_VFE) {
            active_vfs = pci_get_word(dev->config + 0x100 + PCI_SRIOV_NUM_VF);
            if (fail_vf && active_vfs) { active_vfs--; }
        } else {
            active_vfs = 0;
        }
    }
}
void pcie_sriov_pf_reset(PCIDevice *dev)
{
    active_vfs = 0;
    pci_set_word(dev->config + 0x100 + PCI_SRIOV_CTRL, 0);
    pci_set_word(dev->config + 0x100 + PCI_SRIOV_NUM_VF, 0);
}
void msix_reset(PCIDevice *dev) { }
void pci_set_irq(PCIDevice *dev, int level) { abort(); }
static void reset_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == active);
    assert(active_vfs == 0 && !active->enumeration_ready);
    ready_value = false;
    resets++;
}
static uint32_t ready_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == NULL);
    return ready_value;
}
static uint16_t capacity_model(uint64_t handle)
{
    assert(handle == 1 && vmctl_dma_owner == NULL);
    capacity_calls++;
    return capacity_value;
}
int main(void)
{
    VMCTLPCI device = {0}, previous = {0};
    uint8_t config[PCIE_CONFIG_SPACE_SIZE] = {0};
    device.parent_obj.config = config;
    device.handle = 1;
    device.sriov_vfs = 4;
    device.no_intx = true;
    device.reset = reset_model;
    active = &device;
    device.deferred_ready = device.dynamic_vfs = true;
    device.ready = ready_model;
    device.vf_capacity = capacity_model;
    vmctl_dma_owner = &previous;
    pci_set_long(config, 0x123411f0);
    assert(vmctl_read_config(&device.parent_obj, 0, 4) == 0xffff0001U);
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_NUM_VF, 2, 2);
    assert(pci_get_word(config + 0x100 + PCI_SRIOV_NUM_VF) == 0);
    assert(capacity_calls == 0 && vmctl_dma_owner == &previous);
    ready_value = true;
    capacity_value = 2;
    assert(vmctl_read_config(&device.parent_obj, 0, 4) == 0x123411f0);
    assert(capacity_calls == 1 && vmctl_dma_owner == &previous);
    capacity_value = 4;
    ready_value = false;
    assert(vmctl_read_config(&device.parent_obj, 0x100 + PCI_SRIOV_TOTAL_VF, 2) == 2);
    assert(capacity_calls == 1); /* Cannot change live enumeration. */
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_NUM_VF, 3, 2);
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_CTRL, PCI_SRIOV_CTRL_VFE, 2);
    assert(active_vfs == 0 && !(config[0x100 + PCI_SRIOV_CTRL] & PCI_SRIOV_CTRL_VFE));
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_NUM_VF, 2, 2);
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_CTRL, PCI_SRIOV_CTRL_VFE, 2);
    assert(active_vfs == 2);
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_NUM_VF, 1, 2);
    assert(pci_get_word(config + 0x100 + PCI_SRIOV_NUM_VF) == 2);
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_CTRL, 0, 2);
    assert(active_vfs == 0);
    fail_vf = true;
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_CTRL, PCI_SRIOV_CTRL_VFE, 2);
    assert(active_vfs == 0 && !(config[0x100 + PCI_SRIOV_CTRL] & PCI_SRIOV_CTRL_VFE));
    fail_vf = false;
    vmctl_write_config(&device.parent_obj, 0x100 + PCI_SRIOV_CTRL, PCI_SRIOV_CTRL_VFE, 2);
    assert(active_vfs == 2);
    vmctl_reset((DeviceState *)&device);
    assert(resets == 1 && active_vfs == 0 && vmctl_dma_owner == &previous);
    assert(vmctl_read_config(&device.parent_obj, 0, 4) == 0xffff0001U);
    ready_value = true;
    capacity_value = 255;
    assert(vmctl_read_config(&device.parent_obj, 0x100 + PCI_SRIOV_TOTAL_VF, 2) == 4);
    assert(capacity_calls == 2 && vmctl_dma_owner == &previous);
    return 0;
}
