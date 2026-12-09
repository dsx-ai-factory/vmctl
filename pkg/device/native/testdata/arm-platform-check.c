/* SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: MIT */
#include <assert.h>
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>

int main(int argc, char **argv)
{
    assert(argc == 4);
    void *lib = dlopen(argv[1], RTLD_NOW);
    assert(lib);
    uint64_t (*open_device)(char *, char *, uint32_t) = dlsym(lib, "VMDeviceOpen");
    void (*close_device)(uint64_t) = dlsym(lib, "VMDeviceClose");
    int (*smc)(uint64_t, uint32_t, uint64_t *, uint64_t *) = dlsym(lib, "VMDeviceArmSMC1");
    uint32_t (*checkpoint)(uint64_t, uint32_t, char *, uint32_t *, char *, uint32_t) =
        dlsym(lib, "VMDeviceCheckpoint");
    assert(open_device && close_device && smc && checkpoint);
    char error[1024] = {0};
    uint64_t handle = open_device(argv[2], error, sizeof(error));
    if (!handle) {
        fprintf(stderr, "%s\n", error);
        return 1;
    }
    uint64_t args[7] = {11, 0, 0, 44, 0, 0, UINT64_MAX}, result[4] = {0};
    assert(smc(handle, 0x82000015, args, result) < 0 && result[0] == 0);
    assert(smc(handle, 0x82000014, args, result) == 0);
    assert(result[0] == 0x82000014 && result[1] == 11 && result[2] == 44 && result[3] == UINT64_MAX);
    assert(checkpoint(handle, 0, NULL, NULL, error, sizeof(error)) == 0);
    assert(smc(handle, 0x82000014, args, result) == 0);
    assert(result[0] == UINT64_MAX && result[1] == 0 && result[2] == 0 && result[3] == 0);
    assert(checkpoint(handle, 4, NULL, NULL, error, sizeof(error)) == 0);
    assert(smc(handle, 0x82000014, args, result) == 0);
    assert(result[0] == 0x82000014 && result[1] == 11 && result[2] == 44 && result[3] == UINT64_MAX);
    close_device(handle);

    handle = open_device(argv[3], error, sizeof(error));
    if (!handle) {
        fprintf(stderr, "%s\n", error);
        return 1;
    }
    assert(smc(handle, 0x82000014, args, result) < 0);
    close_device(handle);
    return 0;
}
