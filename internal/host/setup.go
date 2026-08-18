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

	toolacl "github.com/awrenn/vm/internal/tool/acl"
	toolapparmor "github.com/awrenn/vm/internal/tool/apparmor"
	toolapt "github.com/awrenn/vm/internal/tool/apt"
	toolmodule "github.com/awrenn/vm/internal/tool/module"
	tooludev "github.com/awrenn/vm/internal/tool/udev"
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
	fmt.Fprintf(m.Stdout, "Package manager: apt-get\nRequired packages: %s\n", strings.Join(RuntimePackages, " "))
	fmt.Fprintln(m.Stdout, "Optional dependency: packer (install separately when building images)")
	packages := append([]string(nil), RuntimePackages...)
	if buildTools {
		packages = append(packages, BuildPackages...)
		fmt.Fprintf(m.Stdout, "Image-build packages: %s\n", strings.Join(BuildPackages, " "))
	}
	if !install {
		fmt.Fprintln(m.Stdout, "No changes made. Run `sudo vm host deps --install` to install required packages.")
		return nil
	}
	if m.effectiveUID() != 0 {
		return errors.New("host dependency installation requires root; retry with sudo")
	}
	if err := m.apt().Update(ctx); err != nil {
		return fmt.Errorf("update host package metadata: %w", err)
	}
	if err := m.apt().Install(ctx, packages); err != nil {
		return fmt.Errorf("install host dependencies: %w", err)
	}
	fmt.Fprintln(m.Stdout, "Host runtime dependencies installed.")
	return nil
}

func (m *SetupManager) Setup(ctx context.Context, options SetupOptions) error {
	if err := m.validatePlatform(); err != nil {
		return err
	}
	executable, err := m.executable()
	if err != nil {
		return fmt.Errorf("locate current vm executable: %w", err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return fmt.Errorf("resolve current vm executable: %w", err)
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
	fmt.Fprintf(m.Stdout, "Mode: %s\nExecutable attachment: %s\nDevice ACL user: %d\n", mode, attachment, uid)
	if !options.SkipDeps {
		fmt.Fprintf(m.Stdout, "Dependencies: %s\n", strings.Join(RuntimePackages, " "))
	}
	fmt.Fprintf(m.Stdout, "AppArmor profile: /etc/apparmor.d/%s\n", profileName)
	fmt.Fprintf(m.Stdout, "Device rule: /etc/udev/rules.d/70-vm-uaccess-%d.rules\n", uid)
	if !options.Apply {
		fmt.Fprintln(m.Stdout, "No changes made. Re-run with `sudo vm host setup --apply` after reviewing this plan.")
		return nil
	}
	if m.effectiveUID() != 0 {
		return errors.New("host setup requires root; retry with sudo")
	}
	if !options.SkipDeps {
		if err := m.Dependencies(ctx, true, false); err != nil {
			return err
		}
	}
	if !options.Development {
		data, err := os.ReadFile(executable)
		if err != nil {
			return fmt.Errorf("read current vm executable: %w", err)
		}
		if err := m.installFile("/usr/local/bin/vm", data, 0o755); err != nil {
			return fmt.Errorf("install vm executable: %w", err)
		}
	}
	profile := appArmorProfile(profileName, attachment)
	if err := m.installFile(filepath.Join("/etc/apparmor.d", profileName), []byte(profile), 0o644); err != nil {
		return fmt.Errorf("install AppArmor profile: %w", err)
	}
	if !m.appArmor().Available() {
		return errors.New("apparmor_parser is unavailable after dependency installation")
	}
	if err := m.appArmor().Reload(ctx, m.target(filepath.Join("/etc/apparmor.d", profileName))); err != nil {
		return fmt.Errorf("load AppArmor profile: %w", err)
	}
	rule := strings.ReplaceAll(udevRule, "@VM_UID@", strconv.Itoa(uid))
	rulePath := fmt.Sprintf("/etc/udev/rules.d/70-vm-uaccess-%d.rules", uid)
	if err := m.installFile(rulePath, []byte(rule), 0o644); err != nil {
		return fmt.Errorf("install device ACL rule: %w", err)
	}
	if err := m.udev().ReloadRules(ctx); err != nil {
		return fmt.Errorf("reload udev rules: %w", err)
	}
	if m.modules().Available() {
		if err := m.modules().Load(ctx, "vhost_vsock"); err != nil {
			return fmt.Errorf("load vhost_vsock: %w", err)
		}
	}
	var devices []string
	for _, path := range []string{"/dev/kvm", "/dev/vhost-vsock"} {
		if _, err := m.stat(m.target(path)); err == nil {
			devices = append(devices, m.target(path))
		}
	}
	if len(devices) != 0 {
		if err := m.acl().GrantReadWrite(ctx, uid, devices); err != nil {
			return fmt.Errorf("grant immediate VM device access: %w", err)
		}
	}
	fmt.Fprintln(m.Stdout, "Host setup complete. Run `vm doctor` as the invoking user to verify readiness.")
	return nil
}

func (m *SetupManager) validatePlatform() error {
	if m.GOOS != "linux" {
		return fmt.Errorf("host setup supports Linux; current OS is %s", m.GOOS)
	}
	if m.GOARCH != "amd64" {
		return fmt.Errorf("automatic host dependency installation currently supports amd64; current architecture is %s", m.GOARCH)
	}
	if !m.apt().Available() {
		return errors.New("automatic host dependency installation currently requires apt-get")
	}
	return nil
}

func (m *SetupManager) invokingUID(explicit int) (int, error) {
	if explicit < 0 {
		return 0, errors.New("user ID must not be negative")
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
		return 0, errors.New("cannot identify the invoking user; run through sudo or pass --user-id")
	}
	return uid, nil
}

func (m *SetupManager) installFile(path string, data []byte, mode os.FileMode) error {
	path = m.target(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".vm-install-*")
	if err != nil {
		return err
	}
	temporary := file.Name()
	defer os.Remove(temporary)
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
