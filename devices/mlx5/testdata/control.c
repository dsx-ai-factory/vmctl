/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>

typedef uint32_t (*dma_fn)(uintptr_t, uint64_t, void *, uint32_t, uint32_t);
typedef void (*notify_fn)(uintptr_t);
typedef uint64_t (*open_fn)(char *, dma_fn, notify_fn, uintptr_t, char *, uint32_t);
static void notify(uintptr_t opaque) { (void)opaque; }
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef void (*write_fn)(uint64_t, uint32_t, uint64_t, uint64_t, uint32_t);
typedef void (*handle_fn)(uint64_t);

static uint32_t dma(uintptr_t opaque, uint64_t address, void *data, uint32_t length, uint32_t write)
{
    (void)opaque; (void)address; (void)data; (void)length; (void)write;
    return 1; /* Control operations must not touch the firmware DMA path. */
}

#define LOAD(symbol, type) type symbol = (type)dlsym(library, #symbol); \
    if (!symbol) { fprintf(stderr, "missing %s\n", #symbol); return 1; }

int main(int argc, char **argv)
{
    if (argc != 5) { return 2; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    LOAD(VMDeviceOpenEvents, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceWrite, write_fn);
    LOAD(VMDeviceReset, handle_fn);
    LOAD(VMDeviceClose, handle_fn);
    char message[1024] = {0};
    uint64_t handles[3] = {0};
    for (unsigned i = 0; i < 3; i++) {
        unsigned region = i < 2 ? 1 : 0;
        uint64_t role = i + 1;
        uint64_t handle = VMDeviceOpenEvents(argv[2+i], dma, notify, 0, message, sizeof(message));
        if (!handle) { fprintf(stderr, "%s\n", message); return 3; }
        handles[i] = handle;
        if (i == 2) {
            if (VMDeviceRead(handle, 0, 0, 8) != UINT64_C(0x3347464335584c4d)) { return 9; }
            VMDeviceWrite(handle, 0, 0x18, 1, 8);
            continue;
        }
        if (VMDeviceRead(handle, region, 0, 8) != UINT64_C(0x000000014d4c5835) ||
            VMDeviceRead(handle, region, 0x28, 8) != role) { return 4; }
        VMDeviceWrite(handle, region, 0x28, 2, 8);
        if (VMDeviceRead(handle, region, 0x28, 8) != role) { return 5; }
        if (i < 2) {
            if (VMDeviceRead(handle, 0, 4, 4) != 0x500) { return 6; }
            VMDeviceWrite(handle, region, 0x10, 1, 8);
            if (VMDeviceRead(handle, region, 8, 8) != 3) { return 7; }
        }
    }
    /* All three instances coexist in one library, with separate registers. */
    VMDeviceReset(handles[0]);
    if (VMDeviceRead(handles[0], 1, 8, 8) != 0 ||
        VMDeviceRead(handles[1], 1, 8, 8) != 3) { return 8; }
    for (unsigned i = 0; i < 3; i++) {
        VMDeviceReset(handles[i]);
        VMDeviceClose(handles[i]);
    }
    puts("three simultaneous control attachments passed through native ABI");
    return 0;
}
