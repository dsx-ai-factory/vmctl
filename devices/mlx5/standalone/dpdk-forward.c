// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
// Isolated benchmark: one DPDK port <-> a raw TAP, drop on full, no TX retries.
#define _GNU_SOURCE
#include <errno.h>
#include <fcntl.h>
#include <inttypes.h>
#include <linux/if_tun.h>
#include <net/if.h>
#include <signal.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/epoll.h>
#include <sys/ioctl.h>
#include <sys/signalfd.h>
#include <unistd.h>
#include <rte_eal.h>
#include <rte_errno.h>
#include <rte_ethdev.h>
#include <rte_mbuf.h>

#define BURST 32
static uint16_t port;
static int tap;
static struct rte_mempool *pool;
static uint64_t rx_packets, tx_packets, tx_drops, tap_drops, no_mbuf, waits, wakes;

static void check(int rc, const char *what)
{
    if (rc < 0)
        rte_exit(EXIT_FAILURE, "%s: %s (%d)\n", what, rte_strerror(-rc), rc);
}

static void syscheck(int rc, const char *what)
{
    if (rc < 0)
        rte_exit(EXIT_FAILURE, "%s: %s\n", what, strerror(errno));
}

static void add_fd(int ep, int fd)
{
    struct epoll_event ev = {.events = EPOLLIN, .data.fd = fd};
    syscheck(epoll_ctl(ep, EPOLL_CTL_ADD, fd, &ev), "register readiness");
}

static unsigned forward(void)
{
    struct rte_mbuf *pkts[BURST];
    uint8_t frame[2048];
    unsigned work = 0;
    uint16_t n = rte_eth_rx_burst(port, 0, pkts, BURST);
    work += n;
    rx_packets += n;
    for (uint16_t i = 0; i < n; ++i) {
        uint32_t len = rte_pktmbuf_pkt_len(pkts[i]);
        const void *data = len <= sizeof(frame) ? rte_pktmbuf_read(pkts[i], 0, len, frame) : NULL;
        if (!data) {
            tap_drops++;
        } else {
            ssize_t sent = write(tap, data, len);
            if (sent < 0 && errno != EAGAIN && errno != EINTR && errno != ENOBUFS)
                syscheck(-1, "write TAP");
            if (sent != (ssize_t)len)
                tap_drops++;
        }
        rte_pktmbuf_free(pkts[i]);
    }
    n = 0;
    for (unsigned i = 0; i < BURST; ++i) {
        ssize_t len = read(tap, frame, sizeof(frame));
        if (len < 0) {
            if (errno == EAGAIN || errno == EINTR)
                break;
            syscheck(-1, "read TAP");
        }
        if (len == 0)
            rte_exit(EXIT_FAILURE, "TAP closed\n");
        work++;
        struct rte_mbuf *m = rte_pktmbuf_alloc(pool);
        if (!m) {
            no_mbuf++;
            continue;
        }
        void *data = rte_pktmbuf_append(m, (uint16_t)len);
        if (!data) {
            rte_pktmbuf_free(m);
            rte_exit(EXIT_FAILURE, "frame exceeds mbuf capacity\n");
        }
        memcpy(data, frame, len);
        pkts[n++] = m;
    }
    if (n) {
        uint16_t sent = rte_eth_tx_burst(port, 0, pkts, n);
        tx_packets += sent;
        tx_drops += n - sent;
        for (uint16_t i = sent; i < n; ++i)
            rte_pktmbuf_free(pkts[i]);
    }
    return work;
}

