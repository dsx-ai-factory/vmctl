package main

import "github.com/awrenn/vm/pkg/profile"

func main() {
	profile.Serve(profile.Definition{
		Name:        "smartnic",
		Description: "Example Go-authored aarch64 hardware profile",
		Arch:        "aarch64",
		MachineType: "virt",
		CPUModel:    "host",
		CPUs:        8,
		MemoryMiB:   8192,
		NICModel:    "virtio-net-pci",
		Firmware:    "/usr/share/AAVMF/AAVMF_CODE.fd",
	})
}
