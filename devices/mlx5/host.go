// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package mlx5 supplies firmware control and Ethernet PF/VF functions for a
// device with one host attachment and separate DPU client/server attachments.
package mlx5

import (
	"encoding/binary"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/asynclog"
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
	if s.Port() == "host" || s.Port() == "dpu" || s.Port() == "dpu-b" {
		// Real BlueField hardware exposes a second physical port as its own PCI
		// function, not a second port on the first function's PF: dpu-agent's PF
		// enumeration assumes one physical port per function. dpu-b gets the
		// same control-plane machinery as dpu (SFs, host functions, eswitch
		// manager identity) so it presents as a real, independent PF instead of
		// a bare stub — real eswitch-manager checks require a nonzero vport
		// count, which only exists once host functions are configured. It has
		// no packet peer wire, so it always reports link down, like an
		// unplugged cable; that is orthogonal to eswitch/PCI capability.
		return setupClient(s, true)
	}
	if err := s.UseFilesystem(); err != nil {
		return err
	}
	counters, err := profilingStatistics(s)
	if err != nil {
		return err
	}
	router := packet.NewRouter(s.Peers())
	router.SetStatistics(counters)
	parameters, err := control.ParseBootParameters(s.Parameter)
	if err != nil {
		return err
	}
	authority := &firmware.Authority{BootParameters: &parameters}
	var timing *eventTiming
	if debugLogging(s) {
		tl, err := traceLogger(s)
		if err != nil {
			return err
		}
		if tl != nil && debugLogging(s) {
			timing = &eventTiming{logger: tl}
		}
	}
	if err := profilingLifecycle(s, func() error {
		filesystem, err := s.VMD().FS()
		if err != nil {
			return err
		}
		if err := authority.Start(filesystem, router); err != nil {
			return err
		}
		if timing != nil {
			return timing.startPeer(s.Peers())
		}
		return nil
	}, func() error {
		if timing != nil {
			timing.closePeer()
		}
		return authority.Close()
	}, counters); err != nil {
		return err
	}
	if err := s.PCI(device.PCIIdentity{VendorID: 0x1234, DeviceID: 0x11f2, ClassID: 0x0880, Revision: 2}); err != nil {
		return err
	}
	if err := s.BAR(control.BARSize, authority.Read, nil); err != nil {
		return err
	}
	if err := s.EnableDMA(); err != nil {
		return err
	}
	memory, err := s.Host().Memory()
	if err != nil {
		return err
	}
	packets := packet.NewDMABAR(router.Packets(), memory)
	notifier, err := s.OnEvent(func() error {
		if timing != nil {
			defer timing.begin().finish()
		}
		packets.HandleEvents()
		return authority.Check()
	})
	if err != nil {
		return err
	}
	if timing != nil {
		timing.next = notifier
		notifier = timing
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

// SetupDirect exposes two DPU physical-port functions without a server function.
// The primary DPU function owns the shared firmware authority. The separate
// entrypoint preserves the legacy three-attachment package and its ABI.
func SetupDirect(s *native.Setup) error {
	if s.Port() == "dpu" || s.Port() == "dpu-b" {
		if err := s.UseNetwork(); err != nil {
			return err
		}
	}
	return setupClientMode(s, true, true)
}

func setupClient(s *native.Setup, withControl bool) error {
	return setupClientMode(s, withControl, false)
}
func setupClientMode(s *native.Setup, withControl, direct bool) error {
	parameters, err := control.ParseBootParameters(s.Parameter)
	if err != nil {
		return err
	}
	if withControl {
		if err := s.UseFilesystem(); err != nil {
			return err
		}
	}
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
	counters, err := profilingStatistics(s)
	if err != nil {
		return err
	}
	m.SetStatistics(counters)
	var packetClient *packet.Client
	var dispatchFunctions *packet.Functions
	var hostClients []*packet.Client
	var authority *firmware.Authority
	var authorityRouter *packet.Router
	var uplink device.PacketNetwork
	var timing *eventTiming
	var boot firmware.Boot
	if err := profilingLifecycle(s, func() error {
		if withControl {
			filesystem, err := s.VMD().FS()
			if err != nil {
				return err
			}
			notifier, err := s.Host().Notifier()
			if err != nil {
				return err
			}
			if err := boot.Start(filesystem, parameters, s.Port(), notifier); err != nil {
				return err
			}
		}
		if authority != nil {
			filesystem, err := s.VMD().FS()
			if err != nil {
				return err
			}
			if err := authority.Start(filesystem, authorityRouter); err != nil {
				return err
			}
		}
		if direct && (s.Port() == "dpu" || s.Port() == "dpu-b") {
			provider, ok := s.VMD().(device.NetworkProvider)
			if !ok {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device runtime does not support network uplinks"}
			}
			notifier, err := s.Host().Notifier()
			if err != nil {
				return err
			}
			uplink, err = provider.Network(notifier)
			if err != nil {
				return err
			}
			if uplink != nil {
				m.SetPacketLink(uplink)
				if source, ok := uplink.(interface{ PacketStatistics() map[string]uint64 }); ok {
					counters.Observe("network", source.PacketStatistics)
				}
			}
		}
		if timing != nil && debugLogging(s) {
			return timing.startPeer(s.Peers())
		}
		return nil
	}, func() error {
		if timing != nil {
			timing.closePeer()
		}
		if packetClient != nil {
			packetClient.Close()
		}
		for _, client := range hostClients {
			client.Close()
		}
		m.Close()
		if authority != nil {
			return errors.Join(boot.Close(), authority.Close())
		}
		return boot.Close()
	}, counters); err != nil {
		return err
	}
	if err := declareClientHardware(s, m, 0xa2dc, &timing, func() error {
		if err := boot.Check(); err != nil {
			return err
		}
		if authority != nil {
			return authority.Check()
		}
		return nil
	}, func() error {
		if dispatchFunctions != nil {
			dispatchFunctions.Dispatch()
		}
		if uplink != nil {
			select {
			case err := <-uplink.Errors():
				return err
			default:
			}
		}
		return nil
	}); err != nil {
		return err
	}
	reset := m.Reset
	if withControl {
		router := packet.NewRouter(s.Peers())
		router.SetStatistics(counters)
		notifier, err := s.Host().Notifier()
		if err != nil {
			return err
		}
		router.SetNotifier(notifier)
		controlRouter := router
		var controlPeers, managementPeers device.Peers
		if direct && s.Port() == "dpu" {
			authority = &firmware.Authority{BootParameters: &parameters}
			authority.SetNotifier(notifier)
			authorityRouter, controlRouter, err = firmware.LocalAuthority(router, s.Peers(), notifier)
			if err != nil {
				return err
			}
		}
		controlPeers, managementPeers = controlRouter.Control(), controlRouter.Management()
		if direct && s.Port() != "dpu" {
			controlPeers = firmware.AuthorityPeers(controlPeers)
			managementPeers = firmware.AuthorityPeers(managementPeers)
		}
		if s.Port() == "host" {
			m.SetHostPrivilege(func() bool {
				c, ready := boot.Available()
				return ready && c.Mode == control.TrustedHost
			})
		}
		var vpd [control.VPDSize]byte
		var refreshConfiguration func() bool
		if err := s.PCIVPD(control.VPDSize, func(offset uint32) uint32 {
			if refreshConfiguration != nil {
				refreshConfiguration()
			}
			return binary.LittleEndian.Uint32(vpd[offset:])
		}); err != nil {
			return err
		}
		var applied *control.Configuration
		refreshConfiguration = func() bool {
			c, ready := boot.Available()
			if ready && c != applied {
				applied = c
				vpd = c.VPD()
				if s.Port() == "host" {
					m.SetVFLimit(c.Effective.Functions())
					m.SetMAC(c.MAC(0))
				} else {
					physicalMAC := byte(255)
					if direct && s.Port() == "dpu-b" {
						physicalMAC = 254
					}
					m.SetMAC(c.MAC(physicalMAC))
					// Each PF owns an independent FDB; merged eswitch operation
					// is not implemented. Sharing a system-image GUID makes
					// Linux dispatch bridge callbacks to the other PF's FDB.
					// Keep VPD shared and derive stable, distinct switch GUIDs
					// from the persisted 32-bit device ID and attachment port.
					guid := uint64(0x0200000000000000) | uint64(c.DeviceID)
					if s.Port() == "dpu-b" {
						guid |= 1 << 32
					}
					m.SetSwitchManager(guid)
				}
				m.ConfigureHostFunctions(router.HostFunctions(), s.Port() == "dpu" || s.Port() == "dpu-b", c.Mode == control.TrustedHost, c.Effective.Functions(), c.MAC(0))
				for function, client := range hostClients {
					m.SetHostFunctionLink(uint16(function), client)
				}
			}
			return ready
		}
		if s.Port() == "host" {
			m.SetFirmwareReady(refreshConfiguration)
		}
		// Resolve shared identity and parameters from local storage before PCI
		// enumeration. Firmware peer availability never changes boot capacity.
		if err := s.OnReady(refreshConfiguration); err != nil {
			return err
		}
		mailbox, err := control.NewMailbox(s.Port(), controlPeers)
		if err != nil {
			return err
		}
		if err := s.BAR(control.BARSize, mailbox.Read, mailbox.Write); err != nil {
			return err
		}
		if s.Port() == "dpu" || s.Port() == "dpu-b" {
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
		if s.Port() == "dpu" || s.Port() == "dpu-b" {
			if err := declareSFReadMemory(s, m); err != nil {
				return err
			}
		}
		gateway := management.NewGateway(managementPeers)
		if s.Port() == "host" {
			gateway.PrebootRead, gateway.PrebootWrite = m.ReadPreboot, m.WritePreboot
		}
		tl, err := traceLogger(s)
		if err != nil {
			return err
		}
		if tl != nil && debugLogging(s) {
			gateway.Trace = func(b []byte) { tl.Printf("mlx5 management request=%x", b[:min(len(b), 320)]) }
		}
		if err := s.PCIVendorCapability(24, gateway.Read, gateway.Write); err != nil {
			return err
		}
		functions := packet.NewFunctions(router.Packets())
		functions.SetStatistics(counters)
		if s.Port() == "host" {
			functions.SetDispatcher(notifier)
			dispatchFunctions = functions
		}
		if !direct || s.Port() == "host" {
			// Each DPU PF has its own authenticated packet peer identity.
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
		}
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
			if uplink != nil {
				uplink.Reset()
			}
			m.Reset()
			mailbox.Reset()
			gateway.Reset()
			functions.Reset()
			router.Reset()
			if controlRouter != router {
				controlRouter.Reset()
			}
			applied = nil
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
					return closeTraceWriters(vf)
				}); err != nil {
					return err
				}
				if err := declareClientHardware(vf, child, 0x101e, nil); err != nil {
					return err
				}
				if err := vf.ManualPeerEvents(); err != nil {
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
				c, ready := boot.Available()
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
				// OnReady applied this snapshot before sampling capacity. Do not
				// poll again and turn a peer disconnect into zero VFs.
				return applied.Effective.Functions()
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

// traceLogger is controlled by the device's log_level parameter. Files are
// isolated by process and port, so independently booted devices do not mix logs.
func traceLogger(s *native.Setup) (*log.Logger, error) {
	value, _ := s.Parameter("log_level")
	level, err := parseLogLevel(value)
	if err != nil {
		return nil, err
	}
	if level == "off" {
		return nil, nil
	}
	logger, err := traceLoggerAt(filepath.Join(os.TempDir(), "mlx5-trace", strconv.Itoa(os.Getpid())), s.Port())
	if err != nil {
		return nil, err
	}
	registerTraceWriter(s, logger)
	return logger, nil
}

func parseLogLevel(value string) (string, error) {
	switch value {
	case "":
		return "off", nil
	case "off", "error", "debug":
		return value, nil
	default:
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 log level is invalid", Fields: []diagnostic.Field{{Label: "log level", Value: value}}, Hint: "set parameters.log_level to off, error, or debug"}
	}
}

func debugLogging(s *native.Setup) bool {
	value, _ := s.Parameter("log_level")
	return value == "debug"
}

func traceLoggerAt(dir, port string) (*log.Logger, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "cannot create mlx5 log directory", Fields: []diagnostic.Field{{Label: "directory", Value: dir}}, Cause: err}
	}
	path := filepath.Join(dir, "mlx5-trace-"+port+".log")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600) // #nosec G304,G703 -- Directory is host-controlled; port is declared by this device.
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "cannot open mlx5 log file", Fields: []diagnostic.Field{{Label: "log file", Value: path}}, Cause: err}
	}
	return log.New(asynclog.New(f, 4096), "", log.LstdFlags|log.Lmicroseconds), nil
}

