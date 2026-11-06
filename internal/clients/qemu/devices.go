// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/deviceipc"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"golang.org/x/sys/unix"
)

type NativeDevice struct {
	Parameters          map[string]string
	NetworkFile         *os.File
	NetworkRequired     bool
	NetworkFD           int
	PCIAddress          string
	Daemon              *deviceipc.Configuration
	Filesystem          bool
	FilesystemDirectory string
	Library             string
	Interface           device.PCIInterface
	Configuration       transport.Configuration
}

func nativeConfigName(index int) string { return "device-" + strconv.Itoa(index) + ".json" }

func removeDeviceConfigurations(directory *os.File, path string, count int) error {
	var result error
	for i := 0; i < count; i++ {
		result = errors.Join(result, removeRuntimeArtifact(directory, path, nativeConfigName(i), "device launch configuration"))
	}
	return result
}

func nativeDeviceArguments(request StartRequest, runtime Runtime, isa, machine string) ([]string, error) {
	if len(request.Devices) == 0 {
		return nil, nil
	}
	board := strings.Split(machine, ",")[0]
	if !((isa == "x86_64" && board == "q35") || (isa == "aarch64" && board == "virt")) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI devices require x86_64 q35 or aarch64 virt guests"}
	}
	addresses := make([]string, len(request.Devices))
	for i, d := range request.Devices {
		addresses[i] = d.PCIAddress
	}
	buses, err := domain.NativePCIBuses(addresses)
	if err != nil {
		return nil, err
	}
	slots := nativeDeviceSlots(request, isa)
	if buses == nil && len(request.Devices) > len(slots) {
		return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI device capacity is exhausted",
			Fields: []diagnostic.Field{{Label: "requested attachments", Value: strconv.Itoa(len(request.Devices))}, {Label: "available slots", Value: strconv.Itoa(len(slots))}, {Label: "PCI slot range", Value: "0x12 through 0x1e"}},
			Hint:   "reduce native device attachments or directly attached NICs"}
	}
	var args []string
	if buses != nil {
		if err := validateExplicitNativeSlots(request, isa); err != nil {
			return nil, err
		}
		// Reserve every downstream bus, including gaps. Firmware enumerates
		// these root ports before NIC ports in ascending PCI function order.
		// Keep the default bus reservation: an explicit zero makes SeaBIOS
		// emit invalid subordinate bus numbers, which Linux then renumbers.
		for bus := 1; bus <= domain.MaximumNativeDeviceAttachments; bus++ {
			args = append(args, "-device", fmt.Sprintf("pcie-root-port,id=vm-native-bus-%d,chassis=%d,slot=%d,bus=pcie.0,addr=0x%x.%d,multifunction=on", bus, 32+bus, 17+bus, 0x10+(bus-1)/8, (bus-1)%8))
		}
	}
	order := make([]int, len(request.Devices))
	functions := make([]int, len(request.Devices))
	counts := make(map[int]int)
	for i, d := range request.Devices {
		order[i] = i
		if buses != nil {
			counts[buses[i]]++
		}
		if d.PCIAddress != "" {
			functions[i] = int(d.PCIAddress[11] - '0')
		}
	}
	if buses != nil {
		sort.SliceStable(order, func(i, j int) bool {
			a, b := order[i], order[j]
			if buses[a] != buses[b] {
				return buses[a] < buses[b]
			}
			return functions[a] < functions[b]
		})
	}
	// Reserve slot zero for PFs; shared-bus VFs occupy disjoint ranges above it.
	nextVF := make(map[int]int)
	for _, i := range order {
		d := request.Devices[i]
		if d.NetworkRequired && d.NetworkFile == nil {
			return nil, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "device network descriptor is missing"}
		}
		if !filepath.IsAbs(d.Library) {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI device configuration is invalid"}
		}
		if err := deviceartifact.ValidatePCIInterface(d.Interface); err != nil {
			return nil, err
		}
		// QEMU's key/value parser escapes a literal comma by doubling it.
		escape := func(s string) string { return strings.ReplaceAll(s, ",", ",,") }
		config := filepath.Join(filepath.Dir(runtime.PIDFile), nativeConfigName(i))
		suffix := ""
		if i != 0 {
			suffix = "-" + strconv.Itoa(i)
		}
		port := "vm-native-port" + suffix
		if buses != nil {
			port = fmt.Sprintf("vm-native-bus-%d", buses[i])
		}
		pci := d.Interface.PCI
		addr := "0"
		if functions[i] != 0 {
			addr = fmt.Sprintf("0.%d", functions[i])
		}
		frontend := fmt.Sprintf("vmctl-pci,id=vm-native-device%s,bus=%s,addr=%s,library=%s,config=%s,vendor-id=%d,device-id=%d,class-id=%d,revision=%d", suffix, port, addr, escape(d.Library), escape(config), pci.VendorID, pci.DeviceID, pci.ClassID, pci.Revision)
		shared := buses != nil && counts[buses[i]] > 1
		if shared {
			frontend += ",multifunction=on"
		}
		for bar, size := range d.Interface.BARs {
			frontend += fmt.Sprintf(",bar%d-size=%d", bar, size)
		}
		if d.Interface.BAR64Mask != 0 {
			frontend += fmt.Sprintf(",bar64-mask=%d", d.Interface.BAR64Mask)
		}
		if d.Interface.NoINTx {
			frontend += ",no-intx=on"
		}
		if d.Interface.Events {
			frontend += ",events=on"
		}
		if d.Interface.MSIXVectors != 0 {
			frontend += fmt.Sprintf(",msix-vectors=%d", d.Interface.MSIXVectors)
		}
		if d.Interface.PCIVendorBytes != 0 {
			frontend += fmt.Sprintf(",pci-vendor-bytes=%d", d.Interface.PCIVendorBytes)
		}
		if d.Interface.PCIVPDBytes != 0 {
			frontend += fmt.Sprintf(",pci-vpd-bytes=%d", d.Interface.PCIVPDBytes)
		}
		if d.Interface.PCIROMBytes != 0 {
			frontend += fmt.Sprintf(",pci-rom-bytes=%d", d.Interface.PCIROMBytes)
		}
		if request.BootOnceNetwork {
			bootDevice, selected := oneShotNetworkBootDevice(request, isa)
			if selected && bootDevice == nativeDeviceID(i) {
				frontend += ",bootindex=1"
			}
		}
		if d.Interface.DeferredReady {
			frontend += ",deferred-ready=on"
		}
		if v := d.Interface.SRIOV; v != nil {
			frontend += fmt.Sprintf(",sriov-vfs=%d,vf-device-id=%d", v.TotalVFs, v.DeviceID)
			if shared {
				bus := buses[i]
				start := nextVF[bus]
				if start == 0 {
					start = 8
				}
				end := start + int(v.TotalVFs)
				if end > 256 {
					return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI VF address capacity is exhausted",
						Fields: []diagnostic.Field{{Label: "PCI bus", Value: fmt.Sprintf("0000:%02x", bus)}},
						Hint:   "reduce total VF capacity on this bus to at most 248 or place PFs on separate buses"}
				}
				frontend += fmt.Sprintf(",vf-offset=%d", start-functions[i])
				nextVF[bus] = end
			}
			if v.Dynamic {
				frontend += ",dynamic-vfs=on"
			}
		}
		if d.Interface.DMA {
			frontend += ",dma=on"
		}
		if buses == nil {
			args = append(args, "-device", fmt.Sprintf("pcie-root-port,id=vm-native-port%s,chassis=%d,slot=%d,bus=pcie.0,addr=0x%x", suffix, 33+i, 18+i, slots[i]))
		}
		args = append(args, "-device", frontend)
	}
	return args, nil
}

