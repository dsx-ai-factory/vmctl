/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>
#include <unistd.h>

typedef uint64_t (*open_fn)(char *, char *, uint32_t);
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef void (*close_fn)(uint64_t);

int main(int argc, char **argv)
{
    if (argc != 5) { return 2; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    open_fn open_device = (open_fn)dlsym(library, "VMDeviceOpen");
    read_fn read_device = (read_fn)dlsym(library, "VMDeviceRead");
    close_fn close_device = (close_fn)dlsym(library, "VMDeviceClose");
    if (!open_device || !read_device || !close_device) { return 3; }
    /* Same identity on two ports, then an independent identity. */
    for (int i = 0; i < 3; i++) {
        char error[1024] = {0};
        uint64_t handle = open_device(argv[i + 2], error, sizeof(error));
        if (!handle) { fprintf(stderr, "%s\n", error); return 4; }
        uint64_t value = 0;
        for (int attempt = 0; attempt < 1000; attempt++) {
            value = read_device(handle, 0, 0, 8);
            if (value) { break; }
            usleep(10000);
        }
        close_device(handle);
        uint64_t expected = i == 1 ? 2 : 1;
        if (value != expected) {
            fprintf(stderr, "instance %d: got %lu expected %lu\n", i,
                    (unsigned long)value, (unsigned long)expected);
            return 5;
        }
    }
    puts("device filesystem ABI persistence passed");
    return 0;
}
