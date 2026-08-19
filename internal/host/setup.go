package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	toolacl "github.com/awrenn/vm/internal/clients/acl"
	toolapparmor "github.com/awrenn/vm/internal/clients/apparmor"
	toolapt "github.com/awrenn/vm/internal/clients/apt"
	toolmodule "github.com/awrenn/vm/internal/clients/module"
	tooludev "github.com/awrenn/vm/internal/clients/udev"
)

var RuntimePackages = []string{
	"qemu-system-x86", "qemu-utils", "ipxe-qemu", "iproute2", "openssh-client",
	"acl", "util-linux", "wireguard-tools", "apparmor",
}

var BuildPackages = []string{"xorriso"}

type SetupOptions struct {
	Apply       bool
	Development bool
	SkipDeps    bool
	UserID      int
}

type SetupManager struct {
	Stdout       io.Writer
	Stderr       io.Writer
	Apt          toolapt.Client
	AppArmor     toolapparmor.Client
	Udev         tooludev.Client
	Modules      toolmodule.Client
	ACL          toolacl.Client
	GOOS         string
	GOARCH       string
	Root         string
	Executable   func() (string, error)
	EffectiveUID func() int
	RealUID      func() int
	Getenv       func(string) string
	Stat         func(string) (os.FileInfo, error)
}

func NewSetupManager(stdout, stderr io.Writer) *SetupManager {
	return &SetupManager{
		Stdout: stdout, Stderr: stderr,
		Apt: toolapt.NewLive(stdout, stderr), AppArmor: toolapparmor.NewLive(stdout, stderr),
		Udev: tooludev.NewLive(stdout, stderr), Modules: toolmodule.NewLive(stdout, stderr),
		ACL:  toolacl.NewLive(stdout, stderr),
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Executable: os.Executable,
		EffectiveUID: os.Geteuid, RealUID: os.Getuid, Getenv: os.Getenv,
		Stat: os.Stat,
	}
}

func (m *SetupManager) Dependencies(ctx context.Context, install, buildTools bool) error {
	if err := m.validatePlatform(); err != nil {
		return err
	}
	if err := m.write("Package manager: apt-get\nRequired packages: %s\n", strings.Join(RuntimePackages, " ")); err != nil {
		return err
	}
	if err := m.write("Optional dependency: packer (install separately when building images)\n"); err != nil {
		return err
	}
	packages := append([]string(nil), RuntimePackages...)
	if buildTools {
		packages = append(packages, BuildPackages...)
		if err := m.write("Image-build packages: %s\n", strings.Join(BuildPackages, " ")); err != nil {
			return err
		}
	}
	if !install {
		return m.write("No changes made. Run `sudo vm host deps --install` to install required packages.\n")
	}
	if m.effectiveUID() != 0 {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host dependency installation requires root", Hint: "retry with 'sudo vm host deps --install'"}
	}
	if err := m.apt().Update(ctx); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host package metadata could not be updated", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Hint: "check repository connectivity and retry", Cause: err}
	}
	if err := m.apt().Install(ctx, packages); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host dependencies could not be installed", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}, Hint: "resolve the package-manager failure and retry", Cause: err}
	}
	return m.write("Host runtime dependencies installed.\n")
}

