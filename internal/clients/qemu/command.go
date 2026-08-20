package qemu

import (
	"fmt"
	"strconv"
)

func command(request StartRequest, runtime Runtime) (string, []string, error) {
	var executable, machineType string
	switch request.Architecture {
	case "", "x86_64", "amd64":
		executable, machineType = "qemu-system-x86_64", "q35,accel=kvm"
	case "aarch64", "arm64":
		executable, machineType = "qemu-system-aarch64", "virt,accel=kvm"
	default:
		return "", nil, &ArchitectureError{Architecture: request.Architecture}
	}
	if request.MachineType != "" {
		machineType = request.MachineType + ",accel=kvm"
	}
	cpuModel := request.CPUModel
	if cpuModel == "" {
		cpuModel = "host"
	}
	args := []string{
		"-name", request.Name,
		"-machine", machineType,
		"-cpu", cpuModel,
		"-smp", strconv.Itoa(request.CPUs),
		"-m", strconv.Itoa(request.MemoryMiB),
		"-display", "none",
		"-daemonize",
		"-pidfile", runtime.PIDFile,
		"-qmp", "unix:" + runtime.QMPPath + ",server=on,wait=off",
		"-D", runtime.LogPath,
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
	if request.BootOnceNetwork {
		args = append(args, "-boot", "once=n,order=cn")
	}
	if request.VsockCID >= 3 {
		args = append(args, "-device", "vhost-vsock-pci,addr=0x5,guest-cid="+strconv.FormatUint(uint64(request.VsockCID), 10))
	}
	if runtime.GuestAgentPath != "" {
		args = append(args,
			"-device", "virtio-serial-pci,addr=0x6,id=probe-serial-bus",
			"-chardev", "socket,id=probe-qga,path="+runtime.GuestAgentPath+",server=on,wait=off",
			"-device", "virtserialport,bus=probe-serial-bus.0,chardev=probe-qga,name=org.qemu.guest_agent.0")
	}
	if runtime.SerialPath != "" {
		args = append(args,
			"-chardev", "file,id=serial-console,path="+runtime.SerialPath,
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
