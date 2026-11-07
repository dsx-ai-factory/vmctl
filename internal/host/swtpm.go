// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package host

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const swtpmProfilePath = "/etc/apparmor.d/usr.bin.swtpm"
const swtpmLocalPolicyPath = "/etc/apparmor.d/local/usr.bin.swtpm"
const swtpmRuntimeRule = "owner /run/user/[0-9]*/vm/*/*/{swtpm.log,swtpm.pid,swtpm.sock} rw,"

var swtpmProfileHeader = regexp.MustCompile(`(?m)^profile swtpm /usr/bin/swtpm(?: flags=\([^)]*\))? \{\s*$`)
var swtpmLocalInclude = regexp.MustCompile(`(?m)^\s*#?include(?:\s+if\s+exists)?\s+<local/usr\.bin\.swtpm>\s*$`)

func validateSwtpmProfile(profile string) error {
	if !swtpmProfileHeader.MatchString(profile) || !swtpmLocalInclude.MatchString(profile) {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "swtpm AppArmor profile is not supported",
			Fields: []diagnostic.Field{{Label: "expected profile", Value: swtpmProfilePath}, {Label: "required include", Value: "local/usr.bin.swtpm"}},
			Hint:   "restore the packaged swtpm AppArmor profile and retry host setup",
		}
	}
	return nil
}

func hasSwtpmRuntimeRule(policy string) bool {
	for _, line := range strings.Split(policy, "\n") {
		if strings.TrimSpace(line) == swtpmRuntimeRule {
			return true
		}
	}
	return false
}

func (m *SetupManager) ensureSwtpmPolicy(ctx context.Context) error {
	profile, err := os.ReadFile(m.target(swtpmProfilePath))
	// A distribution without this confinement profile needs no override.
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return hostPathError("swtpm AppArmor profile could not be read", swtpmProfilePath, err)
	}
	if err := validateSwtpmProfile(string(profile)); err != nil {
		return err
	}
	local, err := os.ReadFile(m.target(swtpmLocalPolicyPath))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return hostPathError("swtpm AppArmor local policy could not be read", swtpmLocalPolicyPath, err)
	}
	if !hasSwtpmRuntimeRule(string(local)) {
		policy := string(local)
		if policy != "" && !strings.HasSuffix(policy, "\n") {
			policy += "\n"
		}
		policy += "\n# vm: managed TPM runtime files\n" + swtpmRuntimeRule + "\n"
		if err := m.installFile(ctx, "configure swtpm AppArmor local policy", swtpmLocalPolicyPath, []byte(policy), 0o644); err != nil {
			return hostPathError("swtpm AppArmor local policy could not be installed", swtpmLocalPolicyPath, err)
		}
	}
	// Reload even when the file already matches: a previous setup may have
	// written the policy but failed before the kernel accepted it.
	if err := m.appArmor().Reload(ctx, m.target(swtpmProfilePath)); err != nil {
		return hostPathError("swtpm AppArmor profile could not be loaded", swtpmProfilePath, err)
	}
	return nil
}

// This checks the installed policy, not the kernel's loaded policy (whose
// inspection may require root). Host setup always reloads the profile.
func (i Inspector) swtpmPolicyCheck() (Check, error) {
	check := Check{Name: "swtpm-apparmor", OK: true, Detail: "no packaged swtpm AppArmor profile"}
	profile, err := i.ReadFile(swtpmProfilePath)
	if errors.Is(err, os.ErrNotExist) {
		return check, nil
	}
	if err != nil {
		return Check{}, hostPathError("swtpm AppArmor profile could not be inspected", swtpmProfilePath, err)
	}
	check.Required = true
	if err := validateSwtpmProfile(string(profile)); err != nil {
		return Check{}, err
	}
	local, err := i.ReadFile(swtpmLocalPolicyPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Check{}, hostPathError("swtpm AppArmor local policy could not be inspected", swtpmLocalPolicyPath, err)
	}
	check.OK = hasSwtpmRuntimeRule(string(local))
	check.Detail = "vmctl runtime permissions configured in " + swtpmLocalPolicyPath
	if !check.OK {
		check.Detail = "vmctl runtime permissions missing; run 'sudo vm host setup --apply'"
	}
	return check, nil
}
