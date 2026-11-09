// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/architecture"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

const oneShotNetworkBootDeviceID = "vm-network-boot-device"

func command(request StartRequest, qemuRuntime Runtime) (string, []string, error) {
	return commandForHostKVM(request, qemuRuntime, runtime.GOARCH, true)
}

func commandForHost(request StartRequest, qemuRuntime Runtime, hostArchitecture string) (string, []string, error) {
	return commandForHostKVM(request, qemuRuntime, hostArchitecture, true)
}

func commandForHostKVM(request StartRequest, qemuRuntime Runtime, hostArchitecture string, kvmAvailable bool) (string, []string, error) {
	if request.BootOnceVolumeID != "" {
		if _, err := selectedBootVolumeDevice(request); err != nil {
			return "", nil, err
		}
	}
	var machineType string
	executable, guestISA, err := systemEmulator(request.Architecture, hostArchitecture)
	if err != nil {
		received := request.Architecture
		if received == "" || strings.EqualFold(strings.TrimSpace(received), "host") {
			received = hostArchitecture
		}
		return "", nil, &ArchitectureError{Architecture: received, Cause: err}
	}
	switch guestISA {
	case architecture.X86_64:
		machineType = "q35"
	case architecture.AArch64:
		machineType = "virt"
	}
	if request.MachineType != "" {
		machineType = request.MachineType
	}
	selectedAcceleration := "tcg"
	hostISA, hostErr := architecture.Canonical(hostArchitecture)
	if hostErr != nil {
		return "", nil, &ArchitectureError{Architecture: hostArchitecture, Cause: hostErr}
	}
	policy, err := acceleration.Parse(string(request.Accelerator))
	if err != nil {
		return "", nil, err
	}
	configured := configuredAcceleration(machineType)
	if policy != acceleration.Auto && configured != "" && configured != string(policy) {
		return "", nil, &AccelerationError{
			Policy: policy, Reason: fmt.Sprintf("machine type requests %s", configured), Kind: ErrAccelerationConflict,
		}
	}
	switch policy {
	case acceleration.KVM:
		if guestISA != hostISA {
			return "", nil, &AccelerationError{
				Policy: policy, Reason: "guest architecture differs from the host architecture", Kind: ErrKVMUnavailable,
			}
		}
		if !kvmAvailable {
			return "", nil, &AccelerationError{Policy: policy, Reason: "KVM is unavailable on this host", Kind: ErrKVMUnavailable}
		}
		selectedAcceleration = "kvm"
	case acceleration.TCG:
		selectedAcceleration = "tcg"
	case acceleration.Auto:
		if guestISA == hostISA && kvmAvailable {
			selectedAcceleration = "kvm"
		}
	}
	if configured != "" {
		selectedAcceleration = configured
	} else {
		machineType += ",accel=" + selectedAcceleration
	}
	cpuModel := request.CPUModel
	if cpuModel == "" {
		switch {
		case selectedAcceleration == "kvm":
			cpuModel = "host"
		case guestISA == architecture.AArch64:
			// QEMU 10 TCG can leave AAVMF spinning before disk boot with the
			// synthetic max CPU. Cortex-A72 is the portable ARM virt baseline.
			cpuModel = "cortex-a72"
		default:
			// Keep x86 TCG aligned with QEMU's portable default. The synthetic
			// max CPU can leave newer Linux kernels stalled while bringing up
			// secondary CPUs on older supported QEMU releases.
			cpuModel = "qemu64"
		}
	}
	if request.HugetlbBacked {
		for _, property := range strings.Split(machineType, ",")[1:] {
			if strings.HasPrefix(property, "memory-backend=") {
				return "", nil, &diagnostic.Error{
					Code: diagnostic.CodeInvalidInput, Summary: "HugeTLB backing conflicts with the machine memory backend",
					Hint: "remove memory-backend from machine_type when hugetlb_backed is true",
				}
			}
		}
		machineType += ",memory-backend=vm-ram"
	}
	args := []string{
		"-name", request.Name,
		"-machine", machineType,
		"-cpu", cpuModel,
		"-smp", strconv.Itoa(request.CPUs),
		"-m", strconv.Itoa(request.MemoryMiB),
		"-display", "none",
		"-daemonize",
		"-pidfile", qemuRuntime.PIDFile,
		"-qmp", "unix:" + qemuRuntime.QMPPath + ",server=on,wait=off",
		"-D", qemuRuntime.LogPath,
	}
	if len(request.NICs) == 0 && !request.AllowEgress {
		// Native PCI devices do not count as QEMU network configuration.
		// Suppress its implicit NIC and user networking for zero-NIC guests.
		args = append(args, "-nic", "none")
	}
	if request.HugetlbBacked {
		// Use the host's default HugeTLB page size and allocate the entire
		// guest RAM before boot. Never fall back to ordinary pages.
		args = append(args, "-object", fmt.Sprintf("memory-backend-memfd,id=vm-ram,size=%dM,hugetlb=on,prealloc=on", request.MemoryMiB))
	}
	nativeArgs, err := nativeDeviceArguments(request, qemuRuntime, guestISA, machineType)
	if err != nil {
		return "", nil, err
	}
	args = append(args, nativeArgs...)
	if request.SMBIOSManufacturer != "" || request.SMBIOSProduct != "" || request.SMBIOSSerial != "" {
		systemSMBIOS := "type=1"
		baseboardSMBIOS := "type=2"
		if request.SMBIOSManufacturer != "" {
			systemSMBIOS += ",manufacturer=" + request.SMBIOSManufacturer
			baseboardSMBIOS += ",manufacturer=" + request.SMBIOSManufacturer
		}
		if request.SMBIOSProduct != "" {
			systemSMBIOS += ",product=" + request.SMBIOSProduct
			baseboardSMBIOS += ",product=" + request.SMBIOSProduct
		}
		if request.SMBIOSSerial != "" {
			systemSMBIOS += ",serial=" + request.SMBIOSSerial
			baseboardSMBIOS += ",serial=" + request.SMBIOSSerial
		}
		args = append(args, "-smbios", systemSMBIOS, "-smbios", baseboardSMBIOS)
	}
	if request.Firmware != "" {
		args = append(args, "-bios", request.Firmware)
	}
	switch {
	case request.NetbootProtocols == nil:
	case slices.Equal(request.NetbootProtocols, []string{domain.NetbootProtocolHTTP}):
		if request.Firmware == "" {
			return "", nil, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "HTTP-only network boot needs UEFI firmware",
				Fields: []diagnostic.Field{{Label: "machine", Value: request.Name}, {Label: "netboot protocols", Value: strings.Join(request.NetbootProtocols, ",")}},
				Hint:   "set firmware to an EDK2 (OVMF or AAVMF) image, or remove netboot",
			}
		}
		// EDK2 reads these fw_cfg knobs at boot. Without its PXE drivers the
		// firmware goes straight to UEFI HTTP boot instead of first waiting out
		// PXE over IPv4 and IPv6.
		args = append(args,
			"-fw_cfg", "name=opt/org.tianocore/IPv4PXESupport,string=no",
			"-fw_cfg", "name=opt/org.tianocore/IPv6PXESupport,string=no")
	default:
		return "", nil, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "netboot protocols are unsupported",
			Fields: []diagnostic.Field{{Label: "machine", Value: request.Name}, {Label: "netboot protocols", Value: strings.Join(request.NetbootProtocols, ",")}},
			Hint:   "enable http, or pxe and http (the firmware default)",
		}
	}
	networkBootDeviceID, networkBootAssigned := oneShotNetworkBootDevice(request, hostArchitecture)
	indexedNetworkBoot := request.BootOnceNetwork && networkBootAssigned
	indexedDiskBoot := request.DiskPath != "" && (guestISA == architecture.AArch64 || guestISA == architecture.X86_64)
	if request.DiskPath != "" {
		if indexedDiskBoot {
			bootIndex := 1
			if indexedNetworkBoot {
				bootIndex = 2
			}
			args = append(args,
				"-object", "iothread,id=vm-root-io",
				"-drive", "file="+request.DiskPath+",if=none,id=vm-root-disk,format=qcow2,cache=none",
				"-device", "virtio-blk-pci,id=vm-root-device,drive=vm-root-disk,bootindex="+strconv.Itoa(bootIndex)+",iothread=vm-root-io")
		} else {
			args = append(args, "-drive", "file="+request.DiskPath+",if=virtio,format=qcow2,cache=none")
		}
	}
	if request.ConfigDrivePath != "" {
		args = append(args, "-drive", "file="+request.ConfigDrivePath+",if=virtio,format=raw,readonly=on")
	}
	if indexedDiskBoot {
		// AAVMF consumes per-device boot indexes. Strict mode prevents an
		// unbootable blank disk from falling through to an attached NIC before
		// its BMC has explicitly armed a network boot. OVMF requires the same
		// explicit disk priority after a one-shot network boot, and it also honors
		// indexed PCI devices more reliably than QEMU's legacy -boot letters.
		args = append(args, "-boot", "strict=on")
	}
	if request.VsockCID >= 3 {
		args = append(args, "-device", "vhost-vsock-pci,addr=0x5,guest-cid="+strconv.FormatUint(uint64(request.VsockCID), 10))
	}
	if qemuRuntime.GuestAgentPath != "" {
		args = append(args,
			"-device", "virtio-serial-pci,addr=0x6,id=probe-serial-bus",
			"-chardev", "socket,id=probe-qga,path="+qemuRuntime.GuestAgentPath+",server=on,wait=off",
			"-device", "virtserialport,bus=probe-serial-bus.0,chardev=probe-qga,name=org.qemu.guest_agent.0")
	}
	if qemuRuntime.SerialPath != "" && qemuRuntime.ConsolePath != "" {
		args = append(args,
			"-chardev", "socket,id=serial-console,path="+qemuRuntime.ConsolePath+",server=on,wait=off,logfile="+qemuRuntime.SerialPath+",logappend=on",
			"-serial", "chardev:serial-console")
	}
	if qemuRuntime.TPMSocketPath != "" {
		args = append(args,
			"-chardev", "socket,id=vm-tpm-chardev,path="+qemuRuntime.TPMSocketPath,
			"-tpmdev", "emulator,id=vm-tpm,chardev=vm-tpm-chardev",
			"-device", tpmDevice(guestISA)+",tpmdev=vm-tpm")
	}
	if usesNetworkRootPorts(request, hostArchitecture) {
		maxSlots := request.MaxNICSlots
		if maxSlots == 0 {
			maxSlots = 8
		}
		for slot := 0; slot < maxSlots; slot++ {
			args = append(args, "-device", rootPortAt(slot, explicitNativePlacement(request)))
		}
	}
	nicModel := request.NICModel
	if nicModel == "" {
		nicModel = "virtio-net-pci"
	}
	nextFD := 3
	indexedNetworkBootAssigned := indexedNetworkBoot && strings.HasPrefix(networkBootDeviceID, "vm-native-device")
	for index, nic := range request.NICs {
		if nic.Tap == "" {
			continue
		}
		backendID := nic.NetdevID
		if backendID == "" {
			backendID = "l2"
			if index > 0 {
				backendID += "-" + strconv.Itoa(index)
			}
		}
		device := nicModel + ",addr=" + pciAddress(index) + ",netdev=" + backendID
		if usesNetworkRootPorts(request, hostArchitecture) {
			deviceID := nic.DeviceID
			if deviceID == "" {
				deviceID = "nic-device-" + strconv.Itoa(nic.Slot)
			}
			device = nicModel + ",id=" + deviceID + ",bus=nic-slot-" + strconv.Itoa(nic.Slot) + ",addr=0x0,netdev=" + backendID
		}
		if nic.MAC != "" {
			device += ",mac=" + nic.MAC
		}
		if indexedNetworkBoot && !indexedNetworkBootAssigned {
			if !usesNetworkRootPorts(request, hostArchitecture) {
				device += ",id=" + networkBootDeviceID
			}
			device += ",bootindex=1"
			indexedNetworkBootAssigned = true
		}
		tapBackend := "tap,id=" + backendID + ",ifname=" + nic.Tap + ",script=no,downscript=no"
		if nic.File != nil {
			tapBackend = "tap,id=" + backendID + ",fd=" + strconv.Itoa(nextFD)
			nextFD++
		}
		args = append(args, "-netdev", tapBackend, "-device", device)
	}
	if request.AllowEgress {
		usernet := "stream,id=egress,server=off,addr.type=unix,addr.path=" + strings.ReplaceAll(filepath.Join(filepath.Dir(qemuRuntime.QMPPath), "egress.sock"), ",", ",,") + ",reconnect-ms=1000"
		device := nicModel + ",addr=" + egressPCIAddress(request) + ",netdev=egress"
		if indexedNetworkBoot && !indexedNetworkBootAssigned {
			device += ",id=" + networkBootDeviceID + ",bootindex=1"
			indexedNetworkBootAssigned = true
		}
		args = append(args, "-netdev", usernet, "-device", device)
	}
	args = append(args, volumeArguments(request)...)
	if request.ObserveLifecycle {
		args = append(args, "-qmp", "unix:"+LifecycleSocket(qemuRuntime.QMPPath)+",server=on,wait=off")
	}
	if request.BeforeGuestStart != nil || request.ObserveLifecycle || hasDeferredNativeDevices(request) || request.BootOnceVolumeID != "" || indexedNetworkBoot && request.DiskPath != "" && indexedNetworkBootAssigned {
		// QEMU snapshots the indexed device list into fw_cfg during its
		// initial reset. Keep the CPUs paused until Start removes the selected
		// device's runtime index; the snapshot selects it now, while the next
		// reset regenerates an order without it.
		args = append(args, "-S")
	}
	return executable, args, nil
}

