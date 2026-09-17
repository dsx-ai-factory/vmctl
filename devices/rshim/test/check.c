/*
 * SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 * Guest acceptance probe: direct PCI BAR access; no runtime dependency.
 * cc -O2 -Wall -Wextra -o rshim-check check.c
 */
#include <errno.h>
#include <fcntl.h>
#include <inttypes.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/mman.h>
#include <time.h>
#include <unistd.h>

int main(int argc, char **argv)
{
    if (argc != 4) {
        fprintf(stderr, "usage: rshim-check /sys/bus/pci/devices/BDF <probe|send|receive> HEX\n");
        return 2;
    }
    char path[512];
    if (snprintf(path, sizeof(path), "%s/enable", argv[1]) >= (int)sizeof(path)) {
        fprintf(stderr, "PCI path is too long\n");
        return 2;
    }
    int enable = open(path, O_WRONLY);
    if (enable < 0) { perror("open PCI enable"); return 1; }
    if (write(enable, "1", 1) != 1) { perror("enable PCI device"); return 1; }
    if (close(enable) != 0) { perror("close PCI enable"); return 1; }
    if (snprintf(path, sizeof(path), "%s/resource0", argv[1]) >= (int)sizeof(path)) {
        fprintf(stderr, "BAR path is too long\n");
        return 2;
    }
    int fd = open(path, O_RDWR | O_SYNC);
    if (fd < 0) { perror("open BAR0"); return 1; }
    volatile uint64_t *bar = mmap(NULL, 1 << 20, PROT_READ | PROT_WRITE, MAP_SHARED, fd, 0);
    if (bar == MAP_FAILED) { perror("map BAR0"); return 1; }
    if (close(fd) != 0) { perror("close BAR0"); return 1; }
    char *end = NULL;
    errno = 0;
    uint64_t word = strtoull(argv[3], &end, 16);
    if (errno || !*argv[3] || *end) { fprintf(stderr, "invalid word\n"); return 2; }
    int status = 0;
    for (int attempt = 0; attempt < 2000; attempt++) {
        if (bar[0xf0008 / 8] & 1) { status = 1; break; }
        struct timespec delay = { .tv_nsec = 10000000 };
        if (nanosleep(&delay, NULL) != 0) { perror("wait for peer"); return 1; }
    }
    if (!status) { fprintf(stderr, "peer did not connect\n"); return 1; }
    if (!strcmp(argv[2], "probe")) {
        if (bar[0xf0000 / 8] != 1) { fprintf(stderr, "wrong ABI revision\n"); return 1; }
        bar[0xf0030 / 8] = word;
        if (bar[0xf0030 / 8] != word) { fprintf(stderr, "scratch register mismatch\n"); return 1; }
        bar[0xf0028 / 8] = 1;
        if (bar[0xf0030 / 8] != 0) { fprintf(stderr, "reset failed\n"); return 1; }
        puts("PCI BAR revision, scratch, reset and peer connection passed");
    } else if (!strcmp(argv[2], "send")) {
        bar[0xf0010 / 8] = word;
        if (bar[0xf0008 / 8] & 12) { fprintf(stderr, "FIFO write failed\n"); return 1; }
        printf("sent %016" PRIx64 "\n", word);
    } else if (!strcmp(argv[2], "receive")) {
        status = 0;
        for (int attempt = 0; attempt < 2000; attempt++) {
            if (bar[0xf0008 / 8] & 2) { status = 1; break; }
            struct timespec delay = { .tv_nsec = 10000000 };
            if (nanosleep(&delay, NULL) != 0) { perror("wait for FIFO"); return 1; }
        }
        if (!status) { fprintf(stderr, "receive timed out\n"); return 1; }
        uint64_t actual = bar[0xf0018 / 8];
        if (actual != word) { fprintf(stderr, "received %016" PRIx64 ", expected %016" PRIx64 "\n", actual, word); return 1; }
        printf("received %016" PRIx64 "\n", actual);
    } else { fprintf(stderr, "unknown operation\n"); return 2; }
    if (munmap((void *)bar, 1 << 20) != 0) { perror("unmap BAR0"); return 1; }
    return 0;
}
