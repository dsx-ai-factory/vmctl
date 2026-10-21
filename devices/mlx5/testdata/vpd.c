/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <errno.h>
#include <time.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

typedef uint32_t (*dma_fn)(uintptr_t, uint64_t, void *, uint32_t, uint32_t);
typedef void (*notify_fn)(uintptr_t);
typedef uint64_t (*open_fn)(char *, dma_fn, notify_fn, uintptr_t, char *, uint32_t);
static void notify(uintptr_t opaque) { (void)opaque; }
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef void (*write_fn)(uint64_t, uint32_t, uint64_t, uint64_t, uint32_t);
typedef uint64_t (*rom_fn)(uint64_t, uint64_t, uint32_t);
typedef uint32_t (*vpd_fn)(uint64_t, uint32_t);
typedef uint32_t (*ready_fn)(uint64_t);
typedef uint16_t (*capacity_fn)(uint64_t);
typedef void (*handle_fn)(uint64_t);

static unsigned char command_memory[65536];
static uint32_t dma(uintptr_t opaque, uint64_t address, void *data, uint32_t length, uint32_t write)
{
    (void)opaque;
    if (address > sizeof(command_memory) || length > sizeof(command_memory) - address) { return 1; }
    if (write) { memcpy(command_memory + address, data, length); }
    else { memcpy(data, command_memory + address, length); }
    return 0;
}

/* Query the production model's NIC system-image GUID through native command
 * DMA. Independent eswitches must not claim the same hardware identity: Linux
 * otherwise delivers one PF's bridge attributes to the other PF's empty FDB. */
static uint64_t switch_guid(uint64_t handle, write_fn write)
{
    const uint16_t opcodes[] = {0x104, 0x10b, 0x102, 0x754};
    write(handle, 0, 0x10, 0, 4);
    write(handle, 0, 0x14, 0x00100000, 4);
    for (unsigned n = 0; n < sizeof(opcodes)/sizeof(opcodes[0]); n++) {
        uint16_t opcode = opcodes[n];
        unsigned out_size = opcode == 0x104 ? 12 : opcode == 0x754 ? 272 : 16;
        memset(command_memory, 0, sizeof(command_memory));
        unsigned char *entry = command_memory + 0x1000;
        entry[0] = 7;
        entry[7] = opcode == 0x102 ? 32 : 16;
        entry[16] = opcode >> 8;
        entry[17] = opcode & 255;
        if (opcode == 0x104) { entry[24] = 0x80; } /* Embedded-CPU HCA. */
        if (opcode == 0x10b) { entry[27] = 1; }
        if (opcode == 0x102) {
            entry[14] = 0x40;
            command_memory[0x423d] = 0x42;
        }
        if (out_size > 16) {
            entry[54] = 0x80;
            command_memory[0x823d] = 0x42;
        }
        entry[58] = out_size >> 8;
        entry[59] = out_size & 255;
        entry[60] = 0x42;
        entry[63] = 1;
        unsigned char checksum = 0xff;
        for (unsigned b = 0; b < 64; b++) { checksum ^= entry[b]; }
        entry[61] = checksum;
        write(handle, 0, 0x18, 0x01000000, 4);
        if (entry[63] != 0 || entry[32] != 0) {
            fprintf(stderr, "switch GUID command %#x failed: ownership=%u status=%u\n", opcode, entry[63], entry[32]);
            return 0;
        }
    }
    uint64_t guid = 0;
    for (unsigned b = 0; b < 8; b++) { guid = (guid << 8) | command_memory[0x8028+b]; }
    return guid;
}

/* Go runtime signals can interrupt the native probe's readiness wait. */
static int wait_tick(void)
{
    struct timespec remaining = { .tv_sec = 0, .tv_nsec = 1000000 };
    while (nanosleep(&remaining, &remaining) != 0) {
        if (errno != EINTR) { return -1; }
    }
    return 0;
}