// mediaBootIndexBase orders the other inserted media after the root disk (1)
// during a one-time media boot.
const mediaBootIndexBase = 10

// volumeArguments attaches data and media volumes. They follow every device
// with an explicit PCI address so that QEMU's automatic placement cannot give
// a volume a slot reserved for a NIC, vsock or the probe serial bus; emitted
// before the NICs, a volume took slot 0x3 whenever a config drive was present
// and QEMU refused to start.
//
// While a one-time media boot is armed, the other inserted media follow the
// disk in the boot order, because firmware connects only boot-order devices:
// the media being booted can then read a companion medium, such as a
// configuration image. Otherwise media are not in the boot order, so an
// unbootable disk never falls through to an inserted medium. Data volumes are
// never in the boot order.
func volumeArguments(request StartRequest) []string {
	var args []string
	for index, volume := range request.Volumes {
		driveID := "vm-volume-" + strconv.Itoa(index)
		deviceID := "vm-volume-device-" + strconv.Itoa(index)
		drive := "file=" + volume.Path + ",if=none,id=" + driveID + ",format=raw"
		if volume.ReadOnly {
			drive += ",readonly=on"
		}
		device := "virtio-blk-pci,id=" + deviceID + ",drive=" + driveID + ",serial=" + volume.Serial
		if volume.ID != "" && volume.ID == request.BootOnceVolumeID {
			device += ",bootindex=0"
		} else if volume.Media && request.BootOnceVolumeID != "" {
			device += ",bootindex=" + strconv.Itoa(mediaBootIndexBase+index)
		}
		args = append(args, "-drive", drive, "-device", device)
	}
	return args
}

