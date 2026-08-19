package host

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	toolacl "github.com/awrenn/vm/internal/clients/acl"
	toolapparmor "github.com/awrenn/vm/internal/clients/apparmor"
	toolapt "github.com/awrenn/vm/internal/clients/apt"
	toolmodule "github.com/awrenn/vm/internal/clients/module"
	tooludev "github.com/awrenn/vm/internal/clients/udev"
	"github.com/awrenn/vm/internal/diagnostic"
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
	updateErr := m.apt().Update(ctx)
	if diagnostic.IsPrimary(updateErr, toolapt.ErrInformational) {
		m.warn("package metadata was updated, but subprocess reporting failed", updateErr)
		updateErr = nil
	}
	if err := updateErr; err != nil {
		if diagnostic.IsPrimary(err, toolapt.ErrContextCanceled) {
			code := diagnostic.CodeUnavailable
			summary := "package metadata update was canceled before it started"
			hint := "try the same host-dependencies command again"
			var aptErr *toolapt.Error
			started := errors.As(err, &aptErr) && aptErr.Started
			if errors.Is(err, context.DeadlineExceeded) {
				code = diagnostic.CodeTimeout
				summary = "package metadata update timed out before it started"
			}
			if started {
				hint = "rerun the same host-dependencies command to complete the package metadata update"
				if code == diagnostic.CodeTimeout {
					summary = "package metadata update timed out after it started"
				} else {
					summary = "package metadata update was canceled after it started"
				}
			}
			return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrResourceExhausted) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "the host is temporarily out of resources", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrLocalResource) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			hint := ""
			if errors.Is(err, toolapt.ErrRetry) {
				var aptErr *toolapt.Error
				if errors.As(err, &aptErr) && aptErr.Reason != "" {
					fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
				}
				hint = "retry the same host-dependencies command after the reported condition clears"
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a local host resource failed", Fields: fields, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrPermissionDenied) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "package metadata update was denied", Fields: fields, Hint: "run host setup as host root outside a restricted container or user namespace", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrNetworkUnavailable) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package repositories could not be reached", Fields: fields, Hint: "check network connectivity, DNS, and proxy configuration, then retry", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrRetry) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package metadata update should be retried", Fields: fields, Hint: "retry the same host-dependencies command after the reported condition clears", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrPackageStateRecoveryRequired) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package-manager recovery is required", Fields: fields, Hint: "run `sudo dpkg --configure -a`, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrRepositoryConfiguration) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "apt repository configuration is invalid", Fields: fields, Hint: "repair apt sources and signing keys, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrOperationNotSupported) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "this host OS isn't supported", Fields: fields, Cause: err, CauseSensitive: true}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrDependencyResolution) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package dependencies are broken", Fields: fields, Hint: "run `sudo apt-get --fix-broken install`, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrExternalToolFailure) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "apt-get failed", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrFailure) {
			hint := "set VM_SUBCOMMAND_DEBUG_DIR to an owner-only 0700 directory, reproduce the failure, and send the resulting debug log to the VM developers"
			var artifact interface{ DebugLogPath() string }
			if errors.As(err, &artifact) && artifact.DebugLogPath() != "" {
				hint = "send the attached debug log to the VM developers"
			}
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this is a VM bug", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Hint: hint, Cause: err}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host package metadata could not be updated", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "update package metadata"}}, Hint: "check repository connectivity and retry", Cause: err}
	}
	installErr := m.apt().Install(ctx, packages)
	if diagnostic.IsPrimary(installErr, toolapt.ErrInformational) {
		m.warn("host dependencies were installed, but subprocess reporting failed", installErr)
		installErr = nil
	}
	if err := installErr; err != nil {
		if diagnostic.IsPrimary(err, toolapt.ErrContextCanceled) {
			code := diagnostic.CodeUnavailable
			summary := "host dependency installation was canceled before it started"
			hint := "try the same host-dependencies command again"
			var aptErr *toolapt.Error
			started := errors.As(err, &aptErr) && aptErr.Started
			if errors.Is(err, context.DeadlineExceeded) {
				code = diagnostic.CodeTimeout
				summary = "host dependency installation timed out before it started"
			}
			if started {
				hint = "rerun the same host-dependencies command; if apt reports interrupted package configuration, follow its `dpkg --configure -a` recovery instruction"
				if code == diagnostic.CodeTimeout {
					summary = "host dependency installation timed out after it started"
				} else {
					summary = "host dependency installation was canceled after it started"
				}
			}
			return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrResourceExhausted) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "the host is temporarily out of resources", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrLocalResource) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			hint := ""
			if errors.Is(err, toolapt.ErrRetry) {
				var aptErr *toolapt.Error
				if errors.As(err, &aptErr) && aptErr.Reason != "" {
					fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
				}
				hint = "retry the same host-dependencies command after the reported condition clears"
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a local host resource failed", Fields: fields, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrPermissionDenied) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "host dependency installation was denied", Fields: fields, Hint: "run host setup as host root outside a restricted container or user namespace", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrNetworkUnavailable) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package repositories could not be reached", Fields: fields, Hint: "check network connectivity, DNS, and proxy configuration, then retry", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrRetry) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host dependency installation should be retried", Fields: fields, Hint: "retry the same host-dependencies command after the reported condition clears", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrPackageStateRecoveryRequired) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package-manager recovery is required", Fields: fields, Hint: "run `sudo dpkg --configure -a`, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrRepositoryConfiguration) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "apt repository configuration is invalid", Fields: fields, Hint: "repair apt sources and signing keys, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrOperationNotSupported) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "this host OS isn't supported", Fields: fields, Cause: err, CauseSensitive: true}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrDependencyResolution) {
			fields := []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}
			var aptErr *toolapt.Error
			if errors.As(err, &aptErr) && aptErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: aptErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "package dependencies are broken", Fields: fields, Hint: "run `sudo apt-get --fix-broken install`, then retry the same host-dependencies command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrExternalToolFailure) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "apt-get failed", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrFailure) {
			hint := "set VM_SUBCOMMAND_DEBUG_DIR to an owner-only 0700 directory, reproduce the failure, and send the resulting debug log to the VM developers"
			var artifact interface{ DebugLogPath() string }
			if errors.As(err, &artifact) && artifact.DebugLogPath() != "" {
				hint = "send the attached debug log to the VM developers"
			}
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this is a VM bug", Fields: []diagnostic.Field{{Label: "package manager", Value: "apt-get"}, {Label: "stage", Value: "install required packages"}}, Hint: hint, Cause: err}
		}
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
	appArmor := m.appArmor()
	appArmorAvailable, err := appArmor.Available()
	if err != nil {
		if diagnostic.IsPrimary(err, toolapparmor.ErrExecutableNotFound) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader is unavailable", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}}, Hint: "install the apparmor package, which provides apparmor_parser, and retry", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrInvalidInstallation) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader installation is invalid", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}}, Hint: "reinstall the apparmor package, which provides apparmor_parser, and retry", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrResourceExhausted) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "the host is temporarily out of resources", Fields: []diagnostic.Field{{Label: "stage", Value: "locate apparmor_parser"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrLocalResource) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a local host resource failed", Fields: []diagnostic.Field{{Label: "stage", Value: "locate apparmor_parser"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrFailure) {
			return &diagnostic.Error{
				Code: diagnostic.CodeInternal, Summary: "this is a VM bug",
				Fields: []diagnostic.Field{{Label: "stage", Value: "locate apparmor_parser"}, {Label: "system error", Value: err.Error()}},
				Hint:   "send this error and debug output to the VM developers", Cause: err, CauseSensitive: true,
			}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader availability could not be checked", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}}, Cause: err}
	}
	if !appArmorAvailable {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader is unavailable", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}}, Hint: "install AppArmor tools and retry"}
	}
	err = appArmor.Reload(ctx, m.target(filepath.Join("/etc/apparmor.d", profileName)))
	if diagnostic.IsPrimary(err, toolapparmor.ErrInformational) {
		m.warn("AppArmor profile was loaded, but subprocess reporting failed", err)
		err = nil
	}
	if err != nil {
		if diagnostic.IsPrimary(err, toolapparmor.ErrInvalidInstallation) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile loader installation is invalid", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apparmor_parser"}, {Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Hint: "reinstall the apparmor package, which provides apparmor_parser, and retry", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrContextCanceled) {
			code := diagnostic.CodeUnavailable
			summary := "AppArmor profile reload was canceled before it started"
			hint := "try the same host setup command again"
			var appArmorErr *toolapparmor.Error
			started := errors.As(err, &appArmorErr) && appArmorErr.Started
			if errors.Is(err, context.DeadlineExceeded) {
				code = diagnostic.CodeTimeout
				summary = "AppArmor profile reload timed out before it started"
			}
			if started {
				hint = "rerun the same host setup command to complete the AppArmor changes"
				if code == diagnostic.CodeTimeout {
					summary = "AppArmor profile reload timed out after it started"
				} else {
					summary = "AppArmor profile reload was canceled after it started"
				}
			}
			return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrResourceExhausted) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "the host is temporarily out of resources", Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrPermissionDenied) {
			return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "AppArmor profile could not be loaded", Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Hint: "run host setup as host root outside a restricted container or user namespace", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrOperationNotSupported) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "this host OS isn't supported", Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrLocalResource) {
			fields := []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}
			hint := ""
			if errors.Is(err, toolapparmor.ErrRetry) {
				var appArmorErr *toolapparmor.Error
				if errors.As(err, &appArmorErr) && appArmorErr.Reason != "" {
					fields = append(fields, diagnostic.Field{Label: "reason", Value: appArmorErr.Reason})
				}
				hint = "retry the same host setup command"
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a local host resource failed", Fields: fields, Hint: hint, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrRetry) {
			fields := []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}
			var appArmorErr *toolapparmor.Error
			if errors.As(err, &appArmorErr) && appArmorErr.Reason != "" {
				fields = append(fields, diagnostic.Field{Label: "reason", Value: appArmorErr.Reason})
			}
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "AppArmor profile reload was interrupted", Fields: fields, Hint: "retry the same host setup command", Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapparmor.ErrFailure) {
			hint := "set VM_SUBCOMMAND_DEBUG_DIR to an owner-only 0700 directory, reproduce the failure, and send the resulting debug log to the VM developers"
			var artifact interface{ DebugLogPath() string }
			if errors.As(err, &artifact) && artifact.DebugLogPath() != "" {
				hint = "send the attached debug log to the VM developers"
			}
			return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "this is a VM bug", Fields: []diagnostic.Field{{Label: "profile", Value: profileName}, {Label: "stage", Value: "reload AppArmor policy"}}, Hint: hint, Cause: err}
		}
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
	modules := m.modules()
	modulesAvailable, err := modules.Available()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "kernel module loader availability could not be checked", Fields: []diagnostic.Field{{Label: "expected executable", Value: "modprobe"}}, Cause: err}
	}
	if modulesAvailable {
		if err := modules.Load(ctx, "vhost_vsock"); err != nil {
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
			if diagnostic.IsPrimary(err, toolacl.ErrInformational) {
				m.warn("device ACLs were applied, but subprocess reporting failed", err)
			} else {
				code := diagnostic.CodePermission
				summary := "VM device access could not be granted"
				fields := []diagnostic.Field{{Label: "user ID", Value: strconv.Itoa(uid)}, {Label: "stage", Value: "apply device ACLs"}}
				hint := "inspect device ownership and ACL support before retrying"
				if errors.Is(err, toolacl.ErrRetry) {
					var aclErr *toolacl.Error
					if errors.As(err, &aclErr) && aclErr.Reason != "" {
						fields = append(fields, diagnostic.Field{Label: "reason", Value: aclErr.Reason})
					}
				}
				switch {
				case diagnostic.IsPrimary(err, toolacl.ErrExecutableNotFound):
					code = diagnostic.CodeUnavailable
					hint = "install the acl package, which provides setfacl, and retry"
				case diagnostic.IsPrimary(err, toolacl.ErrInvalidInstallation):
					code = diagnostic.CodeUnavailable
					hint = "reinstall the acl package, which provides setfacl, and retry"
				case diagnostic.IsPrimary(err, toolacl.ErrContextCanceled):
					code = diagnostic.CodeUnavailable
					summary = "device ACL application was canceled before it started"
					hint = "try the same host setup command again"
					var aclErr *toolacl.Error
					if errors.As(err, &aclErr) && aclErr.Started {
						summary = "device ACL application was canceled after it started"
						hint = "rerun the same host setup command to complete the ACL changes"
					}
					if errors.Is(err, context.DeadlineExceeded) {
						code = diagnostic.CodeTimeout
						if aclErr != nil && aclErr.Started {
							summary = "device ACL application timed out after it started"
						} else {
							summary = "device ACL application timed out before it started"
						}
					}
				case diagnostic.IsPrimary(err, toolacl.ErrResourceExhausted):
					code = diagnostic.CodeUnavailable
					summary = "the host is temporarily out of resources"
					hint = ""
				case diagnostic.IsPrimary(err, toolacl.ErrPermissionDenied):
					hint = "run host setup as host root outside a restricted container or user namespace"
				case diagnostic.IsPrimary(err, toolacl.ErrOperationNotSupported):
					code = diagnostic.CodeUnavailable
					summary = "this host OS isn't supported"
					hint = ""
				case diagnostic.IsPrimary(err, toolacl.ErrLocalResource):
					code = diagnostic.CodeUnavailable
					summary = "a local host resource failed"
					hint = ""
					if errors.Is(err, toolacl.ErrRetry) {
						hint = "retry the same host setup command"
					}
				case diagnostic.IsPrimary(err, toolacl.ErrRetry):
					code = diagnostic.CodeUnavailable
					summary = "device ACL application was interrupted"
					hint = "retry the same host setup command"
				case diagnostic.IsPrimary(err, toolacl.ErrFailure):
					code = diagnostic.CodeInternal
					summary = "this is a VM bug"
					hint = "set VM_SUBCOMMAND_DEBUG_DIR to an owner-only 0700 directory, reproduce the failure, and send the resulting debug log to the VM developers"
					var artifact interface{ DebugLogPath() string }
					if errors.As(err, &artifact) && artifact.DebugLogPath() != "" {
						hint = "send the attached debug log to the VM developers"
					}
				}
				return &diagnostic.Error{Code: code, Summary: summary, Fields: fields, Hint: hint, Cause: err}
			}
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
	apt := m.apt()
	available, err := apt.Available()
	if err != nil {
		if diagnostic.IsPrimary(err, toolapt.ErrOperationNotSupported) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "this host OS isn't supported", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apt-get"}, {Label: "stage", Value: "locate apt-get"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrResourceExhausted) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "the host is temporarily out of resources", Fields: []diagnostic.Field{{Label: "stage", Value: "locate apt-get"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrLocalResource) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "a local host resource failed", Fields: []diagnostic.Field{{Label: "stage", Value: "locate apt-get"}}, Cause: err}
		}
		if diagnostic.IsPrimary(err, toolapt.ErrFailure) {
			return &diagnostic.Error{
				Code: diagnostic.CodeInternal, Summary: "this is a VM bug",
				Fields: []diagnostic.Field{{Label: "stage", Value: "locate apt-get"}, {Label: "system error", Value: err.Error()}},
				Hint:   "send this error and debug output to the VM developers", Cause: err, CauseSensitive: true,
			}
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host package manager availability could not be checked", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apt-get"}}, Cause: err}
	}
	if !available {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "this host OS isn't supported", Fields: []diagnostic.Field{{Label: "expected executable", Value: "apt-get"}, {Label: "stage", Value: "locate apt-get"}}}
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

func (m *SetupManager) warn(summary string, err error) {
	detail := strings.ReplaceAll(err.Error(), "\n", "\n  ")
	if m.Stderr != nil {
		if _, writeErr := fmt.Fprintf(m.Stderr, "warning: %s\n  %s\n", summary, detail); writeErr == nil {
			return
		} else {
			log.Printf("host setup warning could not be written: %v", writeErr)
		}
	}
	log.Printf("warning: %s: %s", summary, detail)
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
