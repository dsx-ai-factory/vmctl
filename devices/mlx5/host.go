// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package mlx5 supplies firmware control and Ethernet PF/VF functions for a
// device with one host attachment and separate DPU client/server attachments.
package mlx5

import (
	"encoding/binary"
	"log"
	"os"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/devices/mlx5/model"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"github.com/nvidia-dev/vmctl/pkg/device/native"
)

// SetupHost declares an isolated BlueField-2 PF for native command tests.
// Production packet transport and SR-IOV are installed by Setup.
func SetupHost(s *native.Setup) error {
	return setupClient(s, false)
}

// Setup declares a standalone client or server attachment. Clients retain the
// mlx5 BAR0 contract and add a separate control BAR1; the server has only the
// configuration snapshot BAR0, packet BAR1 and reserved BAR2. Attachment names
// are authenticated transport roles.
func Setup(s *native.Setup) error {
	if s.Port() == "host" || s.Port() == "dpu" {
		return setupClient(s, true)
	}
	if s.Port() == "dpu-b" {
		// Real BlueField hardware exposes a second physical port as its own PCI
		// function, not a second port on the first function's PF: dpu-agent's PF
		// enumeration assumes one physical port per function. This function has
		// no peer wire, so it always reports link down, like an unplugged cable.
		return setupClient(s, false)
	}
	if err := s.UseFilesystem(); err != nil {
		return err
	}
	counters := profilingStatistics()
	router := packet.NewRouter(s.Peers())
	router.SetStatistics(counters)
	authority := &firmware.Authority{}
	if err := profilingLifecycle(s, func() error {
		filesystem, err := s.VMD().FS()
		if err != nil {
			return err
		}
		return authority.Start(filesystem, router)
	}, authority.Close, counters); err != nil {
		return err
	}
	if err := s.PCI(device.PCIIdentity{VendorID: 0x1234, DeviceID: 0x11f2, ClassID: 0x0880, Revision: 2}); err != nil {
		return err
	}
	if err := s.BAR(control.BARSize, authority.Read, nil); err != nil {
		return err
	}
	packets := packet.NewBAR(router.Packets())
	notifier, err := s.OnEvent(func() error { packets.HandleEvents(); return nil })
	if err != nil {
		return err
	}
	router.SetNotifier(notifier)
	authority.SetNotifier(notifier)
	if err := s.INTx(packets.IRQ); err != nil {
		return err
	}
	if err := s.BAR(packet.BARSize, packets.Read, packets.Write); err != nil {
		return err
	}
	// Keep the reserved management BAR geometry; state authority is in-device.
	if err := s.BAR(management.BARSize, func(uint64, uint32) uint64 { return 0 }, nil); err != nil {
		return err
	}
	if err := s.OnReset(func() { packets.Reset(); router.Reset() }); err != nil {
		return err
	}
	return s.Attach()
}

