// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/ovsdb"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/sriov"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Called under the SF namespace lock, before native ADD moves the endpoint.
// After reboot the modeled endpoint is back on the DPU, but its previous OVS
// row can remain. Native ADD deletes through the requested destination bridge;
// that transaction fails when the old row belongs to another bridge.
func prepareSFPort(args *skel.CmdArgs, record *sfNamespace) error {
	return preparePort(args, record.Representor, record.atHome)
}

func preparePort(args *skel.CmdArgs, representor string, atHome func() (bool, error)) error {
	conf, err := config.LoadConf(args.StdinData)
	if err != nil {
		return failure(diagnostic.CodeInvalidInput, "Cannot decode modeled SF OVS configuration", err)
	}
	if conf.BrName == "" {
		return nil // Leave native bridge discovery and its diagnostics intact.
	}
	driver, err := ovsdb.NewOvsDriver(conf.SocketFile)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot inspect modeled SF OVS attachment", err)
	}
	defer driver.OvsClient.Close()
	return reconcileSFPort(driver, conf.BrName, representor, atHome)
}

func reconcileSFPort(driver *ovsdb.OvsDriver, destination, representor string, atHome func() (bool, error)) error {
	present, err := driver.IsPortPresent(representor)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot inspect modeled SF OVS port", err)
	}
	if !present {
		return nil
	}
	actual, err := driver.FindBridgeByInterface(representor)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot find modeled SF OVS bridge", err)
	}
	if actual == destination {
		return nil // Native ADD already handles same-bridge replacement.
	}
	home, err := atHome()
	if err != nil {
		return err
	}
	if !home {
		return failure(diagnostic.CodeConflict, "Cannot replace OVS attachment while modeled SF is in a pod namespace", nil)
	}
	// Reuse the native owner check and atomic deletion, selecting the bridge
	// that actually references this port. Do not introduce a bridge cache.
	owner := &ovsdb.OvsBridgeDriver{OvsDriver: *driver, OvsBridgeName: actual}
	if err := owner.DeletePort(representor); err != nil {
		return failure(diagnostic.CodeConflict, "Cannot remove obsolete modeled SF OVS attachment", err)
	}
	return nil
}

// Native SF endpoints survive namespace teardown. Their representors can still
// belong to the previous bridge after a reboot or device reallocation. Use the
// same owner-checked cleanup, without synthetic veth namespace pins.
func prepareNativeSFPort(args *skel.CmdArgs, probe deviceProbe, representor func(string) (string, error), atHome func(string) (bool, error)) error {
	conf, err := config.LoadConf(args.StdinData)
	if err != nil {
		return failure(diagnostic.CodeInvalidInput, "Cannot decode native SF OVS configuration", err)
	}
	native, err := probe(conf.DeviceID)
	if err != nil {
		return err
	}
	if !native {
		return nil
	}
	rep, err := representor(conf.DeviceID)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "Cannot resolve native SF representor", err)
	}
	return preparePort(args, rep, func() (bool, error) { return atHome(conf.DeviceID) })
}

func nativeSFAtHome(id string) (bool, error) {
	// The upstream lookup reads the auxiliary device's net directory in this
	// network namespace. It must find exactly one endpoint before any deletion.
	name, err := sriov.GetAuxLinkName(id)
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot locate native SF endpoint in the DPU namespace", err)
	}
	return name != "", nil
}

func nativePortHandler(command string, next func(*skel.CmdArgs) error, prepare func(*skel.CmdArgs) error) func(*skel.CmdArgs) error {
	return func(args *skel.CmdArgs) error {
		if command == "ADD" {
			if err := prepare(args); err != nil {
				return err
			}
		}
		return next(args)
	}
}
