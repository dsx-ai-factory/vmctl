// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bootselection

import (
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

// ValidateOption validates the public option independently of runtime state.
func ValidateOption(option domain.BootOption) error {
	switch option.Source {
	case domain.BootDisk, domain.BootNetwork:
		if option.Media == nil && option.DeviceMedia == nil {
			return nil
		}
	case domain.BootMedia:
		if option.DeviceMedia == nil && option.Media != nil && option.Media.MediaID != "" && option.Media.BMCID != "" && len(option.Media.SHA256) == 64 {
			for _, c := range option.Media.SHA256 {
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
					return invalidOption()
				}
			}
			return nil
		}
	case domain.BootDeviceMedia:
		if option.Media == nil && option.DeviceMedia != nil {
			return ValidateDeviceMedia(*option.DeviceMedia)
		}
	}
	return invalidOption()
}

func invalidOption() error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "boot option is invalid", Hint: "select disk, network, or an owned media attachment with its immutable content identity"}
}

func ValidateSetting(setting domain.BootSetting) error {
	if setting.ID == "" || setting.Lifetime != domain.BootOnce && setting.Lifetime != domain.BootPersistent {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "boot setting identity or lifetime is invalid", Hint: "provide a selection identity and a once or persistent lifetime"}
	}
	if setting.Option.DeviceMedia != nil && setting.Lifetime != domain.BootOnce {
		return invalidOption()
	}
	return ValidateOption(setting.Option)
}

// Reserve snapshots selection. With no override, disk is the default source;
// firmware remains responsible for fallback when no primary disk is available.
func Reserve(machine domain.Machine, intentID string) domain.BootIntent {
	intent := domain.BootIntent{ID: intentID, Option: domain.BootOption{Source: domain.BootDisk}, Lifetime: domain.BootPersistent}
	if machine.BootSetting != nil {
		intent.SettingID = machine.BootSetting.ID
		intent.Option = machine.BootSetting.Option
		intent.Lifetime = machine.BootSetting.Lifetime
		if intent.Option.DeviceMedia != nil {
			media := *intent.Option.DeviceMedia
			intent.Option.DeviceMedia = &media
		}
		if intent.Option.Media != nil {
			media := *intent.Option.Media
			intent.Option.Media = &media
		}
	}
	return intent
}

// Complete must run inside the same transaction as the runtime running commit.
func Complete(machine *domain.Machine, intentID string) error {
	if machine.BootIntent == nil || machine.BootIntent.ID != intentID {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "accepted boot intent changed before completion"}
	}
	if machine.BootIntent.Lifetime == domain.BootOnce && machine.BootSetting != nil && machine.BootSetting.ID == machine.BootIntent.SettingID {
		machine.BootSetting = nil
	}
	machine.BootIntent = nil
	return nil
}

func ValidateDeviceMedia(m domain.DeviceBootSelection) error {
	if m.ID == "" || m.ID == "." || m.ID == ".." || filepath.Base(m.ID) != m.ID || strings.ContainsAny(m.ID, "\\\x00") || m.DeviceID == "" || m.Port == "" || m.BindingID == "" || m.Epoch == "" || m.SizeBytes <= 0 || m.SizeBytes > 4<<30 || len(m.SHA256) != 64 {
		return invalidOption()
	}
	for _, c := range m.SHA256 {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return invalidOption()
		}
	}
	return nil
}