func declareClientHardware(s *native.Setup, m *model.Model, deviceID uint16, timingOut **eventTiming, checks ...func() error) error {
	m.CaptureAttachment = s.Port()
	tl, err := traceLogger(s)
	if err != nil {
		return err
	}
	debug := debugLogging(s)
	if tl != nil {
		m.ResourceTrace = tl.Printf
		m.ResourceTraceAll = debug
		m.Trace = func(op, mod uint16, input []byte, outSize int, status byte) {
			if !debug && status == 0 {
				return
			}
			tl.Printf("mlx5 command opcode=%#x modifier=%#x input=%d output=%d status=%#x", op, mod, len(input), outSize, status)
			if status != 0 || op == 0x805 || op == 0x750 {
				tl.Printf("mlx5 request prefix=%x", input[:min(len(input), 384)])
			}
		}
	}
	if err := s.PCI(device.PCIIdentity{VendorID: 0x15b3, DeviceID: deviceID, ClassID: 0x0200}); err != nil {
		return err
	}
	write := func(offset, value uint64, size uint32) {
		if tl != nil && debug {
			started := time.Now()
			defer func() {
				if elapsed := time.Since(started); elapsed >= 10*time.Millisecond {
					tl.Printf("mlx5 bar-write pid=%d offset=%#x service_us=%d", os.Getpid(), offset, elapsed.Microseconds())
				}
			}()
		}
		if err := m.Write(offset, value, size); err != nil {
			// Recoverable guest DMA failure: the command gets a delivery error
			// when possible, and the driver owns recovery/reset policy.
			log.Printf("warning: %v", err)
		}
	}
	if err := s.BAR(model.BARSize, m.Read, write); err != nil {
		return err
	}
	var timing *eventTiming
	if tl != nil && debug {
		timing = &eventTiming{logger: tl}
		if timingOut != nil {
			*timingOut = timing
		}
	}
	notifier, err := s.OnEvent(func() error {
		if timing != nil {
			defer timing.begin().finish()
		}
		for _, check := range checks {
			if err := check(); err != nil {
				return err
			}
		}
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
	if timing != nil {
		timing.next = notifier
		notifier = timing
	}
	m.SetNotifier(notifier)
	if err := s.MSIXWords(model.MSIXVectors, m.MSIXPendingWord); err != nil {
		return err
	}
	return nil
}
