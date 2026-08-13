package host

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
)

type Check struct {
	Name     string
	Required bool
	OK       bool
	Detail   string
}

type Inspector struct {
	LookPath func(string) (string, error)
	Stat     func(string) (os.FileInfo, error)
	GOOS     string
	EUID     int
}

func NewInspector() Inspector {
	return Inspector{LookPath: exec.LookPath, Stat: os.Stat, GOOS: runtime.GOOS, EUID: os.Geteuid()}
}

func (i Inspector) Checks() []Check {
	checks := []Check{{
		Name:     "linux",
		Required: true,
		OK:       i.GOOS == "linux",
		Detail:   fmt.Sprintf("host operating system is %s", i.GOOS),
	}}

	checks = append(checks, i.file("kvm", "/dev/kvm", true))
	checks = append(checks, i.file("vsock", "/dev/vhost-vsock", true))
	checks = append(checks, i.command("qemu", "qemu-system-x86_64", true))
	checks = append(checks, i.command("qemu-img", "qemu-img", true))
	checks = append(checks, i.command("ssh", "ssh", true))
	checks = append(checks, i.command("ip", "ip", true))
	checks = append(checks, i.command("vm-netd", "vm-netd", true))
	checks = append(checks, i.command("sudo", "sudo", i.EUID != 0))
	checks = append(checks, i.command("packer", "packer", false))
	checks = append(checks, i.command("passt", "passt", false))
	return checks
}

func (i Inspector) command(name, executable string, required bool) Check {
	path, err := i.LookPath(executable)
	if err != nil {
		return Check{Name: name, Required: required, Detail: executable + " not found on PATH"}
	}
	return Check{Name: name, Required: required, OK: true, Detail: path}
}

func (i Inspector) file(name, path string, required bool) Check {
	_, err := i.Stat(path)
	if err != nil {
		return Check{Name: name, Required: required, Detail: path + " is unavailable"}
	}
	return Check{Name: name, Required: required, OK: true, Detail: path}
}

func Ready(checks []Check) bool {
	for _, check := range checks {
		if check.Required && !check.OK {
			return false
		}
	}
	return true
}
