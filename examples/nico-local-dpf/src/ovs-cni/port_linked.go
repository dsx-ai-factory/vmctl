// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/ovsdb"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Called under the SF namespace lock, before native ADD moves the endpoint.
// After reboot the modeled endpoint is back on the DPU, but its previous OVS
// row can remain. Native ADD deletes through the requested destination bridge;
// that transaction fails when the old row belongs to another bridge.
func prepareSFPort(args *skel.CmdArgs, record *sfNamespace) error {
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
	return reconcileSFPort(driver, conf.BrName, record.Representor, record.atHome)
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