func nativeDeviceID(index int) string {
	if index == 0 {
		return "vm-native-device"
	}
	return "vm-native-device-" + strconv.Itoa(index)
}

func hasDeferredNativeDevices(request StartRequest) bool {
	for _, d := range request.Devices {
		if d.Interface.DeferredReady {
			return true
		}
	}
	return false
}

// Native root ports are emitted before QEMU auto-places disks. The window is
// above the NIC hotplug root ports (0x10/0x11) and below q35's ICH9 slot (0x1f).
// Legacy NICs and egress use explicit addresses; reserve those here as well.
func nativeDeviceSlots(request StartRequest, isa string) []int {
	occupied := make(map[string]bool)
	if usesNetworkRootPorts(request, isa) {
		for slot := 0; slot < request.MaxNICSlots; slot++ {
			occupied[fmt.Sprintf("0x%x", 0x10+slot/8)] = true
		}
	}
	if !usesNetworkRootPorts(request, isa) {
		for i, nic := range request.NICs {
			if nic.Tap != "" {
				occupied[pciAddress(i)] = true
			}
		}
	}
	if request.AllowEgress {
		occupied[egressPCIAddress(request)] = true
	}
	slots := make([]int, 0, domain.MaximumNativeDeviceAttachments)
	for slot := 0x12; slot < 0x12+domain.MaximumNativeDeviceAttachments; slot++ {
		if !occupied[fmt.Sprintf("0x%x", slot)] {
			slots = append(slots, slot)
		}
	}
	return slots
}

func writeDeviceConfigurations(directory *os.File, directoryPath string, devices []NativeDevice) error {
	for i, d := range devices {
		if err := d.Configuration.Validate(); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device peer authorization is invalid", Cause: err}
		}
		config := devicecore.Configuration{Parameters: d.Parameters, Configuration: d.Configuration, Interface: &d.Interface, NetworkFD: d.NetworkFD}
		if d.NetworkFD != 0 && (!d.Interface.Network || d.NetworkFD < 3) {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device network grant is invalid"}
		}
		if d.Daemon != nil {
			config.Daemon = d.Daemon
			if err := config.Daemon.Validate(d.Configuration.Port); err != nil {
				return err
			}
		}
		if d.Filesystem {
			if !filepath.IsAbs(d.FilesystemDirectory) {
				return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device filesystem grant is missing"}
			}
			config.Filesystem = d.FilesystemDirectory
		} else if d.FilesystemDirectory != "" {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device filesystem was not declared"}
		}
		data, err := json.Marshal(config) // #nosec G117 -- private launch material goes only to an owner-only runtime file, removed after device realization.
		if err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "device launch configuration cannot be encoded", Cause: err}
		}
		if err := writeDeviceConfiguration(directory, directoryPath, nativeConfigName(i), data); err != nil {
			return err
		}
	}
	return nil
}

func writeDeviceConfiguration(directory *os.File, path, name string, data []byte) (returnErr error) {
	if err := removeRuntimeArtifact(directory, path, name, "device launch configuration"); err != nil {
		return err
	}
	fd, err := unix.Openat(int(directory.Fd()), name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be created", err)
	}
	file := os.NewFile(uintptr(fd), filepath.Join(path, name))
	defer func() {
		if err := file.Close(); err != nil {
			returnErr = errors.Join(returnErr, runtimeValidationError(path, "device launch configuration cannot be closed", err))
		}
	}()
	if _, err := file.Write(data); err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be written", err)
	}
	if err := file.Sync(); err != nil {
		return runtimeValidationError(path, "device launch configuration cannot be saved", err)
	}
	return nil
}