func (m *SetupManager) Setup(ctx context.Context, options SetupOptions) error {
	if err := m.validatePlatform(); err != nil {
		return err
	}
	executable, err := m.executable()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "current vm executable could not be located", Fields: []diagnostic.Field{{Label: "stage", Value: "locate executable"}}, Cause: err}
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "current vm executable path could not be resolved", Fields: []diagnostic.Field{{Label: "stage", Value: "resolve executable path"}}, Cause: err}
	}
	uid, err := m.invokingUID(options.UserID)
	if err != nil {
		return err
	}
	mode := "production"
	attachment := "/usr/local/bin/vm"
	profileName := "usr.local.bin.vm"
	if options.Development {
		mode, attachment, profileName = "development", executable, "vm-dev"
	}
	if err := m.write("Mode: %s\nExecutable attachment: %s\nDevice ACL user: %d\n", mode, attachment, uid); err != nil {
		return err
	}
	if !options.SkipDeps {
		if err := m.write("Dependencies: %s\n", strings.Join(RuntimePackages, " ")); err != nil {
			return err
		}
	}
	if err := m.write("AppArmor profile: /etc/apparmor.d/%s\n", profileName); err != nil {
		return err
	}
	if err := m.write("Device rule: /etc/udev/rules.d/70-vm-uaccess-%d.rules\n", uid); err != nil {
		return err
	}
	if !options.Apply {
		return m.write("No changes made. Re-run with `sudo vm host setup --apply` after reviewing this plan.\n")
	}
	if m.effectiveUID() != 0 {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host setup requires root", Hint: "retry with 'sudo vm host setup --apply'"}
	}
	if !options.SkipDeps {
		if err := m.Dependencies(ctx, true, false); err != nil {
			return err
		}
	}
	if !options.Development {
		data, err := os.ReadFile(executable)
		if err != nil {
			return hostPathError("current vm executable cannot be read", executable, err)
		}
		if err := m.installFile("/usr/local/bin/vm", data, 0o755); err != nil {
			return hostPathError("vm executable could not be installed", "/usr/local/bin/vm", err)
		}
	}
	profile := appArmorProfile(profileName, attachment)
	if err := m.installFile(filepath.Join("/etc/apparmor.d", profileName), []byte(profile), 0o644); err != nil {
		return hostPathError("AppArmor profile could not be installed", filepath.Join("/etc/apparmor.d", profileName), err)
	}
	if !m.appArmor().Available() {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader is unavailable", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}}, Hint: "install AppArmor tools and retry"}
	}
	if err := m.appArmor().Reload(ctx, m.target(filepath.Join("/etc/apparmor.d", profileName))); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile could not be loaded", Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Hint: "inspect the AppArmor policy and retry", Cause: err}
	}
	rule := strings.ReplaceAll(udevRule, "@VM_UID@", strconv.Itoa(uid))
	rulePath := fmt.Sprintf("/etc/udev/rules.d/70-vm-uaccess-%d.rules", uid)
	if err := m.installFile(rulePath, []byte(rule), 0o644); err != nil {
		return hostPathError("device ACL rule could not be installed", rulePath, err)
	}
	if err := m.udev().ReloadRules(ctx); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "udev rules could not be reloaded", Fields: []diagnostic.Field{{Label: "stage", Value: "reload device rules"}}, Hint: "inspect udev and retry", Cause: err}
	}
	if m.modules().Available() {
		if err := m.modules().Load(ctx, "vhost_vsock"); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "required kernel module could not be loaded", Fields: []diagnostic.Field{{Label: "module", Value: "vhost_vsock"}}, Hint: "inspect kernel module availability and retry", Cause: err}
		}
	}
	var devices []string
	for _, path := range []string{"/dev/kvm", "/dev/vhost-vsock"} {
		if _, err := m.stat(m.target(path)); err == nil {
			devices = append(devices, m.target(path))
		} else if !errors.Is(err, os.ErrNotExist) {
			return hostPathError("VM device could not be inspected", path, err)
		}
	}
	if len(devices) != 0 {
		if err := m.acl().GrantReadWrite(ctx, uid, devices); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "VM device access could not be granted", Fields: []diagnostic.Field{{Label: "user ID", Value: strconv.Itoa(uid)}, {Label: "stage", Value: "apply device ACLs"}}, Hint: "inspect device ownership and ACL support before retrying", Cause: err}
		}
	}
	return m.write("Host setup complete. Run `vm doctor` as the invoking user to verify readiness.\n")
}

func (m *SetupManager) validatePlatform() error {
	if m.GOOS != "linux" {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "automatic host setup is not supported on this operating system", Fields: []diagnostic.Field{{Label: "expected operating system", Value: "linux"}, {Label: "observed operating system", Value: m.GOOS}}}
	}
	if m.GOARCH != "amd64" {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "automatic host setup is not supported on this architecture", Fields: []diagnostic.Field{{Label: "expected architecture", Value: "amd64"}, {Label: "observed architecture", Value: m.GOARCH}}}
	}
	if !m.apt().Available() {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "supported host package manager is unavailable", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apt-get"}}, Hint: "install apt-get or configure the host manually"}
	}
	return nil
}

func (m *SetupManager) invokingUID(explicit int) (int, error) {
	if explicit < 0 {
		return 0, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device ACL user ID is invalid", Fields: []diagnostic.Field{{Label: "received user ID", Value: strconv.Itoa(explicit)}, {Label: "expected", Value: "zero or a positive user ID"}}}
	}
	if explicit > 0 {
		return explicit, nil
	}
	if m.effectiveUID() != 0 {
		uid := m.realUID()
		if uid > 0 {
			return uid, nil
		}
	}
	value := m.getenv("SUDO_UID")
	uid, err := strconv.Atoi(value)
	if err != nil || uid <= 0 {
		return 0, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "invoking user could not be identified", Fields: []diagnostic.Field{{Label: "expected", Value: "a positive --user-id or SUDO_UID"}}, Hint: "run through sudo or pass '--user-id UID'"}
	}
	return uid, nil
}

