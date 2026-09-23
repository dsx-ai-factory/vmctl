// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"github.com/containernetworking/cni/pkg/skel"
	"github.com/containernetworking/cni/pkg/version"
	"github.com/containernetworking/plugins/pkg/utils/buildversion"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/plugin"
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
	return func(args *skel.CmdArgs) error {
		return adaptSFCall(command, args, func(id string) (bool, error) {
			return modeledDevice("/sys", "/run/nico-local-hardware-sysfs", id, kernelLinkKind)
		}, next, "/run/nico-local-sf-netns")
	}
}

func main() {
	skel.PluginMainFuncs(skel.CNIFuncs{
		Add:   linkedHandler("ADD", plugin.CmdAdd),
		Check: linkedHandler("CHECK", plugin.CmdCheck),
		Del:   linkedHandler("DEL", plugin.CmdDel),
	}, version.All, buildversion.BuildString("OVS bridge"))
}
