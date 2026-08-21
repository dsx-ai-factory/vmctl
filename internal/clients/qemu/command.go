package qemu

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"
)

func command(request StartRequest, qemuRuntime Runtime) (string, []string, error) {
	return commandForHost(request, qemuRuntime, runtime.GOARCH)
}

func commandForHost(request StartRequest, qemuRuntime Runtime, hostArchitecture string) (string, []string, error) {
	var executable, machineType string
	guestArchitecture := request.Architecture
	switch request.Architecture {
	case "", "x86_64", "amd64":
		executable, machineType, guestArchitecture = "qemu-system-x86_64", "q35", "amd64"
	case "aarch64", "arm64":
		executable, machineType, guestArchitecture = "qemu-system-aarch64", "virt", "arm64"
	default:
		return "", nil, &ArchitectureError{Architecture: request.Architecture}
	}
	if request.MachineType != "" {
		machineType = request.MachineType
	}
	acceleration := "tcg"
	if guestArchitecture == hostArchitecture {
		acceleration = "kvm"
	}
	if configured := configuredAcceleration(machineType); configured != "" {
		acceleration = configured
	} else {
		machineType += ",accel=" + acceleration
	}
	cpuModel := request.CPUModel
	if cpuModel == "" {
		cpuModel = "max"
		if acceleration == "kvm" {
			cpuModel = "host"
		}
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
	if request.DiskPath != "" {
		args = append(args, "-drive", "file="+request.DiskPath+",if=virtio,format=qcow2")
	}
	if request.ConfigDrivePath != "" {
		args = append(args, "-drive", "file="+request.ConfigDrivePath+",if=virtio,format=raw,readonly=on")
	}
	// ARM virt firmware discovers the network after an empty target disk and
	// the flashed EFI disk after reboot. QEMU does not implement the legacy
	// boot-device list used by -boot once/order for this architecture.
	if request.BootOnceNetwork && guestArchitecture == "amd64" {
		args = append(args, "-boot", "once=n,order=cn")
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
	if qemuRuntime.SerialPath != "" {
		args = append(args,
			"-chardev", "file,id=serial-console,path="+qemuRuntime.SerialPath,
			"-serial", "chardev:serial-console")
	}
	if SupportsNetworkHotplug(request) {
		maxSlots := request.MaxNICSlots
		if maxSlots == 0 {
			maxSlots = 8
		}
		for slot := 0; slot < maxSlots; slot++ {
			args = append(args, "-device", rootPort(slot))
		}
	}
	nicModel := request.NICModel
	if nicModel == "" {
		nicModel = "virtio-net-pci"
	}
	nextFD := 3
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
		if SupportsNetworkHotplug(request) {
			deviceID := nic.DeviceID
			if deviceID == "" {
				deviceID = "nic-device-" + strconv.Itoa(nic.Slot)
			}
			device = nicModel + ",id=" + deviceID + ",bus=nic-slot-" + strconv.Itoa(nic.Slot) + ",addr=0x0,netdev=" + backendID
		}
		if nic.MAC != "" {
			device += ",mac=" + nic.MAC
		}
		tapBackend := "tap,id=" + backendID + ",ifname=" + nic.Tap + ",script=no,downscript=no"
		if nic.File != nil {
			tapBackend = "tap,id=" + backendID + ",fd=" + strconv.Itoa(nextFD)
			nextFD++
		}
		args = append(args, "-netdev", tapBackend, "-device", device)
	}
	if request.AllowEgress {
		usernet := "user,id=egress"
		for _, publication := range request.PortForwards {
			usernet += fmt.Sprintf(",hostfwd=%s:%s:%d-:%d", publication.Protocol, publication.ListenAddress, publication.HostPort, publication.GuestPort)
		}
		args = append(args, "-netdev", usernet, "-device", nicModel+",addr="+pciAddress(len(request.NICs))+",netdev=egress")
	}
	return executable, args, nil
}

func configuredAcceleration(machineType string) string {
	for option := range strings.SplitSeq(machineType, ",") {
		if value, ok := strings.CutPrefix(option, "accel="); ok {
			return value
		}
	}
	return ""
}

func rootPort(slot int) string {
	address := 0x10 + slot/8
	function := slot % 8
	device := fmt.Sprintf("pcie-root-port,id=nic-slot-%d,chassis=%d,slot=%d,addr=0x%x.%d", slot, slot+1, slot+1, address, function)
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
