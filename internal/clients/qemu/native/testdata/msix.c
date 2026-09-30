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

QEMUBH *qemu_bh_new_full(QEMUBHFunc *cb, void *opaque, const char *name,
                         MemReentrancyGuard *guard) { abort(); }
MemTxResult address_space_rw(AddressSpace *as, hwaddr addr, MemTxAttrs attrs,
                             void *buf, hwaddr len, bool is_write) { abort(); }
void warn_report(const char *fmt, ...) { abort(); }


static VMCTLPCI *active;
static unsigned intx_calls, reset_calls, msix_resets, polls;
static uint64_t pending_bits, delivered;
static uint64_t high_delivered[3];
struct QEMUBH { bool scheduled; bool deleted; };
static unsigned events, failures, closes;
static bool continue_event, fail_event;
void qemu_bh_schedule(QEMUBH *bh) { assert(!bh->deleted); bh->scheduled = true; }
void qemu_bh_cancel(QEMUBH *bh) { bh->scheduled = false; }
void qemu_bh_delete(QEMUBH *bh) { assert(closes == 1); bh->deleted = true; }
void error_report(const char *format, ...) { failures++; }
uint16_t pcie_sriov_num_vfs(PCIDevice *dev) { return 0; }
void pci_default_write_config(PCIDevice *dev, uint32_t address,
                              uint32_t value, int length)
{
    for (unsigned i = 0; i < length; i++) {
        dev->config[address + i] = value >> (8 * i);
    }
}
static uint32_t event_model(uint64_t handle, char *message, uint32_t capacity)
{
    assert(handle == 1 && vmctl_dma_owner == active);
    events++;
    if (continue_event) {
        continue_event = false;
        vmctl_notify((uintptr_t)active);
    }
    if (fail_event) {
        snprintf(message, capacity, "terminal event error");
        return 1;
    }
    return 0;
}
static void close_model(uint64_t handle)
{
    assert(handle == 1 && !active->event_bh->deleted);
    closes++;
}
static void dispatch(VMCTLPCI *s)
{
    if (s->event_bh->scheduled) {
        s->event_bh->scheduled = false;
        vmctl_handle_events(s);
    }
}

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
    assert(vector < 228);
    if (vector < 64) delivered |= UINT64_C(1) << vector;
    else high_delivered[vector / 64 - 1] |= UINT64_C(1) << (vector % 64);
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

static uint64_t pending_word_model(uint64_t handle, uint32_t word)
{
    assert(handle == 1 && word < 4);
    return UINT64_MAX;
}

int main(void)
{
    /* Table and pending bits must fit disjointly in the advertised VF BAR. */
    const unsigned vectors[] = {1, 64, 128, 129, 228, 256, 2048};
    for (unsigned i = 0; i < ARRAY_SIZE(vectors); i++) {
        uint64_t pba = vmctl_vf_msix_pba_offset(vectors[i]);
        uint64_t size = vmctl_vf_msix_bar_size(vectors[i]);
        assert(pba >= vectors[i] * PCI_MSIX_ENTRY_SIZE);
        assert((pba & 7) == 0);
        assert(pba + ((vectors[i] + 63) / 64) * 8 <= size);
        assert(size >= 4096 && (size & (size - 1)) == 0);
    }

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

    device.msix_vectors = 228;
    device.msix_pending_word = pending_word_model;
    vmctl_update_irq(&device);
    assert(high_delivered[0] == UINT64_MAX && high_delivered[1] == UINT64_MAX);
    assert(high_delivered[2] == ((UINT64_C(1) << 36) - 1));

    device.msix_vectors = 0;
    device.msix_initialized = false;
    vmctl_update_irq(&device);
    assert(intx_calls == 0); /* Polling-only device. */
    device.no_intx = false;
    config[PCI_INTERRUPT_PIN] = 1;
    vmctl_update_irq(&device);
    vmctl_reset((DeviceState *)&device);
    assert(intx_calls == 2 && reset_calls == 2 && msix_resets == 1);
    /* Worker notification only schedules; dispatch owns DMA and interrupts. */
    QEMUBH bh = {0};
    device.event_bh = &bh;
    device.events = true;
    device.handle_events = event_model;
    device.close = close_model;
    device.msix_vectors = 2;
    device.msix_initialized = true;
    device.no_intx = true;
    device.enumeration_ready = true;
    vmctl_dma_owner = &previous;
    delivered = 0;
    pending_bits = 1;
    continue_event = true;
    vmctl_notify((uintptr_t)&device);
    vmctl_notify((uintptr_t)&device);
    assert(events == 0 && delivered == 0 && vmctl_dma_owner == &previous);
    dispatch(&device);
    assert(events == 1 && delivered == 1 && vmctl_dma_owner == &previous);
    dispatch(&device);
    assert(events == 2 && !bh.scheduled); /* Continuation, then idle. */
    for (unsigned i = 0; i < 100; i++) dispatch(&device);
    assert(events == 2);

    pci_set_word(config + device.parent_obj.msix_cap + PCI_MSIX_FLAGS, 0);
    pending_bits = 2;
    delivered = 0;
    vmctl_notify((uintptr_t)&device);
    dispatch(&device);
    assert(pending_bits == 2 && delivered == 0);
    /* Enabling MSI-X releases a completion even with no new queue work. */
    vmctl_write_config(&device.parent_obj,
        device.parent_obj.msix_cap + PCI_MSIX_FLAGS, PCI_MSIX_FLAGS_ENABLE, 2);
    assert(bh.scheduled);
    dispatch(&device);
    assert(pending_bits == 0 && delivered == 2 && vmctl_dma_owner == &previous);

    vmctl_notify((uintptr_t)&device);
    vmctl_reset((DeviceState *)&device);
    assert(!bh.scheduled && vmctl_dma_owner == &previous);
    fail_event = continue_event = true;
    vmctl_notify((uintptr_t)&device);
    dispatch(&device);
    assert(failures == 1 && device.events_failed && !bh.scheduled);
    vmctl_notify((uintptr_t)&device);
    dispatch(&device);
    assert(failures == 1);
    vmctl_close_model(&device);
    assert(closes == 1 && device.handle == 0 && !device.event_bh && bh.deleted);
    return 0;
}
