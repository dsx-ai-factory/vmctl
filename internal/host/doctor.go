package host

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"

	"github.com/awrenn/vm/internal/diagnostic"
)

const readWriteAccess = 6 // R_OK | W_OK for access(2).

type Check struct {
	Name     string
	Required bool
	OK       bool
	Detail   string
}

type Inspector struct {
	LookPath func(string) (string, error)
	Stat     func(string) (os.FileInfo, error)
	Access   func(string, uint32) error
	GOOS     string
}

type ReadinessReport struct {
	Checks []Check
	Ready  bool
}

type ReadinessService struct {
	Inspector Inspector
}

func NewReadinessService() ReadinessService {
	return ReadinessService{Inspector: NewInspector()}
}

func (s ReadinessService) Inspect(ctx context.Context) (ReadinessReport, error) {
	if err := ctx.Err(); err != nil {
		return ReadinessReport{}, err
	}
	if s.Inspector.LookPath == nil || s.Inspector.Stat == nil {
		return ReadinessReport{}, &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "host readiness inspection is unavailable",
			Fields: []diagnostic.Field{{Label: "problem", Value: "inspector dependencies are incomplete"}},
		}
	}
	checks := s.Inspector.Checks()
	report := ReadinessReport{Checks: append([]Check(nil), checks...), Ready: Ready(checks)}
	if !report.Ready {
		return report, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "host is not ready",
			Fields: []diagnostic.Field{{Label: "required components", Value: "one or more checks shown above are missing"}},
			Hint:   "install the required components and run 'vm doctor' again",
		}
	}
	return report, nil
}

func NewInspector() Inspector {
	return Inspector{LookPath: exec.LookPath, Stat: os.Stat, Access: syscall.Access, GOOS: runtime.GOOS}
}

func (i Inspector) Checks() []Check {
	checks := []Check{{
		Name:     "linux",
		Required: true,
		OK:       i.GOOS == "linux",
		Detail:   fmt.Sprintf("host operating system is %s", i.GOOS),
	}}

	checks = append(checks, i.device("kvm", "/dev/kvm", true))
	checks = append(checks, i.device("vsock", "/dev/vhost-vsock", true))
	checks = append(checks, i.command("qemu", "qemu-system-x86_64", true))
	checks = append(checks, i.command("qemu-img", "qemu-img", true))
	checks = append(checks, i.command("ssh", "ssh", true))
	checks = append(checks, i.command("ip", "ip", true))
	checks = append(checks, i.command("unshare", "unshare", true))
	checks = append(checks, i.command("nsenter", "nsenter", true))
	checks = append(checks, i.command("wireguard", "wg", true))
	checks = append(checks, i.command("packer", "packer", false))
	return checks
}

func (i Inspector) command(name, executable string, required bool) Check {
	path, err := i.LookPath(executable)
	if err != nil {
		return Check{Name: name, Required: required, Detail: executable + " not found on PATH"}
	}
	return Check{Name: name, Required: required, OK: true, Detail: path}
}

func (i Inspector) device(name, path string, required bool) Check {
	_, err := i.Stat(path)
	if err != nil {
		return Check{Name: name, Required: required, Detail: path + " is unavailable"}
	}
	if i.Access != nil {
		if err := i.Access(path, readWriteAccess); err != nil {
			return Check{Name: name, Required: required, Detail: path + " is not readable and writable by this user"}
		}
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
