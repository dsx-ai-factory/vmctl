// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native

import (
	"errors"
	"reflect"

	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// SRIOV declares virtual-function capacity before Attach. The callback creates
// one VF only when the guest enables it. Index is zero based. VF setup must
// declare the PF's hardware geometry with the supplied VF device ID, without
// another SRIOV declaration. VFs borrow the PF's peers and VMD services, whose
// lifetime ends with the PF. Workers start after geometry checks and must stop
// in OnClose. The PF must declare any filesystem requirement needed by its VFs.
// VFs share peer queues; models must coordinate consumption of their traffic.
func (s *Setup) SRIOV(total, deviceID uint16, setup func(*Setup, uint16) error) error {
	if err := s.mutable(); err != nil {
		return err
	}
	if total == 0 || total > 255 || deviceID == 0 || setup == nil || s.vfSetup != nil {
		return setupError("device SR-IOV requires one declaration of 1 to 255 VFs, a device ID and a setup handler")
	}
	s.layout.SRIOV = &device.SRIOV{TotalVFs: total, DeviceID: deviceID}
	s.vfSetup = setup
	return nil
}

func (m *attachedModel) OpenVF(index uint16, dma device.Memory) (device.Model, error) {
	if m.closed || m.layout.SRIOV == nil || !m.Ready() || index >= m.VFCapacity() || m.children[index] != nil {
		return nil, setupError("device virtual function is unavailable or already open")
	}
	vf, err := configureRuntime(m.Port(), m.peers, func(s *Setup) error {
		return m.vfSetup(s, index)
	}, dma, m.vmd)
	if err != nil {
		return nil, err
	}
	expected := m.description()
	expected.PCI.DeviceID = expected.SRIOV.DeviceID
	expected.SRIOV = nil
	expected.DeferredReady = false
	expected.PCIVendorBytes = 0
	expected.PCIVPDBytes = 0
	if !reflect.DeepEqual(vf.description(), expected) {
		return nil, errors.Join(setupError("device virtual function does not match its declared hardware geometry"), vf.Close())
	}
	if vf.filesystem {
		if _, err := m.vmd.FS(); err != nil {
			return nil, errors.Join(err, vf.Close())
		}
	}
	if vf.onAttach != nil {
		if err := vf.onAttach(); err != nil {
			return nil, errors.Join(err, vf.Close())
		}
	}
	if m.children == nil {
		m.children = make(map[uint16]*attachedModel)
	}
	m.children[index] = vf
	vf.parent, vf.vfIndex = m, index
	return vf, nil
}

func openVF(parent *deviceInstance, index uint16, backend device.Memory) (*deviceInstance, error) {
	factory, ok := parent.Model.(device.VFModel)
	if !ok || backend == nil || parent.memory.closed.Load() {
		return nil, setupError("native device requires an SR-IOV-capable model and VF DMA")
	}
	memory := &dmaAccess{backend: backend}
	model, err := factory.OpenVF(index, memory)
	if err == nil && model == nil {
		err = setupError("native device VF factory returned no model")
	}
	if err != nil {
		memory.closed.Store(true)
		if diagnostic.Primary(err) == nil {
			err = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "native device virtual function cannot initialize", Cause: err}
		}
		return nil, err
	}
	return &deviceInstance{Instance: &devicecore.Instance{Model: model}, memory: memory}, nil
}
