package qemu

import (
	"strings"
	"testing"
)

func TestCommandBuildsHardwareAndCloudInitContract(t *testing.T) {
	request := StartRequest{
		ID: "id", Name: "arm", Architecture: "aarch64", MachineType: "virt", CPUModel: "max",
		NICModel: "e1000", Firmware: "/firmware/aavmf.fd", CPUs: 2, MemoryMiB: 1024,
		WaitForCloudInit: true, NICs: []NIC{{Tap: "vmttest"}},
	}
	runtime := Runtime{PIDFile: "/run/qemu.pid", QMPPath: "/run/qmp.sock", LogPath: "/run/qemu.log", SerialPath: "/run/serial.log"}
	executable, args, err := command(request, runtime)
	if err != nil {
		t.Fatal(err)
	}
	if executable != "qemu-system-aarch64" {
		t.Fatalf("executable = %q", executable)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"virt,accel=kvm", "-cpu max", "-bios /firmware/aavmf.fd", "e1000,addr=0x3", "file,id=serial-console,path=/run/serial.log", "chardev:serial-console"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("QEMU args missing %q: %s", want, joined)
		}
	}
}

func TestCommandRejectsUnsupportedArchitecture(t *testing.T) {
	_, _, err := command(StartRequest{Architecture: "mips"}, Runtime{})
	if err == nil || !strings.Contains(err.Error(), "unsupported QEMU architecture") {
		t.Fatalf("command error = %v", err)
	}
}
