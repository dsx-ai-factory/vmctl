// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package bootselection

import (
	"github.com/nvidia-dev/vmctl/internal/domain"
	"strings"
	"testing"
)

func TestReservedBootOptionCompletion(t *testing.T) {
	for _, source := range []string{domain.BootDisk, domain.BootNetwork, domain.BootMedia} {
		for _, lifetime := range []string{domain.BootOnce, domain.BootPersistent} {
			for _, newer := range []bool{false, true} {
				t.Run(source+"/"+lifetime+map[bool]string{false: "/same", true: "/new"}[newer], func(t *testing.T) {
					option := domain.BootOption{Source: source}
					if source == domain.BootMedia {
						option.Media = &domain.MediaBootSelection{MediaID: "media", BMCID: "bmc", SHA256: strings.Repeat("a", 64)}
					}
					m := domain.Machine{BootSetting: &domain.BootSetting{ID: "first", Lifetime: lifetime, Option: option}}
					intent := Reserve(m, "accepted")
					m.BootIntent = &intent
					if newer {
						m.BootSetting = &domain.BootSetting{ID: "second", Lifetime: lifetime, Option: option}
					}
					if err := Complete(&m, "other"); err == nil {
						t.Fatal("superseded worker completed intent")
					}
					if m.BootIntent == nil || m.BootSetting == nil {
						t.Fatal("failed completion mutated selection")
					}
					if err := Complete(&m, "accepted"); err != nil {
						t.Fatal(err)
					}
					if m.BootIntent != nil {
						t.Fatal("completed intent remains armed")
					}
					if (m.BootSetting == nil) != (lifetime == domain.BootOnce && !newer) {
						t.Fatalf("setting after completion = %#v", m.BootSetting)
					}
				})
			}
		}
	}
}

func TestReservationOwnsMediaIdentity(t *testing.T) {
	m := domain.Machine{BootSetting: &domain.BootSetting{ID: "first", Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootMedia, Media: &domain.MediaBootSelection{MediaID: "first"}}}}
	intent := Reserve(m, "accepted")
	m.BootSetting.Option.Media.MediaID = "later"
	if intent.Option.Media.MediaID != "first" {
		t.Fatal("future selection changed reserved attachment")
	}
}

func TestDefaultBootIsNotAnOverride(t *testing.T) {
	intent := Reserve(domain.Machine{}, "accepted")
	if intent.Option.Source != domain.BootDisk || intent.SettingID != "" {
		t.Fatalf("default = %#v", intent)
	}
}