func (m *SetupManager) write(format string, values ...any) error {
	if _, err := fmt.Fprintf(m.Stdout, format, values...); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host setup output could not be written", Fields: []diagnostic.Field{{Label: "stream", Value: "standard output"}}, Cause: err}
	}
	return nil
}

func hostPathError(summary, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	reason := "filesystem operation failed"
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
		reason = "permission denied"
	} else if errors.Is(cause, os.ErrNotExist) {
		code = diagnostic.CodeNotFound
		reason = "not found"
	}
	return &diagnostic.Error{
		Code: code, Summary: summary,
		Fields: []diagnostic.Field{{Label: "expected path", Value: path}, {Label: "reason", Value: reason}},
		Hint:   "inspect the path ownership and permissions before retrying", Cause: cause,
	}
}

func (m *SetupManager) installFile(path string, data []byte, mode os.FileMode) (returnErr error) {
	path = m.target(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".vm-install-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer func() {
		if cleanupErr := os.Remove(temporary); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			returnErr = diagnostic.WithRelated(returnErr, cleanupErr)
		}
	}()
	if _, err = file.Write(data); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(temporary, mode); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}

func (m *SetupManager) target(path string) string {
	if m.Root == "" || m.Root == "/" {
		return path
	}
	return filepath.Join(m.Root, strings.TrimPrefix(path, "/"))
}

func (m *SetupManager) apt() toolapt.Client {
	if m.Apt != nil {
		return m.Apt
	}
	return toolapt.NewLive(m.Stdout, m.Stderr)
}

func (m *SetupManager) appArmor() toolapparmor.Client {
	if m.AppArmor != nil {
		return m.AppArmor
	}
	return toolapparmor.NewLive(m.Stdout, m.Stderr)
}

func (m *SetupManager) udev() tooludev.Client {
	if m.Udev != nil {
		return m.Udev
	}
	return tooludev.NewLive(m.Stdout, m.Stderr)
}

func (m *SetupManager) modules() toolmodule.Client {
	if m.Modules != nil {
		return m.Modules
	}
	return toolmodule.NewLive(m.Stdout, m.Stderr)
}

func (m *SetupManager) acl() toolacl.Client {
	if m.ACL != nil {
		return m.ACL
	}
	return toolacl.NewLive(m.Stdout, m.Stderr)
}

func (m *SetupManager) effectiveUID() int {
	if m.EffectiveUID != nil {
		return m.EffectiveUID()
	}
	return os.Geteuid()
}

func (m *SetupManager) realUID() int {
	if m.RealUID != nil {
		return m.RealUID()
	}
	return os.Getuid()
}

func (m *SetupManager) getenv(name string) string {
	if m.Getenv != nil {
		return m.Getenv(name)
	}
	return os.Getenv(name)
}

func (m *SetupManager) executable() (string, error) {
	if m.Executable != nil {
		return m.Executable()
	}
	return os.Executable()
}

func (m *SetupManager) stat(path string) (os.FileInfo, error) {
	if m.Stat != nil {
		return m.Stat(path)
	}
	return os.Stat(path)
}

func appArmorProfile(name, attachment string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(attachment)
	comment := "# Ubuntu 24.04+ executable-specific opt-in for vm's rootless network namespace."
	if name == "vm-dev" {
		comment = "# Development-only opt-in for this exact checkout-local vm executable."
	}
	return fmt.Sprintf(`%s
abi <abi/4.0>,
include <tunables/global>

profile %s "%s" flags=(unconfined) {
  userns,

  include if exists <local/%s>
}
`, comment, name, escaped, name)
}

const udevRule = `# QEMU opens these devices after entering vm's one-ID user namespace.
ACTION=="add|change", SUBSYSTEM=="misc", KERNEL=="kvm", TAG+="uaccess", RUN+="/usr/bin/setfacl -m u:@VM_UID@:rw $env{DEVNAME}"
ACTION=="add|change", SUBSYSTEM=="misc", KERNEL=="vhost-vsock", TAG+="uaccess", RUN+="/usr/bin/setfacl -m u:@VM_UID@:rw $env{DEVNAME}"
`
