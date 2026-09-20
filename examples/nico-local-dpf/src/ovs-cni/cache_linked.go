// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build ovs_cni_linked

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/containernetworking/cni/pkg/skel"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/config"
	ovstypes "github.com/k8snetworkplumbingwg/ovs-cni/pkg/types"
	"github.com/k8snetworkplumbingwg/ovs-cni/pkg/utils"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func sfCachePaths(args *skel.CmdArgs) []string {
	key := config.GetCRef(args.ContainerID, args.IfName)
	return []string{filepath.Join(utils.DefaultCacheDir, key), filepath.Join(utils.OldDefaultCacheDir, key)}
}

// Read the same native cache used by DEL, without rediscovering hardware.
// Direct reads preserve missing-file/error distinctions lost by ReadCache.
func cachedSFDevice(args *skel.CmdArgs) (string, error) {
	for _, path := range sfCachePaths(args) {
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", failure(diagnostic.CodeUnavailable, "Cannot read cached SF attachment", err)
		}
		var cache ovstypes.CachedNetConf
		if err := json.Unmarshal(data, &cache); err != nil {
			return "", failure(diagnostic.CodeCorrupt, "Cannot decode cached SF attachment", err)
		}
		if cache.Netconf == nil {
			return "", failure(diagnostic.CodeCorrupt, "Cached SF attachment has no network configuration", nil)
		}
		device := cache.Netconf.DeviceID
		if filepath.Base(device) == device && strings.HasPrefix(device, "mlx5_core.sf.") {
			return device, nil
		}
		return "", nil
	}
	return "", nil
}

func forgetSFCache(args *skel.CmdArgs) error {
	for _, path := range sfCachePaths(args) {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return failure(diagnostic.CodeUnavailable, "Cannot remove superseded SF attachment cache", err)
		}
	}
	return nil
}
