// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"

	"github.com/nvidia-dev/vmctl/internal/clients/dpuovs"
	"github.com/nvidia-dev/vmctl/library/dpu/shims/nvue"
)

const (
	behavioralBridge = "br-vpc"
	hostPort         = "host0"
	dpfPatchPort     = "pf0hpf_if"
)

type dpfRunner struct {
	delegate nvue.Runner
}

func (r dpfRunner) Run(ctx context.Context, executable string, arguments ...string) (string, error) {
	if executable == "ovs-vsctl" && slices.Equal(arguments, []string{
		"--may-exist", "add-port", behavioralBridge, dpfPatchPort,
		"--", "set", "interface", dpfPatchPort, "type=internal",
	}) {
		// DPF owns this port as the peer of its native br-sfc patch interface.
		return "", nil
	}
	if executable == "ip" && slices.Equal(arguments, []string{
		"link", "set", "dev", dpfPatchPort, "up",
	}) {
		// OVS patch ports do not have a Linux netdev to bring up.
		return "", nil
	}
	if executable == "ovs-ofctl" && len(arguments) == 3 &&
		arguments[0] == "add-flow" && arguments[1] == behavioralBridge {
		switch {
		case strings.HasPrefix(arguments[2], "priority=100,in_port="+hostPort+",actions=output:nico-vxlan0"):
			for _, flow := range []string{
				"priority=190,in_port=" + hostPort + ",arp,actions=output:" + dpfPatchPort,
				"priority=190,in_port=" + hostPort + ",ip,nw_dst=169.254.169.252/30,actions=output:" + dpfPatchPort,
			} {
				if _, err := r.delegate.Run(ctx, executable, "add-flow", behavioralBridge, flow); err != nil {
					return "", fmt.Errorf("add DPF host-service flow: %w", err)
				}
			}
		case arguments[2] == "priority=200,in_port="+dpfPatchPort+",udp,tp_src=67,tp_dst=68,actions=output:"+hostPort:
			if _, err := r.delegate.Run(ctx, executable, "add-flow", behavioralBridge,
				"priority=190,in_port="+dpfPatchPort+",actions=output:"+hostPort); err != nil {
				return "", fmt.Errorf("add DPF service-return flow: %w", err)
			}
		}
	}
	return r.delegate.Run(ctx, executable, arguments...)
}

func main() {
	config, err := nvue.ConfigFromEnvironment(os.Getenv)
	if err != nil {
		log.Printf("nico-hardware-shim: %v", err)
		os.Exit(1)
	}
	logger := log.New(os.Stderr, "nico-hardware-shim: ", log.LstdFlags|log.LUTC)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	runner := dpfRunner{delegate: dpuovs.NewLive()}
	if err := nvue.NewService(config, logger, runner).Run(ctx); err != nil {
		logger.Print(err)
		os.Exit(1)
	}
}
