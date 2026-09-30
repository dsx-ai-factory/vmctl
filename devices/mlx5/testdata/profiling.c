/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 */
#include <dlfcn.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <time.h>

typedef uint32_t (*dma_fn)(uintptr_t, uint64_t, void *, uint32_t, uint32_t);
typedef void (*notify_fn)(uintptr_t);
typedef uint64_t (*open_fn)(char *, dma_fn, notify_fn, uintptr_t, char *, uint32_t);
typedef uint64_t (*read_fn)(uint64_t, uint32_t, uint64_t, uint32_t);
typedef void (*write_fn)(uint64_t, uint32_t, uint64_t, uint64_t, uint32_t);
typedef void (*close_fn)(uint64_t);

static volatile sig_atomic_t prof_signals;
static unsigned char memory[65536];
static void prof_handler(int sig) { (void)sig; prof_signals++; }
static void notify(uintptr_t opaque) { (void)opaque; }
static uint32_t dma(uintptr_t opaque, uint64_t address, void *data, uint32_t length, uint32_t write)
{
    (void)opaque;
    if (address > sizeof(memory) || length > sizeof(memory) - address) { return 1; }
    if (write) { memcpy(memory + address, data, length); }
    else { memcpy(data, memory + address, length); }
    return 0;
}

/* QUERY_ISSI exercises command decoding, model state and DMA completion, so
 * CPU samples include device work rather than only the cgo call boundary. */
static void prepare_query(void)
{
    unsigned char *entry = memory + 0x1000;
    memset(entry, 0, 64);
    entry[0] = 7;
    entry[7] = 16;
    entry[16] = 1;
    entry[17] = 0x0a;
    entry[54] = 0x80;
    entry[59] = 112;
    entry[60] = 0x42;
    entry[63] = 1;
    memset(memory + 0x8000, 0, 576);
    memory[0x823d] = 0x42;
    unsigned char checksum = 0xff;
    for (unsigned i = 0; i < 64; i++) { checksum ^= entry[i]; }
    entry[61] = checksum;
}

#define LOAD(symbol, type) type symbol = (type)dlsym(library, #symbol); \
    if (!symbol) { fprintf(stderr, "missing %s\n", #symbol); return 1; }

int main(int argc, char **argv)
{
    if (argc != 3) { return 2; }
    struct sigaction before = {0};
    before.sa_handler = prof_handler;
    if (sigemptyset(&before.sa_mask) || sigaction(SIGPROF, &before, NULL)) { return 3; }
    void *library = dlopen(argv[1], RTLD_NOW | RTLD_LOCAL);
    if (!library) { fprintf(stderr, "%s\n", dlerror()); return 4; }
    LOAD(VMDeviceOpenEvents, open_fn);
    LOAD(VMDeviceRead, read_fn);
    LOAD(VMDeviceWrite, write_fn);
    LOAD(VMDeviceClose, close_fn);
    char message[1024] = {0};
    uint64_t handles[2] = {0};
    for (unsigned i = 0; i < 2; i++) {
        handles[i] = VMDeviceOpenEvents(argv[2], dma, notify, 0, message, sizeof(message));
        if (!handles[i]) { fprintf(stderr, "%s\n", message); return 5; }
    }
    VMDeviceWrite(handles[1], 0, 0x10, 0, 4);
    VMDeviceWrite(handles[1], 0, 0x14, 0x00100000, 4);
    puts("ready");
    fflush(stdout);
    int command;
    while ((command = getchar()) != EOF) {
        if (command == 'w') {
            struct timespec start, now;
            if (clock_gettime(CLOCK_MONOTONIC, &start)) { return 6; }
            do {
                for (unsigned i = 0; i < 10000; i++) {
                    if (VMDeviceRead(handles[1], 0, 4, 4) != 0x500) { return 7; }
                    prepare_query();
                    VMDeviceWrite(handles[1], 0, 0x18, 0x01000000, 4);
                    if (memory[0x103f] != 0 || memory[0x1020] != 0 || memory[0x805f] != 2) { return 10; }
                }
                if (clock_gettime(CLOCK_MONOTONIC, &now)) { return 6; }
            } while (now.tv_sec - start.tv_sec < 4);
            puts("work-done");
        } else if (command == '1' || command == '2') {
            unsigned i = (unsigned)(command - '1');
            VMDeviceClose(handles[i]);
            handles[i] = 0;
            puts(i == 0 ? "one-closed" : "all-closed");
        } else if (command == 's') {
            struct sigaction after;
            if (sigaction(SIGPROF, NULL, &after) || after.sa_handler != prof_handler) {
                fputs("SIGPROF handler not restored\n", stderr);
                return 8;
            }
            prof_signals = 0;
            if (raise(SIGPROF) || prof_signals != 1) { return 9; }
            puts("signal-restored");
        } else if (command == 'q') {
            break;
        }
        fflush(stdout);
    }
    for (unsigned i = 0; i < 2; i++) {
        if (handles[i]) { VMDeviceClose(handles[i]); }
    }
    return 0;
}
