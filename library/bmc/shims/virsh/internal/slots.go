// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package virsh

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// OSMediaTarget is bmc-mock's operating-system virtual CD ("Cd"); ConfigMediaTarget
// is its configuration CD ("ConfigCd"). A BMC can insert one medium into each.
const OSMediaTarget = "sdb"

var mediaTargetSerial = map[string]string{OSMediaTarget: "Cd", ConfigMediaTarget: configMediaSerial}

// defaultMediaSlotsFile records which vm media ID backs each bmc-mock target.
// Inserted media outlive the BMC container, so the record lives in the guest
// directory run-bmc-mock mounts into every container it creates.
const defaultMediaSlotsFile = "/var/lib/vm-bmc-virsh/media-slots.json"

type mediaSlots map[string]string

func validMediaTarget(target string) bool {
	_, ok := mediaTargetSerial[target]
	return ok
}

func (c Client) mediaSlotsFile() string {
	if c.MediaSlotsPath != "" {
		return c.MediaSlotsPath
	}
	return defaultMediaSlotsFile
}

// loadMediaSlots reads the target record. A missing record means no medium has
// been inserted through a target since the record was created.
func loadMediaSlots(path string) (mediaSlots, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the shim's own record path, fixed by the Client
	if errors.Is(err, os.ErrNotExist) {
		return mediaSlots{}, nil
	}
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media targets cannot be read",
			Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	slots := mediaSlots{}
	if err := json.Unmarshal(data, &slots); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media target record is invalid",
			Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	for target := range slots {
		if !validMediaTarget(target) {
			delete(slots, target)
		}
	}
	return slots, nil
}

func (s mediaSlots) save(path string) error {
	data, err := json.Marshal(s)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media targets cannot be encoded", Cause: err}
	}
	pending := path + ".pending"
	if err := os.WriteFile(pending, data, 0o600); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media targets cannot be saved",
			Fields: []diagnostic.Field{{Label: "expected path", Value: pending}}, Cause: err}
	}
	if err := os.Rename(pending, path); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC virtual media targets cannot be saved",
			Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Cause: err}
	}
	return nil
}

// targetFor returns the bmc-mock target recorded for a media ID. Unrecorded media
// (inserted before OS media support, or before the record moved out of the
// container) are the configuration target's, which was the only target before.
func (s mediaSlots) targetFor(mediaID string) string {
	for target, id := range s {
		if id == mediaID {
			return target
		}
	}
	return ConfigMediaTarget
}

// removable selects the media to remove for a target: those that targetFor
// assigns to it. The other target's medium is never touched.
func (s mediaSlots) removable(target string, media []mediaDevice) []mediaDevice {
	var selected []mediaDevice
	for _, device := range media {
		if s.targetFor(device.ID) == target {
			selected = append(selected, device)
		}
	}
	return selected
}