#define CHECK(condition) do { if (!(condition)) { \
    fprintf(stderr, "VPD check failed at line %d: %s\n", __LINE__, #condition); \
    result = 1; goto cleanup; } } while (0)
#define LOAD(symbol, type) type symbol = (type)dlsym(library, #symbol); \
    if (!symbol) { fprintf(stderr, "missing %s\n", #symbol); return 1; }

int main(int argc, char **argv)
{
    if (argc != 6 && argc != 7) { return 2; }
    unsigned count = (unsigned)argc - 4;
    unsigned rom_bytes = (unsigned)strtoul(argv[2], NULL, 10);
    unsigned expected_vfs = (unsigned)strtoul(argv[3], NULL, 10);
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 1; }
    LOAD(VMDeviceOpenEvents, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceWrite, write_fn);
    LOAD(VMDeviceReadPCIVPD, vpd_fn);
    LOAD(VMDeviceReadPCIROM, rom_fn);
    LOAD(VMDeviceReady, ready_fn);
    LOAD(VMDeviceVFCapacity, capacity_fn);
    LOAD(VMDeviceReset, handle_fn);
    LOAD(VMDeviceClose, handle_fn);
    uint64_t handles[3] = {0};
    uint8_t original[128] = {0};
    uint64_t original_guids[2] = {0};
    char message[1024] = {0};
    int result = 0;
    for (unsigned boot = 0; boot < 2; boot++) {
        /* Reopen the same authority namespace to prove durable identity. */
        for (unsigned n = 0; n < count; n++) {
            unsigned i = n;
            handles[i] = VMDeviceOpenEvents(argv[4+i], dma, notify, 0, message, sizeof(message));
            if (!handles[i]) { fprintf(stderr, "%s\n", message); }
            CHECK(handles[i]);
            if (i == 0) {
                /* Local parameters and identity must let the host enumerate
                 * before any firmware authority or peer has even opened. */
                unsigned poll;
                for (poll = 0; poll < 3000 && !VMDeviceReady(handles[0]); poll++) {
                    CHECK(wait_tick() == 0);
                }
                CHECK(poll < 3000);
                CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
                CHECK(!(VMDeviceRead(handles[0], 0, 0x1fc, 4) & 0x80));
                CHECK(VMDeviceReadPCIVPD(handles[0], 0) != 0);
            }
        }
        int has_server = count == 3 && VMDeviceReadPCIVPD(handles[2], 0) == UINT32_MAX;
        for (unsigned reset = 0; reset < 2; reset++) {
            if (rom_bytes) {
                CHECK(VMDeviceReadPCIROM(handles[0], 0, 2) == 0xaa55);
                CHECK(VMDeviceReadPCIROM(handles[0], rom_bytes, 1) == UINT64_MAX);
                for (unsigned i = 1; i < count; i++) {
                    CHECK(VMDeviceReadPCIROM(handles[i], 0, 2) == UINT64_MAX);
                }
            }
            unsigned attempt;
            for (attempt = 0; attempt < 30000; attempt++) {
                uint32_t host = VMDeviceReady(handles[0]) && !(VMDeviceRead(handles[0], 0, 0x1fc, 4) & 0x80);
                uint32_t dpu = VMDeviceReady(handles[1]);
                uint32_t authority = has_server ? VMDeviceRead(handles[2], 0, 0x10, 8) != 0 : VMDeviceReady(handles[count-1]);
                if (host && dpu && authority) { break; }
                CHECK(wait_tick() == 0);
            }
            CHECK(attempt < 30000);
            CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
            uint8_t data[128];
            for (unsigned offset = 0; offset < sizeof(data); offset += 4) {
                uint32_t value = VMDeviceReadPCIVPD(handles[0], offset);
                CHECK(value == VMDeviceReadPCIVPD(handles[1], offset));
                if (!has_server && count == 3) { CHECK(value == VMDeviceReadPCIVPD(handles[2], offset)); }
                for (unsigned b = 0; b < 4; b++) { data[offset+b] = value >> (b*8); }
            }
            if (has_server) { CHECK(VMDeviceReadPCIVPD(handles[2], 0) == UINT32_MAX); }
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
            if (has_server) { CHECK(VMDeviceRead(handles[2], 0, 0x10, 8) != 0); }
            uint8_t serial[32] = {0};
            for (unsigned i = 0; has_server && i < sizeof(serial); i += 8) {
                uint64_t word = VMDeviceRead(handles[2], 0, 0x38+i, 8);
                for (unsigned b = 0; b < 8; b++) { serial[i+b] = word >> (b*8); }
            }
            unsigned found = 0;
            for (offset += 3; offset < end; offset += 3 + data[offset+2]) {
                CHECK(offset + 3 <= end && offset + 3 + data[offset+2] <= end);
                if (data[offset] == 'S' && data[offset+1] == 'N') {
                    CHECK(data[offset+2] == 26);
                    if (has_server) { CHECK(memcmp(data+offset+3, serial, 26) == 0); }
                    else { memcpy(serial, data+offset+3, 26); }
                    found++;
                }
            }
            CHECK(found == 1 && serial[0] == 'V' && serial[1] == 'M');
            if (!has_server && count == 3) {
                uint64_t guids[2] = {switch_guid(handles[1], VMDeviceWrite), switch_guid(handles[2], VMDeviceWrite)};
                CHECK(guids[0] != 0 && guids[1] != 0 && guids[0] != guids[1]);
                if (boot == 0 && reset == 0) { memcpy(original_guids, guids, sizeof(guids)); }
                CHECK(memcmp(original_guids, guids, sizeof(guids)) == 0);
            }
            VMDeviceReset(handles[0]);
            VMDeviceReset(handles[1]);
            if (!has_server && count == 3) { VMDeviceReset(handles[2]); }
        }
        unsigned attempt;
        for (attempt = 0; attempt < 30000; attempt++) {
            VMDeviceReady(handles[count-1]);
            if (!(VMDeviceRead(handles[0], 0, 0x1fc, 4) & 0x80)) { break; }
            CHECK(wait_tick() == 0);
        }
        CHECK(attempt < 30000);
        CHECK(VMDeviceReady(handles[0]) == 1);
        CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
        /* Losing the authority cannot change parameter-owned boot state. */
        VMDeviceClose(handles[count-1]); handles[count-1] = 0;
        for (attempt = 0; attempt < 20; attempt++) {
            CHECK(VMDeviceReady(handles[0]) == 1);
            CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
            CHECK(!(VMDeviceRead(handles[0], 0, 0x1fc, 4) & 0x80));
            CHECK(wait_tick() == 0);
        }
        /* Reset remains independent of the disconnected authority. */
        VMDeviceReset(handles[0]);
        for (unsigned poll = 0; poll < 10; poll++) {
            CHECK(VMDeviceReady(handles[0]) == 1);
            CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
            CHECK(wait_tick() == 0);
        }
        handles[count-1] = VMDeviceOpenEvents(argv[4+count-1], dma, notify, 0, message, sizeof(message));
        CHECK(handles[count-1]);
        for (attempt = 0; attempt < 30000; attempt++) {
            VMDeviceReady(handles[count-1]);
            if (VMDeviceReady(handles[0]) &&
                (has_server ? VMDeviceRead(handles[count-1], 0, 0x10, 8) != 0 : VMDeviceReady(handles[count-1]))) { break; }
            CHECK(wait_tick() == 0);
        }
        CHECK(attempt < 30000);
        CHECK(VMDeviceVFCapacity(handles[0]) == expected_vfs);
        for (unsigned i = 0; i < count; i++) { VMDeviceClose(handles[i]); handles[i] = 0; }
    }
    puts("shared mlx5 VPD survived client resets and authority reattachment");
cleanup:
    for (unsigned i = 0; i < 3; i++) { if (handles[i]) { VMDeviceClose(handles[i]); } }
    return result;
}
