// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	vmbackend "github.com/nvidia-dev/vmctl/internal/backend"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func mediaBootMachine() domain.Machine {
	selection := &domain.MediaBootSelection{MediaID: "installer", SHA256: strings.Repeat("a", 64), BMCID: "bmc"}
	return domain.Machine{ID: "target", Name: "node", DiskPath: "/root.qcow2", BootOnceNetwork: true,
		BootSetting: &domain.BootSetting{ID: "media", Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootMedia, Media: selection}}, Volumes: []domain.VolumeAttachment{{VolumeID: "installer", Path: "/media.raw", Type: domain.VolumeTypeMedia,
			ReadOnly: true, OwnerBMCID: "bmc", OwnerTargetID: "target", ContentSHA256: selection.SHA256}}}
}

func TestMediaBootAdapterPreservesPersistentPolicyAndExactID(t *testing.T) {
	machine := mediaBootMachine()
	request := startRequest(machine, domain.NetworkAttachment{AllowEgress: true}, vmbackend.StartOptions{})
	if request.BootOnceNetwork || request.BootOnceVolumeID != "installer" || request.Volumes[0].ID != "installer" || !request.Volumes[0].ReadOnly || !request.Volumes[0].Media ||
		request.Volumes[0].Serial != domain.MediaVolumeSerial("bmc", "target") {
		t.Fatalf("request = %#v", request)
	}
	if !machine.BootOnceNetwork {
		t.Fatal("persistent policy changed")
	}
	machine.BootSetting = nil
	normal := startRequest(machine, domain.NetworkAttachment{AllowEgress: true}, vmbackend.StartOptions{})
	if normal.BootOnceNetwork || normal.BootOnceVolumeID != "" {
		t.Fatalf("normal policy = %#v", normal)
	}
	machine.BootSetting = testNetworkSetting(true)
	network := startRequest(machine, domain.NetworkAttachment{AllowEgress: true}, vmbackend.StartOptions{})
	if !network.BootOnceNetwork || network.BootOnceVolumeID != "" {
		t.Fatalf("explicit network request = %#v", network)
	}
}

func TestMediaBootAdapterRequiresGateAndKeepsFailureCause(t *testing.T) {
	machine := mediaBootMachine()
	client := qemudry.New(t.TempDir())
	backend := NewWithClient(client)
	if _, err := backend.Start(t.Context(), machine, domain.NetworkAttachment{}, vmbackend.StartOptions{}); err == nil || err.Error() != "media boot requires a durable execution gate" {
		t.Fatalf("missing gate = %v", err)
	}
	failure := errors.New("commit failure")
	_, err := backend.StartWithBootGate(t.Context(), machine, domain.NetworkAttachment{}, vmbackend.StartOptions{}, func(context.Context) error { return failure })
	if !errors.Is(err, failure) {
		t.Fatalf("gate cause lost: %v", err)
	}
	if len(client.Machines()) != 0 {
		t.Fatal("dry runtime executed after failed gate")
	}
	client.AddFault(qemudry.Fault{Operation: toolqemu.OperationStart, Occurrence: 2, Point: qemudry.AfterEffect, Err: failure})
	_, err = backend.StartWithBootGate(t.Context(), machine, domain.NetworkAttachment{}, vmbackend.StartOptions{}, func(context.Context) error { return nil })
	if !errors.Is(err, failure) {
		t.Fatalf("uncertain launch was treated as success: %v", err)
	}
}

func TestDeviceBootAdapterUsesManagedOneTimeMedia(t *testing.T) {
	selection := &domain.MediaBootSelection{MediaID: "device-media", OwnerDevice: &domain.DeviceMediaOwner{DeviceID: "board", Port: "chip", BindingID: "binding", Epoch: "epoch"}, SizeBytes: 512, SHA256: strings.Repeat("a", 64)}
	machine := domain.Machine{ID: "target", DiskPath: "/root.qcow2", BootIntent: &domain.BootIntent{ID: "intent", Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootMedia, Media: selection}}}
	volume := domain.Volume{ID: selection.MediaID, Type: domain.VolumeTypeMedia, Path: "/state/volumes/device-media/disk.raw", OwnerTargetID: "target", OwnerDevice: selection.OwnerDevice, ContentSHA256: selection.SHA256, SizeBytes: selection.SizeBytes}
	attached := volume.BootAttachment()
	options := vmbackend.StartOptions{BootMedia: &attached}
	request := startRequest(machine, domain.NetworkAttachment{}, options)
	if request.BootOnceVolumeID != selection.MediaID || request.BootOnceNetwork || len(request.Volumes) != 1 || !request.Volumes[0].ReadOnly || request.Volumes[0].Path != options.BootMedia.Path {
		t.Fatalf("request=%+v", request)
	}
	client := qemudry.New(t.TempDir())
	backend := NewWithClient(client)
	if _, err := backend.Start(t.Context(), machine, domain.NetworkAttachment{}, options); err == nil || err.Error() != "media boot requires a durable execution gate" {
		t.Fatalf("ungated boot=%v", err)
	}
	machine.BootIntent = nil
	normal := startRequest(machine, domain.NetworkAttachment{}, options)
	if normal.BootOnceVolumeID != "" || len(normal.Volumes) != 0 {
		t.Fatal("device media leaked into ordinary disk boot")
	}
}

func TestMediaBootAttachmentOrderingSurvivesRecovery(t *testing.T) {
	for _, ownerKind := range []string{"bmc", "device"} {
		t.Run(ownerKind, func(t *testing.T) {
			machine := mediaBootMachine()
			data := domain.VolumeAttachment{VolumeID: "data", Type: domain.VolumeTypeData, Path: "/data.raw"}
			attached := machine.Volumes[0]
			machine.Volumes = append([]domain.VolumeAttachment{data}, machine.Volumes...)
			selectedIndex := 1
			serial := domain.MediaVolumeSerial("bmc", "target")
			if ownerKind == "device" {
				owner := &domain.DeviceMediaOwner{DeviceID: "board", Port: "chip", BindingID: "binding", Epoch: "epoch"}
				machine.BootSetting.Option.Media.BMCID = ""
				machine.BootSetting.Option.Media.OwnerDevice = owner
				machine.BootSetting.Option.Media.SizeBytes = 512
				attached.OwnerBMCID, attached.OwnerDevice, attached.SizeBytes = "", owner, 512
				machine.Volumes = machine.Volumes[:1]
				selectedIndex = 0
				serial = domain.VolumeSerial(attached.VolumeID)
			}
			original := append([]domain.VolumeAttachment(nil), machine.Volumes...)
			request := startRequest(machine, domain.NetworkAttachment{}, vmbackend.StartOptions{BootMedia: &attached})
			if len(request.Volumes) != 2 || request.Volumes[selectedIndex].ID != attached.VolumeID || request.Volumes[selectedIndex].Serial != serial || request.Volumes[1-selectedIndex].ID != "data" {
				t.Fatalf("boot changed runtime slots: %+v", request.Volumes)
			}
			if !reflect.DeepEqual(machine.Volumes, original) {
				t.Fatal("transient attachment changed persistent volumes")
			}
		})
	}
}