// companionMediaDevices returns the media devices that volumeArguments lists
// after the disk during a one-time media boot.
func companionMediaDevices(request StartRequest) []string {
	var devices []string
	for index, volume := range request.Volumes {
		if volume.Media && volume.ID != request.BootOnceVolumeID {
			devices = append(devices, "vm-volume-device-"+strconv.Itoa(index))
		}
	}
	return devices
}

func selectedBootVolumeDevice(request StartRequest) (string, error) {
	if request.BootOnceNetwork || request.DiskPath == "" {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput,
			Summary: "media boot requires a primary disk and no simultaneous network override"}
	}
	deviceID := ""
	for index, volume := range request.Volumes {
		if volume.ID != request.BootOnceVolumeID {
			continue
		}
		if deviceID != "" || !volume.ReadOnly || volume.Path == "" {
			return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "selected boot media attachment is invalid"}
		}
		deviceID = "vm-volume-device-" + strconv.Itoa(index)
	}
	if deviceID == "" {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "selected boot media attachment is missing"}
	}
	return deviceID, nil
}

func needsOneShotNetworkBootDisarm(request StartRequest, hostArchitecture string) bool {
	if !request.BootOnceNetwork || request.DiskPath == "" {
		return false
	}
	_, assigned := oneShotNetworkBootDevice(request, hostArchitecture)
	return assigned
}

