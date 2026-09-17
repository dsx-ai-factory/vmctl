/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>

#define LOAD(name, type) type name = (type)dlsym(library, #name); \
    if (!name) { fprintf(stderr, "missing %s: %s\n", #name, dlerror()); return 1; }
typedef uint32_t (*abi_fn)(void);
typedef uint64_t (*open_fn)(char *, char *, uint32_t);
typedef uint64_t (*read_fn)(uint64_t, uint64_t, uint32_t);
typedef void (*write_fn)(uint64_t, uint64_t, uint64_t, uint32_t);
typedef void (*handle_fn)(uint64_t);
typedef uint32_t (*irq_fn)(uint64_t);

int main(int argc, char **argv)
{
    if (argc != 3) { return 2; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "load: %s\n", dlerror()); return 1; }
    LOAD(VMDeviceABI, abi_fn);
    LOAD(VMDeviceOpen, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceWrite, write_fn);
    LOAD(VMDeviceReset, handle_fn);
    LOAD(VMDeviceIRQ, irq_fn);
    LOAD(VMDeviceClose, handle_fn);
    if (VMDeviceABI() != 1) { return 3; }
    char error[1024] = {0};
    uint64_t first = VMDeviceOpen(argv[2], error, sizeof(error));
    if (!first) { fprintf(stderr, "open: %s\n", error); return 1; }
    uint64_t second = VMDeviceOpen(argv[2], error, sizeof(error));
    if (!second) { fprintf(stderr, "open second: %s\n", error); return 1; }
    VMDeviceWrite(first, 0, UINT64_C(0x123456789abcdef0), 8);
    if (VMDeviceRead(first, 0, 8) != UINT64_C(0x123456789abcdef0) || !VMDeviceIRQ(first)) { return 4; }
    if (VMDeviceRead(second, 0, 8) != 0 || VMDeviceIRQ(second)) { return 5; }
    VMDeviceReset(first);
    if (VMDeviceRead(first, 0, 8) != 0 || VMDeviceIRQ(first)) { return 6; }
    VMDeviceClose(first);
    VMDeviceClose(second);
    /* Go shared libraries remain resident until process exit, as in QEMU. */
    puts("native ABI callbacks passed");
    return 0;
}
