/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

typedef uint32_t (*dma_fn)(uintptr_t, uint64_t, void *, uint32_t, uint32_t);
typedef void (*notify_fn)(uintptr_t);
typedef uint64_t (*open_fn)(char *, dma_fn, notify_fn, uintptr_t, char *, uint32_t);
static void notify(uintptr_t opaque) { (void)opaque; }
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef uint32_t (*vpd_fn)(uint64_t, uint32_t);
typedef uint32_t (*ready_fn)(uint64_t);
typedef void (*handle_fn)(uint64_t);

static uint32_t dma(uintptr_t opaque, uint64_t address, void *data, uint32_t length, uint32_t write)
{
    (void)opaque; (void)address; (void)data; (void)length; (void)write;
    return 1;
}

#define CHECK(condition) do { if (!(condition)) { \
    fprintf(stderr, "VPD check failed at line %d: %s\n", __LINE__, #condition); \
    result = 1; goto cleanup; } } while (0)
#define LOAD(symbol, type) type symbol = (type)dlsym(library, #symbol); \
    if (!symbol) { fprintf(stderr, "missing %s\n", #symbol); return 1; }

int main(int argc, char **argv)
{
    if (argc != 5) { return 2; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    LOAD(VMDeviceOpenEvents, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceReadPCIVPD, vpd_fn);
    LOAD(VMDeviceReady, ready_fn);
    LOAD(VMDeviceReset, handle_fn);
    LOAD(VMDeviceClose, handle_fn);
    uint64_t handles[3] = {0};
    uint8_t original[128] = {0};
    char message[1024] = {0};
    int result = 0;
    for (unsigned boot = 0; boot < 2; boot++) {
        /* Reopen the same authority namespace to prove durable identity. */
        for (unsigned n = 0; n < 3; n++) {
            unsigned i = (n + 2) % 3;
            handles[i] = VMDeviceOpenEvents(argv[2+i], dma, notify, 0, message, sizeof(message));
            if (!handles[i]) { fprintf(stderr, "%s\n", message); }
            CHECK(handles[i]);
        }
        for (unsigned reset = 0; reset < 2; reset++) {
            unsigned attempt;
            for (attempt = 0; attempt < 30000; attempt++) {
                uint32_t host = VMDeviceReady(handles[0]);
                uint32_t dpu = VMDeviceReady(handles[1]);
                if (host && dpu) { break; }
                CHECK(usleep(1000) == 0);
            }
            CHECK(attempt < 30000);
            uint8_t data[128];
            for (unsigned offset = 0; offset < sizeof(data); offset += 4) {
                uint32_t value = VMDeviceReadPCIVPD(handles[0], offset);
                CHECK(value == VMDeviceReadPCIVPD(handles[1], offset));
                for (unsigned b = 0; b < 4; b++) { data[offset+b] = value >> (b*8); }
            }
            CHECK(VMDeviceReadPCIVPD(handles[2], 0) == UINT32_MAX);
            CHECK(VMDeviceReadPCIVPD(handles[0], 128) == UINT32_MAX);
            if (boot == 0 && reset == 0) { memcpy(original, data, sizeof(data)); }
            CHECK(memcmp(original, data, sizeof(data)) == 0);
            CHECK(data[0] == 0x82);
            unsigned offset = 3 + data[1] + ((unsigned)data[2] << 8);
            CHECK(offset + 3 < sizeof(data) && data[offset] == 0x90);
            unsigned end = offset + 3 + data[offset+1] + ((unsigned)data[offset+2] << 8);
            CHECK(end < sizeof(data) && data[end] == 0x78);
            uint8_t checksum = 0;
            for (unsigned i = 0; i < end; i++) { checksum += data[i]; }
            CHECK(checksum == 0);
            CHECK(VMDeviceRead(handles[2], 0, 0x10, 8) != 0);
            uint8_t serial[32];
            for (unsigned i = 0; i < sizeof(serial); i += 8) {
                uint64_t word = VMDeviceRead(handles[2], 0, 0x38+i, 8);
                for (unsigned b = 0; b < 8; b++) { serial[i+b] = word >> (b*8); }
            }
            unsigned found = 0;
            for (offset += 3; offset < end; offset += 3 + data[offset+2]) {
                CHECK(offset + 3 <= end && offset + 3 + data[offset+2] <= end);
                if (data[offset] == 'S' && data[offset+1] == 'N') {
                    CHECK(data[offset+2] == 26 && memcmp(data+offset+3, serial, 26) == 0);
                    found++;
                }
            }
            CHECK(found == 1 && serial[0] == 'V' && serial[1] == 'M');
            VMDeviceReset(handles[0]);
            VMDeviceReset(handles[1]);
        }
        for (unsigned i = 0; i < 3; i++) { VMDeviceClose(handles[i]); handles[i] = 0; }
    }
    puts("shared mlx5 VPD survived client resets and authority reattachment");
cleanup:
    for (unsigned i = 0; i < 3; i++) { if (handles[i]) { VMDeviceClose(handles[i]); } }
    return result;
}