func oneShotNetworkBootDevice(request StartRequest, hostArchitecture string) (string, bool) {
	hotplug := usesNetworkRootPorts(request, hostArchitecture)
	for _, nic := range request.NICs {
		if nic.Tap == "" {
			continue
		}
		if !hotplug {
			return oneShotNetworkBootDeviceID, true
		}
		if nic.DeviceID != "" {
			return nic.DeviceID, true
		}
		return "nic-device-" + strconv.Itoa(nic.Slot), true
	}
	if request.AllowEgress {
		return oneShotNetworkBootDeviceID, true
	}
	for i, d := range request.Devices {
		if d.Interface.PCI.ClassID == 0x0200 && d.Interface.PCIROMBytes != 0 {
			return nativeDeviceID(i), true
		}
	}
	return "", false
}

func kvmProbeForRequest(request StartRequest, hostArchitecture string) (probe, required bool, returnErr error) {
	policy, err := acceleration.Parse(string(request.Accelerator))
	if err != nil {
		return false, false, err
	}
	configured := configuredAcceleration(request.MachineType)
	if policy != acceleration.Auto && configured != "" && configured != string(policy) {
		return false, false, &AccelerationError{
			Policy: policy, Reason: fmt.Sprintf("machine type requests %s", configured), Kind: ErrAccelerationConflict,
		}
	}
	if policy == acceleration.TCG || policy == acceleration.Auto && configured != "" {
		return false, false, nil
	}
	guestISA, err := architecture.Resolve(request.Architecture, hostArchitecture)
	if err != nil {
		received := request.Architecture
		if received == "" || strings.EqualFold(strings.TrimSpace(received), "host") {
			received = hostArchitecture
		}
		return false, false, &ArchitectureError{Architecture: received, Cause: err}
	}
	hostISA, err := architecture.Canonical(hostArchitecture)
	if err != nil {
		return false, false, &ArchitectureError{Architecture: hostArchitecture, Cause: err}
	}
	if policy == acceleration.KVM {
		if guestISA != hostISA {
			return false, true, &AccelerationError{
				Policy: policy, Reason: "guest architecture differs from the host architecture", Kind: ErrKVMUnavailable,
			}
		}
		return true, true, nil
	}
	return guestISA == hostISA, false, nil
}