func setupClient(s *native.Setup, withControl bool) error {
	if err := s.EnableDMA(); err != nil {
		return err
	}
	memory, err := s.Host().Memory()
	if err != nil {
		return err
	}
	m, err := model.New(memory)
	if err != nil {
		return err
	}
	counters := profilingStatistics()
	m.SetStatistics(counters)
	var packetClient *packet.Client
	var hostClients []*packet.Client
	if err := profilingLifecycle(s, func() error { return nil }, func() error {
		if packetClient != nil {
			packetClient.Close()
		}
		for _, client := range hostClients {
			client.Close()
		}
		m.Close()
		return nil
	}, counters); err != nil {
		return err
	}
	if err := declareClientHardware(s, m, 0xa2d6); err != nil {
		return err
	}
	reset := m.Reset
	if !withControl && s.Port() == "dpu-b" {
		// mlxprivhost et al. identify BlueField hardware by reading a chip
		// device-ID register (0xf0014, e.g. 0x214 for BlueField-2) through the
		// PCI vendor-specific capability, not through PCI vendor:device ID or
		// any embedded-CPU signal. Reproduced live: without this capability,
		// mlx5_core's own probe fails first ("mlx5_pci_vsc_init: Failed to get
		// valid vendor specific ID"), before mlxprivhost ever runs.
		gateway := management.NewGateway(s.Peers())
		if err := s.PCIVendorCapability(24, gateway.Read, gateway.Write); err != nil {
			return err
		}
		reset = func() { m.Reset(); gateway.Reset() }
	}
	if withControl {
		router := packet.NewRouter(s.Peers())
		router.SetStatistics(counters)
		notifier, err := s.Host().Notifier()
		if err != nil {
			return err
		}
		router.SetNotifier(notifier)
		configuration := firmware.NewClient(router.Configuration(), s.Port() == "host")
		if s.Port() == "host" {
			m.SetHostPrivilege(configuration.Trusted)
		}
		var vpd [control.VPDSize]byte
		if err := s.PCIVPD(control.VPDSize, func(offset uint32) uint32 {
			return binary.LittleEndian.Uint32(vpd[offset:])
		}); err != nil {
			return err
		}
		if err := s.OnReady(func() bool {
			c, ready := configuration.Poll()
			if ready {
				vpd = c.VPD()
				if s.Port() == "host" {
					m.SetVFLimit(c.Effective.Functions())
					m.SetMAC(c.MAC(0))
				} else {
					m.SetMAC(c.MAC(255))
					// A locally assigned GUID derives from the persisted device ID.
					m.SetSwitchManager(0x0200000000000000 | uint64(c.DeviceID))
				}
				m.ConfigureHostFunctions(router.HostFunctions(), s.Port() == "dpu", c.Mode == control.TrustedHost, c.Effective.Functions(), c.MAC(0))
				for function, client := range hostClients {
					m.SetHostFunctionLink(uint16(function), client)
				}
			}
			return ready
		}); err != nil {
			return err
		}
		mailbox, err := control.NewMailbox(s.Port(), router.Control())
		if err != nil {
			return err
		}
		if err := s.BAR(control.BARSize, mailbox.Read, mailbox.Write); err != nil {
			return err
		}
		if s.Port() == "dpu" {
			if err := m.DeclareSFs(); err != nil {
				return err
			}
			if err := s.BAR(model.SFBARSize, m.ReadSF, func(offset, value uint64, size uint32) {
				if err := m.WriteSF(offset, value, size); err != nil {
					log.Printf("warning: %v", err)
				}
			}); err != nil {
				return err
			}
		}
		gateway := management.NewGateway(router.Management())
		if os.Getenv("VM_MLX5_TRACE") == "1" {
			gateway.Trace = func(b []byte) { log.Printf("mlx5 management request=%x", b[:min(len(b), 320)]) }
		}
		if err := s.PCIVendorCapability(24, gateway.Read, gateway.Write); err != nil {
			return err
		}
		functions := packet.NewFunctions(router.Packets())
		functions.SetStatistics(counters)
		role := "server"
		if s.Port() == "host" {
			role = "dpu"
		}
		packetClient, err = functions.OpenPeer(0, 0, role)
		if err != nil {
			return err
		}
		functions.SetNotifier(0, notifier)
		m.SetPacketLink(packetClient)
		if s.Port() == "dpu" {
			for function := uint16(0); function <= model.MaxVFs; function++ {
				client, err := functions.OpenPeer(function+1, function, "host")
				if err != nil {
					return err
				}
				hostClients = append(hostClients, client)
				functions.SetNotifier(function+1, notifier)
			}
		}
		reset = func() {
			m.Reset()
			mailbox.Reset()
			gateway.Reset()
			functions.Reset()
			router.Reset()
			configuration.Reset()
			vpd = [control.VPDSize]byte{}
		}
		if s.Port() == "host" {
			if err := m.DeclareVFs(model.MaxVFs); err != nil {
				return err
			}
			if err := s.SRIOV(model.MaxVFs, 0x101e, func(vf *native.Setup, index uint16) error {
				if err := vf.EnableDMA(); err != nil {
					return err
				}
				memory, err := vf.Host().Memory()
				if err != nil {
					return err
				}
				child, err := m.NewVF(index, memory)
				if err != nil {
					return err
				}
				var client *packet.Client
				if err := vf.OnClose(func() error {
					if client != nil {
						client.Close()
					}
					child.Close()
					return nil
				}); err != nil {
					return err
				}
				if err := declareClientHardware(vf, child, 0x101e); err != nil {
					return err
				}
				// VFs preserve BAR geometry but cannot issue PF management requests.
				if err := vf.BAR(control.BARSize, func(uint64, uint32) uint64 { return 0 }, nil); err != nil {
					return err
				}
				client, err = functions.OpenPeer(index+1, index+1, "dpu")
				if err != nil {
					return err
				}
				childNotifier, err := vf.Host().Notifier()
				if err != nil {
					return err
				}
				functions.SetNotifier(index+1, childNotifier)
				child.SetPacketLink(client)
				c, ready := configuration.Poll()
				if !ready {
					return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 VF opened before device identity is ready"}
				}
				child.SetMAC(c.MAC(byte((index + 1) & 0xff)))
				if err := vf.OnReset(func() { child.Reset(); functions.Discard(index + 1) }); err != nil {
					return err
				}
				return vf.Attach()
			}); err != nil {
				return err
			}
			if err := s.VFCapacity(func() uint16 {
				c, ready := configuration.Poll()
				if !ready {
					return 0
				}
				return c.Effective.Functions()
			}); err != nil {
				return err
			}
		}
	}
	if err := s.OnReset(reset); err != nil {
		return err
	}
	return s.Attach()
}

func declareClientHardware(s *native.Setup, m *model.Model, deviceID uint16) error {
	if os.Getenv("VM_MLX5_TRACE") == "1" {
		m.Trace = func(op, mod uint16, input []byte, outSize int, status byte) {
			log.Printf("mlx5 command opcode=%#x modifier=%#x input=%d output=%d status=%#x", op, mod, len(input), outSize, status)
			if status != 0 || op == 0x805 || op == 0x750 {
				log.Printf("mlx5 request prefix=%x", input[:min(len(input), 384)])
			}
		}
	}
	if err := s.PCI(device.PCIIdentity{VendorID: 0x15b3, DeviceID: deviceID, ClassID: 0x0200}); err != nil {
		return err
	}
	write := func(offset, value uint64, size uint32) {
		if err := m.Write(offset, value, size); err != nil {
			// Recoverable guest DMA failure: the command gets a delivery error
			// when possible, and the driver owns recovery/reset policy.
			log.Printf("warning: %v", err)
		}
	}
	if err := s.BAR(model.BARSize, m.Read, write); err != nil {
		return err
	}
	notifier, err := s.OnEvent(func() error {
		if err := m.HandleEvents(); err != nil {
			// The affected queue has entered its guest-visible error state.
			// Driver recovery owns that queue; other queues keep forwarding.
			log.Printf("warning: %v", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	m.SetNotifier(notifier)
	if err := s.MSIX(model.MSIXVectors, m.MSIXPending); err != nil {
		return err
	}
	return nil
}
