// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const passtProfilePath = "/etc/apparmor.d/usr.bin.passt"
const passtRuntimeRule = "  owner @{run}/user/[0-9]*/vm/**/{egress.sock,passt.pid} rw,"

var passtProfileHeader = regexp.MustCompile(`(?m)^(profile passt /usr/bin/passt\{,\.avx2\})(?: flags=\(([^)]*)\))? \{\s*$`)

// Passt enters its own namespace before accepting QEMU's connection. On
// AppArmor hosts, attach_disconnected keeps that socket attached to the
// pathname rules when accept4 runs in the new namespace.
func passtAppArmorPolicy(original string) (string, error) {
	matches := passtProfileHeader.FindStringSubmatchIndex(original)
	if matches == nil {
		return "", fmt.Errorf("expected packaged passt profile header was not found")
	}
	flags := ""
	if matches[4] >= 0 {
		flags = original[matches[4]:matches[5]]
	}
	hasFlag := false
	for _, flag := range strings.Split(flags, ",") {
		if strings.TrimSpace(flag) == "attach_disconnected" {
			hasFlag = true
		}
	}
	if !hasFlag {
		if flags != "" {
			flags += ","
		}
		flags += "attach_disconnected"
	}
	header := original[matches[2]:matches[3]] + " flags=(" + flags + ") {"
	policy := original[:matches[0]] + header + original[matches[1]:]
	if !strings.Contains(policy, passtRuntimeRule) {
		position := strings.Index(policy, header) + len(header)
		policy = policy[:position] + "\n  # vm: managed external network sockets\n" + passtRuntimeRule + "\n" + policy[position:]
	}
	return policy, nil
}

func (m *SetupManager) ensurePasstPolicy(ctx context.Context) error {
	original, err := os.ReadFile(m.target(passtProfilePath))
	// Some distributions do not ship a passt AppArmor profile.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return hostPathError("passt AppArmor profile could not be read", passtProfilePath, err)
	}
	policy, err := passtAppArmorPolicy(string(original))
	if err != nil {
		return hostPathError("passt AppArmor profile could not be updated", passtProfilePath, err)
	}
	if policy != string(original) {
		if err := m.installFile(ctx, "configure passt AppArmor profile", passtProfilePath, []byte(policy), 0644); err != nil {
			return hostPathError("passt AppArmor profile could not be installed", passtProfilePath, err)
		}
	}
	if err := m.appArmor().Reload(ctx, m.target(passtProfilePath)); err != nil {
		return hostPathError("passt AppArmor profile could not be loaded", passtProfilePath, err)
	}
	return nil
}