func configuredAcceleration(machineType string) string {
	for option := range strings.SplitSeq(machineType, ",") {
		if value, ok := strings.CutPrefix(option, "accel="); ok {
			return value
		}
	}
	return ""
}

func rootPortAt(slot int, explicitNative bool) string {
	address := 0x10 + slot/8
	if explicitNative {
		address += 2
	}
	function := slot % 8
	chassis := slot + 1
	if slot >= 16 {
		// Native device ports use chassis 33 through 45.
		chassis = 64 + slot
	}
	device := fmt.Sprintf("pcie-root-port,id=nic-slot-%d,chassis=%d,slot=%d,addr=0x%x.%d", slot, chassis, slot+1, address, function)
	if function == 0 {
		device += ",multifunction=on"
	}
	return device
}

func pciAddress(index int) string {
	address := 3
	for current := 0; current < index; current++ {
		address++
		if address == 5 {
			address = 7
		}
	}
	return fmt.Sprintf("0x%x", address)
}

// Large fixed port pools need downstream PCIe buses on both supported ISAs.
// This does not change which platforms support live managed NIC hotplug.
func usesNetworkRootPorts(request StartRequest, hostArchitecture string) bool {
	return request.MaxNICSlots > 16 || supportsNetworkHotplugForHost(request, hostArchitecture)
}

func egressPCIAddress(request StartRequest) string {
	if request.MaxNICSlots > 16 {
		// Managed NICs are downstream; keep egress on the root bus, outside
		// the native-device and network-port windows.
		return "0x3"
	}
	return pciAddress(len(request.NICs))
}
