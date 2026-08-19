package hostcheck

import "os/exec"

type Live struct {
	lookPath func(string) (string, error)
}

var _ Client = (*Live)(nil)

func NewLive() *Live { return &Live{lookPath: exec.LookPath} }

func (c *Live) Inspect() []Check {
	lookup := c.lookPath
	if lookup == nil {
		lookup = exec.LookPath
	}
	checks := make([]Check, 0, len(requirements))
	for _, requirement := range requirements {
		path, err := lookup(requirement.Executable)
		requirement.Available = err == nil
		if err == nil {
			requirement.Path = path
		}
		checks = append(checks, requirement)
	}
	return checks
}

var requirements = []Check{
	{Name: "qemu", Executable: "qemu-system-x86_64", Required: true},
	{Name: "qemu-img", Executable: "qemu-img", Required: true},
	{Name: "ssh", Executable: "ssh", Required: true},
	{Name: "ip", Executable: "ip", Required: true},
	{Name: "unshare", Executable: "unshare", Required: true},
	{Name: "nsenter", Executable: "nsenter", Required: true},
	{Name: "wireguard", Executable: "wg", Required: true},
	{Name: "packer", Executable: "packer", Required: false},
}
