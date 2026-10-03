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
// is required. cni-image/build-linked.sh supplies pinned source plus the tracked ownership cleanup patch.
func adaptCall(command string, args *skel.CmdArgs, modeled deviceProbe, next func(*skel.CmdArgs) error) error {
	input, err := translate(command, args.IfName, args.StdinData, modeled)
	if err != nil {
		return err
	}
	adapted := *args
	adapted.StdinData = input
	return next(&adapted)
}

func linkedHandler(command string, upstream func(*skel.CmdArgs) error) func(*skel.CmdArgs) error {
	return linkedModeHandler(command, upstream, nativeCanaryMode,
		func(id string) (bool, error) { return nativeSFDevice("/sys", id) },
		func(args *skel.CmdArgs) error {
			return prepareNativeSFPort(args, func(id string) (bool, error) { return nativeSFDevice("/sys", id) }, sriov.GetNetRepresentor, nativeSFAtHome)
		})
}

func linkedModeHandler(command string, upstream func(*skel.CmdArgs) error, mode func() (bool, error), modeled deviceProbe, prepare func(*skel.CmdArgs) error) func(*skel.CmdArgs) error {
	adapted := nativePortHandler(command, upstream, prepare)
	return func(args *skel.CmdArgs) error {
		native, err := mode()
		if err != nil {
			return err
		}
		if native {
			return upstream(args)
		}
		return adaptCall(command, args, modeled, adapted)
	}
}

func main() {
	skel.PluginMainFuncs(skel.CNIFuncs{
		Add:   linkedHandler("ADD", plugin.CmdAdd),
		Check: linkedHandler("CHECK", plugin.CmdCheck),
		Del:   linkedHandler("DEL", plugin.CmdDel),
	}, version.All, buildversion.BuildString("OVS bridge"))
}
