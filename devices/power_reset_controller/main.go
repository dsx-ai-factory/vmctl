// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/power_reset_controller/model"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

func init() { native.RegisterSetup("power_reset_controller", []string{"host", "chip"}, setup) }

func setup(d *native.Setup) error {
	if err := d.PCI(device.PCIIdentity{VendorID: 0x1234, DeviceID: 0x11f1, ClassID: 0x0880, Revision: 0xff}); err != nil {
		return err
	}
	// A minimal ordinary native function. Power policy has no guest registers.
	if err := d.BAR(4096, func(uint64, uint32) uint64 { return 0 }, func(uint64, uint64, uint32) {}); err != nil {
		return err
	}
	if err := d.NoInterrupts(); err != nil {
		return err
	}
	// PCI/bus/function reset is not a VM system reset. Observe the latter through VMD.
	if err := d.OnReset(func() {}); err != nil {
		return err
	}
	var cancel context.CancelFunc
	var finished chan struct{}
	if err := d.OnClose(func() error {
		if cancel != nil {
			cancel()
			<-finished
		}
		return nil
	}); err != nil {
		return err
	}
	if err := d.OnAttach(func() error {
		if d.Port() != "host" {
			return nil
		}
		var ctx context.Context
		ctx, cancel = context.WithCancel(context.Background())
		finished = make(chan struct{})
		failures := make(chan error, 1)
		go func() { failures <- run(ctx, d.VMD()) }()
		// This is the native attachment's asynchronous reporting boundary. Report
		// once when a worker fails; Close only cancels and joins it.
		go func() {
			defer close(finished)
			if err := <-failures; err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("power_reset_controller host: %v", err)
			}
		}()
		return nil
	}); err != nil {
		return err
	}
	return d.Attach()
}

func run(ctx context.Context, vmd device.VMD) (returnErr error) {
	services, err := vmd.Lifecycle(ctx)
	if err != nil {
		return err
	}
	defer func() { returnErr = errors.Join(returnErr, services.Close()) }()
	host, err := services.Observer("host")
	if err != nil {
		return err
	}
	chip, err := services.Power("chip")
	if err != nil {
		return err
	}
	return (model.Controller{Host: host, Chip: chip}).Run(ctx, services.ActivationID())
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
