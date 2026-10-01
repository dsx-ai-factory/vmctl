// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/version"
	"github.com/containernetworking/plugins/pkg/utils/buildversion"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/plugin"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/sriov"
)

// Preserve the upstream CNI skeleton and handlers. Hardware adaptation is
// example-owned; no second executable, installed helper, or runtime extraction
// is required. cni-image/build-linked.sh supplies the pinned, unchanged source.
func adaptCall(command string, args *skel.CmdArgs, modeled deviceProbe, next func(*skel.CmdArgs) error) error {
	input, err := translate(command, args.IfName, args.StdinData, modeled)
	if err != nil {
		return err
	}
	adapted := *args
	adapted.StdinData = input
	return next(&adapted)
}

func linkedHandler(command string, next func(*skel.CmdArgs) error) func(*skel.CmdArgs) error {
	next = nativePortHandler(command, next, func(args *skel.CmdArgs) error {
		return prepareNativeSFPort(args, func(id string) (bool, error) { return nativeSFDevice("/sys", id) }, sriov.GetNetRepresentor, nativeSFAtHome)
	})
	return func(args *skel.CmdArgs) error {
		return adaptCall(command, args, func(id string) (bool, error) {
			return nativeSFDevice("/sys", id)
		}, next)
	}
}

func main() {
	skel.PluginMainFuncs(skel.CNIFuncs{
		Add:   linkedHandler("ADD", plugin.CmdAdd),
		Check: linkedHandler("CHECK", plugin.CmdCheck),
		Del:   linkedHandler("DEL", plugin.CmdDel),
	}, version.All, buildversion.BuildString("OVS bridge"))
}
