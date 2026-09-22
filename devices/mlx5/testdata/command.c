/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>

typedef uint32_t (*dma_fn)(uintptr_t, uint64_t, void *, uint32_t, uint32_t);
typedef void (*notify_fn)(uintptr_t);
typedef uint64_t (*open_fn)(char *, dma_fn, notify_fn, uintptr_t, char *, uint32_t);
static void notify(uintptr_t opaque) { (void)opaque; }
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef void (*write_fn)(uint64_t, uint32_t, uint64_t, uint64_t, uint32_t);
typedef void (*handle_fn)(uint64_t);

static unsigned char memory[65536];
static __thread int dispatching;
static unsigned writes;

static uint32_t dma(uintptr_t opaque, uint64_t address, void *buffer, uint32_t length, uint32_t write)
{
    if (!dispatching || opaque != (uintptr_t)memory) { return 2; }
    if (address > sizeof(memory) || length > sizeof(memory) - address) { return 1; }
    if (write) { memcpy(memory + address, buffer, length); writes++; }
    else { memcpy(buffer, memory + address, length); }
    return 0;
}

static void prepare(uint16_t opcode, unsigned out_size)
{
    unsigned char *entry = memory + 0x1000;
    memset(entry, 0, 64);
    entry[0] = 7;
    entry[7] = 16;
    entry[16] = opcode >> 8;
    entry[17] = opcode & 255;
    entry[59] = out_size;
    entry[60] = 0x42;
    entry[63] = 1;
    if (out_size > 16) {
        entry[54] = 0x80; /* output mailbox DMA address 0x8000 */
        memset(memory + 0x8000, 0, 576);
        memory[0x823d] = 0x42;
    }
    unsigned char checksum = 0xff;
    for (unsigned i = 0; i < 64; i++) { checksum ^= entry[i]; }
    entry[61] = checksum;
}

#define LOAD(symbol, type) type symbol = (type)dlsym(library, #symbol); \
    if (!symbol) { fprintf(stderr, "missing %s\n", #symbol); return 1; }

int main(int argc, char **argv)
{
    if (argc != 3) { return 2; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    LOAD(VMDeviceOpenEvents, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceWrite, write_fn);
    LOAD(VMDeviceReset, handle_fn);
    LOAD(VMDeviceClose, handle_fn);
    char message[1024] = {0};
    uint64_t handle = VMDeviceOpenEvents(argv[2], dma, notify, (uintptr_t)memory, message, sizeof(message));
    if (!handle) { fprintf(stderr, "%s\n", message); return 3; }
    dispatching = 1;
    if (VMDeviceRead(handle, 0, 4, 4) != 0x500 ||
        VMDeviceRead(handle, 0, 0x14, 4) != 0x56000000) { return 4; }
    VMDeviceWrite(handle, 0, 0x10, 0, 4);
    VMDeviceWrite(handle, 0, 0x14, 0x00100000, 4);
    prepare(0x104, 12); /* Linux enable_hca_out is 0x60 bits. */
    VMDeviceWrite(handle, 0, 0x18, 0x01000000, 4);
    if (memory[0x103f] != 0 || memory[0x1020] != 0 || writes != 2) { return 5; }
    prepare(0x10a, 112);
    VMDeviceWrite(handle, 0, 0x18, 0x01000000, 4);
    if (memory[0x103f] != 0 || memory[0x1020] != 0 || memory[0x805f] != 2) { return 6; }
    prepare(0xffff, 16); /* unknown commands must fail explicitly */
    VMDeviceWrite(handle, 0, 0x18, 0x01000000, 4);
    if (memory[0x103f] != 0 || memory[0x1020] != 2) { return 7; }
    VMDeviceReset(handle);
    if (VMDeviceRead(handle, 0, 0x14, 4) != 0x56000000) { return 8; }
    dispatching = 0;
    VMDeviceClose(handle);
    puts("mlx5 initialization and polling commands passed through native DMA");
    return 0;
}