int main(int argc, char **argv)
{
    sigset_t mask;
    syscheck(sigemptyset(&mask), "initialize signal mask");
    syscheck(sigaddset(&mask, SIGINT), "add SIGINT");
    syscheck(sigaddset(&mask, SIGTERM), "add SIGTERM");
    syscheck(sigprocmask(SIG_BLOCK, &mask, NULL), "block shutdown signals");
    int sigfd = signalfd(-1, &mask, SFD_CLOEXEC | SFD_NONBLOCK);
    syscheck(sigfd, "create signal fd");
    int consumed = rte_eal_init(argc, argv);
    if (consumed < 0)
        rte_exit(EXIT_FAILURE, "EAL initialization failed: %s\n", rte_strerror(rte_errno));
    argc -= consumed;
    argv += consumed;
    bool polling = argc == 2 && strcmp(argv[1], "poll") == 0;
    if (argc != 2 || (!polling && strcmp(argv[1], "interrupt") != 0))
        rte_exit(EXIT_FAILURE, "usage: dpdk-forward EAL_OPTIONS -- interrupt|poll\n");
    if (rte_eth_dev_count_avail() != 1)
        rte_exit(EXIT_FAILURE, "exactly one DPDK port is required\n");
    port = rte_eth_find_next(0);
    struct rte_eth_conf conf = {0};
    conf.intr_conf.rxq = 1;
    check(rte_eth_dev_configure(port, 1, 1, &conf), "configure port");
    uint16_t nrx = 256, ntx = 256;
    check(rte_eth_dev_adjust_nb_rx_tx_desc(port, &nrx, &ntx), "adjust descriptors");
    pool = rte_pktmbuf_pool_create("forward_pool", 4095, 128, 0,
                                  RTE_MBUF_DEFAULT_BUF_SIZE, rte_socket_id());
    if (!pool)
        rte_exit(EXIT_FAILURE, "create mbuf pool: %s\n", rte_strerror(rte_errno));
    check(rte_eth_rx_queue_setup(port, 0, nrx, rte_socket_id(), NULL, pool), "setup RX");
    check(rte_eth_tx_queue_setup(port, 0, ntx, rte_socket_id(), NULL), "setup TX");
    check(rte_eth_dev_start(port), "start port");
    check(rte_eth_promiscuous_enable(port), "enable promiscuous mode");
    int rxfd = rte_eth_dev_rx_intr_ctl_q_get_fd(port, 0);
    if (rxfd < 0)
        rte_exit(EXIT_FAILURE, "RX interrupt fd unavailable: %s\n", rte_strerror(rte_errno));
    tap = open("/dev/net/tun", O_RDWR | O_NONBLOCK | O_CLOEXEC);
    syscheck(tap, "open TAP");
    struct ifreq req = {.ifr_flags = IFF_TAP | IFF_NO_PI};
    snprintf(req.ifr_name, sizeof(req.ifr_name), "dpdkirq0");
    syscheck(ioctl(tap, TUNSETIFF, &req), "create TAP");
    int ep = epoll_create1(EPOLL_CLOEXEC);
    syscheck(ep, "create epoll");
    add_fd(ep, tap);
    add_fd(ep, rxfd);
    add_fd(ep, sigfd);
    printf("READY mode=%s tap=%s rxfd=%d descriptors=%u/%u\n", argv[1], req.ifr_name, rxfd, nrx, ntx);
    fflush(stdout);
    bool stop = false;
    while (!stop) {
        struct signalfd_siginfo sig;
        ssize_t got = read(sigfd, &sig, sizeof(sig));
        if (got == sizeof(sig))
            break;
        if (got < 0 && errno != EAGAIN && errno != EINTR)
            syscheck(-1, "read shutdown signal");
        unsigned work = forward();
        if (polling || work)
            continue;
        check(rte_eth_dev_rx_intr_enable(port, 0), "arm RX interrupt");
        // Recheck after arming: an arrival here must never be stranded asleep.
        work = forward();
        struct epoll_event events[3];
        if (!work)
            waits++;
        int n = epoll_wait(ep, events, 3, work ? 0 : -1);
        if (n < 0 && errno == EINTR)
            continue;
        syscheck(n, "wait for packet or shutdown");
        for (int i = 0; i < n; ++i) {
            if (events[i].events & (EPOLLERR | EPOLLHUP))
                rte_exit(EXIT_FAILURE, "readiness fd %d failed\n", events[i].data.fd);
            if (events[i].data.fd == sigfd)
                stop = true;
            if (events[i].data.fd == rxfd) {
                int rc = rte_eth_dev_rx_intr_disable(port, 0);
                if (rc != -EAGAIN)
                    check(rc, "acknowledge RX interrupt");
                wakes++;
            }
        }
    }
    printf("STATS rx=%"PRIu64" tx=%"PRIu64" tx_drop=%"PRIu64
           " tap_drop=%"PRIu64" no_mbuf=%"PRIu64" waits=%"PRIu64" rx_wakes=%"PRIu64"\n",
           rx_packets, tx_packets, tx_drops, tap_drops, no_mbuf, waits, wakes);
    check(rte_eth_dev_stop(port), "stop port");
    check(rte_eth_dev_close(port), "close port");
    rte_mempool_free(pool);
    syscheck(close(ep), "close epoll");
    syscheck(close(tap), "close TAP");
    syscheck(close(sigfd), "close signal fd");
    check(rte_eal_cleanup(), "EAL cleanup");
    return 0;
}
