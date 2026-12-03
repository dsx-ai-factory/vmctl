// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package host

import (
	"context"
	"fmt"
	"os/user"
	"strconv"
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/memlock"
)

func (m *SetupManager) setupMemlock(ctx context.Context, uid int, value string, apply bool) error {
	limit, bytes, err := memlock.Parse(value)
	if err != nil {
		return err
	}
	if limit == "" {
		return nil
	}
	lookup := m.LookupUserID
	if lookup == nil {
		lookup = user.LookupId
	}
	account, err := lookup(strconv.Itoa(uid))
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeNotFound, Summary: "locked-memory account cannot be resolved", Fields: []diagnostic.Field{{Label: "user ID", Value: strconv.Itoa(uid)}}, Cause: err}
	}
	if account == nil || account.Username == "" || strings.ContainsAny(account.Username, " \t\r\n#@*\\") || strings.HasPrefix(account.Username, "%") {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "locked-memory account name is unsafe", Fields: []diagnostic.Field{{Label: "user ID", Value: strconv.Itoa(uid)}}}
	}
	pam := "unlimited"
	if limit != "infinity" {
		pam = strconv.FormatUint(bytes/1024, 10)
	}
	files := []struct{ path, data string }{
		{fmt.Sprintf("/etc/systemd/system/user@%d.service.d/90-vm-memlock.conf", uid), "# Managed by vm host setup.\n[Service]\nLimitMEMLOCK=" + limit + "\n"},
		{fmt.Sprintf("/etc/security/limits.d/90-vm-memlock-%d.conf", uid), "# Managed by vm host setup.\n" + account.Username + " - memlock " + pam + "\n"},
		{memlock.ConfigPath(uid), limit + "\n"},
	}
	for _, file := range files {
		if err := m.write("Locked-memory configuration: %s\n%s", file.path, file.data); err != nil {
			return err
		}
		if apply {
			if err := m.installFile(ctx, "install locked-memory configuration", file.path, []byte(file.data), 0o644); err != nil {
				return hostPathError("locked-memory configuration could not be installed", file.path, err)
			}
		}
	}
	if apply {
		return m.write("Locked-memory allowance installed for %s (UID %d): %s\nReboot the host, then run 'vm setup' as that user to render and activate the daemon limit. Existing processes retain their old limits until restarted.\n", account.Username, uid, limit)
	}
	return nil
}
