package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/backend"
	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	vmbuild "github.com/awrenn/vm/internal/build"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/pairing"
	vmprobe "github.com/awrenn/vm/internal/probe"
	vmprofile "github.com/awrenn/vm/internal/profile"
	"github.com/awrenn/vm/internal/projectconfig"
	"github.com/awrenn/vm/internal/readiness"
	vmreconcile "github.com/awrenn/vm/internal/reconcile"
	vmshell "github.com/awrenn/vm/internal/shell"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vsock"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

const version = "0.0.0-dev"

type CLI struct {
	Stdout             io.Writer
	Stderr             io.Writer
	Store              *state.Store
	Backend            backend.VM
	Network            vmnetwork.Manager
	Builder            ImageBuilder
	Disk               disk.Cloner
	Dialer             readiness.Dialer
	Ready              ReadyWaiter
	Probes             ProbeRunner
	ShellRunner        vmshell.Runner
	Stdin              io.Reader
	Profiles           vmprofile.Resolver
	Reconciler         RuntimeReconciler
	PairRuntime        pairing.Runtime
	PairEndpoints      pairing.EndpointDiscoverer
	HostSetup          HostSetupManager
	stackOwner         string
	stackProbeOverride *domain.ProbeOverride
	stackEnv           map[string]string
}

type ImageBuilder interface {
	Build(context.Context, string, map[string]string) (domain.Image, error)
}

type ReadyWaiter interface {
	Wait(context.Context, domain.Machine) error
}

type ProbeRunner interface {
	Check(context.Context, domain.Machine, string) domain.ProbeObservation
	Wait(context.Context, domain.Machine, string) (domain.ProbeObservation, error)
}

type RuntimeReconciler interface {
	Reconcile(context.Context) error
}

type runtimeReconcilerFunc func(context.Context) error

func (fn runtimeReconcilerFunc) Reconcile(ctx context.Context) error { return fn(ctx) }

func New(stdout, stderr io.Writer) *CLI {
	dir, err := state.DefaultDir()
	if err != nil {
		dir = ""
	}
	runtimeDir := filepath.Join(os.TempDir(), fmt.Sprintf("vm-%d", os.Getuid()))
	store := state.New(dir)
	dialer := vsock.Dialer{}
	networkManager := vmnetwork.NewLinuxManager(store, runtimeDir)
	c := &CLI{
		Stdin: os.Stdin, Stdout: stdout, Stderr: stderr, Store: store,
		Backend: qemubackend.New(runtimeDir),
		Network: networkManager,
		Builder: vmbuild.NewPacker(), Disk: disk.NewQEMUImg(),
		Dialer: dialer, ShellRunner: vmshell.ExecRunner{},
		Profiles:      vmprofile.NewResolver(),
		PairEndpoints: pairing.HostEndpointDiscoverer{},
	}
	c.PairRuntime = networkManager
	c.HostSetup = host.NewSetupManager(stdout, stderr)
	c.Probes = vmprobe.Runner{Providers: map[string]vmprobe.Provider{
		"ssh":         vmprobe.SSHProvider{Dialer: dialer, StateDir: store.Dir()},
		"guest-agent": vmprobe.GuestAgentProvider{},
		"http":        vmprobe.HTTPProvider{Dialer: dialer},
		"cloud-init":  vmprobe.CloudInitProvider{},
	}}
	c.Reconciler = runtimeReconcilerFunc(func(ctx context.Context) error {
		reconciler := vmreconcile.New(c.Store, c.Network)
		return reconciler.Reconcile(ctx)
	})
	return c
}

func (c *CLI) Run(args []string) int {
	args, stateDir, err := parseGlobalOptions(args)
	if err != nil {
		fmt.Fprintf(c.Stderr, "vm: %v\n", err)
		return 2
	}
	if stateDir == "" {
		config, err := projectconfig.Discover("")
		if err != nil {
			fmt.Fprintf(c.Stderr, "vm: load project config: %v\n", err)
			return 2
		}
		stateDir = config.StateDir
	}
	if stateDir != "" {
		c.useStateDir(stateDir)
	}
	defer c.Store.Close() //nolint:errcheck
	if len(args) == 0 {
		c.printHelp(c.Stderr)
		return 2
	}
	if c.Reconciler != nil && commandUsesRuntimeState(args) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := c.Reconciler.Reconcile(ctx); err != nil {
			return c.fail(fmt.Errorf("reconcile runtime state: %w", err))
		}
	}

	switch args[0] {
	case "help", "-h", "--help":
		c.printHelp(c.Stdout)
		return 0
	case "version", "--version":
		fmt.Fprintf(c.Stdout, "vm %s\n", version)
		return 0
	case "doctor":
		return c.doctor()
	case "host":
		return c.host(args[1:])
	case "create":
		return c.create(args[1:])
	case "list", "ls":
		return c.list(args[1:])
	case "clone":
		return c.clone(args[1:])
	case "destroy", "rm":
		return c.destroy(args[1:])
	case "publish":
		return c.publish(args[1:])
	case "unpublish":
		return c.unpublish(args[1:])
	case "start", "stop", "freeze", "unfreeze":
		return c.lifecycle(args[0], args[1:])
	case "network":
		return c.network(args[1:])
	case "build":
		return c.build(args[1:])
	case "image", "images":
		return c.images(args[1:])
	case "run":
		return c.run(args[1:])
	case "completion":
		return c.completion(args[1:])
	case "__complete":
		return c.complete(args[1:])
	case "shell":
		return c.shell(args[1:])
	case "health":
		return c.health(args[1:])
	case "inspect":
		return c.inspect(args[1:])
	case "_vsock-connect":
		return c.vsockConnect(args[1:])
	case "_tap-open":
		return c.tapOpen(args[1:])
	case "profiles":
		return c.profiles(args[1:])
	case "stack":
		return c.stack(args[1:])
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown command %q\n\n", args[0])
		c.printHelp(c.Stderr)
		return 2
	}
}

func parseGlobalOptions(args []string) ([]string, string, error) {
	if len(args) == 0 {
		return args, "", nil
	}
	if args[0] == "--state-dir" {
		if len(args) < 2 || args[1] == "" {
			return nil, "", errors.New("--state-dir requires a path")
		}
		return args[2:], args[1], nil
	}
	if strings.HasPrefix(args[0], "--state-dir=") {
		dir := strings.TrimPrefix(args[0], "--state-dir=")
		if dir == "" {
			return nil, "", errors.New("--state-dir requires a path")
		}
		return args[1:], dir, nil
	}
	return args, "", nil
}

func (c *CLI) useStateDir(dir string) {
	_ = c.Store.Close()
	store := state.New(dir)
	c.Store = store
	if manager, ok := c.Network.(*vmnetwork.LinuxManager); ok {
		manager.Store = store
	}
	switch runner := c.Probes.(type) {
	case vmprobe.Runner:
		setSSHProbeStateDir(runner, store.Dir())
		c.Probes = runner
	case *vmprobe.Runner:
		setSSHProbeStateDir(*runner, store.Dir())
	}
}

func setSSHProbeStateDir(runner vmprobe.Runner, dir string) {
	provider, ok := runner.Providers["ssh"].(vmprobe.SSHProvider)
	if !ok {
		return
	}
	provider.StateDir = dir
	runner.Providers["ssh"] = provider
}

func (c *CLI) tapOpen(args []string) int {
	if len(args) != 2 {
		return 2
	}
	fd, err := strconv.Atoi(args[1])
	if err != nil || fd < 3 {
		return 2
	}
	if err := vmnetwork.SendTapFile(args[0], fd); err != nil {
		return c.fail(fmt.Errorf("open TAP: %w", err))
	}
	return 0
}

func commandUsesRuntimeState(args []string) bool {
	command := args[0]
	if command == "stack" && len(args) > 1 {
		switch args[1] {
		case "validate", "config", "build":
			return false
		}
	}
	if command == "network" && len(args) > 1 && args[1] == "pair" {
		return false
	}
	switch command {
	case "help", "-h", "--help", "version", "--version", "doctor", "host", "build", "completion", "__complete", "_tap-open", "profiles":
		return false
	case "create", "list", "ls", "clone", "destroy", "rm", "publish", "unpublish", "start", "stop", "freeze", "unfreeze", "network", "image", "images", "run", "shell", "health", "_vsock-connect", "stack":
		return true
	default:
		return false
	}
}

func (c *CLI) build(args []string) int {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	tag := flags.String("t", "", "image tag")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *tag == "" || flags.NArg() != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm build -t <tag> <directory>")
		return 2
	}
	if err := c.Store.CheckImageBuild(*tag); err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	image, err := c.Builder.Build(ctx, flags.Arg(0), map[string]string{
		"vm_ssh_authorized_key":   strings.TrimSpace(sshIdentity.PublicKey),
		"vm_ssh_private_key_file": sshIdentity.PrivateKeyPath,
	})
	if err != nil {
		return c.fail(err)
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	image.ID, image.Tag, image.CreatedAt = id, *tag, time.Now().UTC()
	image, err = c.Store.PublishImage(image)
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) images(args []string) int {
	if len(args) == 0 {
		return c.imagesList(nil)
	}
	if strings.HasPrefix(args[0], "-") {
		return c.imagesList(args)
	}
	switch args[0] {
	case "list", "ls":
		return c.imagesList(args[1:])
	case "delete", "rm":
		return c.imagesDelete(args[1:])
	case "prune":
		return c.imagesPrune(args[1:])
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown images command %q\n", args[0])
		return 2
	}
}

func (c *CLI) imagesList(args []string) int {
	flags := flag.NewFlagSet("images list", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only image IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only image IDs")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm images list [-q]")
		return 2
	}
	images, err := c.Store.ListImages()
	if err != nil {
		return c.fail(err)
	}
	if quiet {
		for _, image := range images {
			fmt.Fprintln(c.Stdout, image.Hash)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "HASH\tNAME\tVERSION\tCREATED\tCURRENT")
	for _, image := range images {
		current := ""
		if image.Current {
			current = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", shortHash(image.Hash), image.Tag,
			image.Version, image.CreatedAt.UTC().Format(time.RFC3339), current)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) imagesDelete(args []string) int {
	flags := flag.NewFlagSet("images delete", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	force := flags.Bool("f", false, "destroy dependent machines and their storage")
	flags.BoolVar(force, "force", false, "destroy dependent machines and their storage")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm images delete [--force] <name|hash> [name|hash...]")
		return 2
	}
	for _, target := range flags.Args() {
		images, err := c.Store.RemoveImage(target)
		if *force && errors.Is(err, state.ErrImageInUse) {
			var inUse *state.ImageInUseError
			if !errors.As(err, &inUse) {
				return c.fail(err)
			}
			if err := c.destroyImageMachines(inUse.Machines); err != nil {
				return c.fail(err)
			}
			images, err = c.Store.RemoveImage(target)
		}
		if err != nil {
			return c.fail(err)
		}
		if err := c.removeImageArtifacts(images); err != nil {
			return c.fail(err)
		}
		for _, image := range images {
			fmt.Fprintln(c.Stdout, image.Hash)
		}
	}
	return 0
}

func (c *CLI) imagesPrune(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm images prune")
		return 2
	}
	images, err := c.Store.PruneImages()
	if err != nil {
		return c.fail(err)
	}
	if err := c.removeImageArtifacts(images); err != nil {
		return c.fail(err)
	}
	for _, image := range images {
		fmt.Fprintln(c.Stdout, image.Hash)
	}
	return 0
}

func (c *CLI) removeImageArtifacts(images []domain.Image) error {
	remaining, err := c.Store.ListImages()
	if err != nil {
		return err
	}
	retainedPaths := make(map[string]struct{}, len(remaining))
	for _, image := range remaining {
		if image.DiskPath != "" {
			retainedPaths[image.DiskPath] = struct{}{}
		}
	}
	removedPaths := make(map[string]struct{}, len(images))
	for _, image := range images {
		path := image.DiskPath
		if path == "" {
			continue
		}
		if _, retained := retainedPaths[path]; retained {
			continue
		}
		if _, removed := removedPaths[path]; removed {
			continue
		}
		if image.Managed {
			expected := filepath.Join(c.Store.Dir(), "images", strings.TrimPrefix(image.Hash, "sha256:"))
			if filepath.Clean(filepath.Dir(path)) != filepath.Clean(expected) || !strings.HasPrefix(filepath.Base(path), "disk.") {
				return fmt.Errorf("refuse to remove managed image artifact outside its hash directory: %q", path)
			}
			if err := os.RemoveAll(expected); err != nil {
				return fmt.Errorf("remove managed image artifact %q: %w", path, err)
			}
		} else if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove legacy image artifact %q: %w", path, err)
		}
		removedPaths[path] = struct{}{}
	}
	return nil
}

func (c *CLI) run(args []string) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	name := flags.String("name", "", "machine name")
	var networkNames, ips, macs, publications stringList
	flags.Var(&networkNames, "network", "repeatable flat L2 network name")
	flags.Var(&ips, "ip", "repeatable [network:]guest address in CIDR notation")
	flags.Var(&macs, "mac", "repeatable [network:]guest MAC address override")
	flags.Var(&publications, "publish", "repeatable HOST_PORT:GUEST_PORT TCP publication")
	allowEgress := flags.Bool("allow-egress", false, "add a host-provided egress NIC")
	probesFile := flags.String("probes-file", "", "JSON or YAML readiness and health overrides")
	waitReady := flags.Bool("wait-ready", false, "wait for guest readiness")
	readyTimeout := flags.Duration("ready-timeout", 30*time.Minute, "maximum guest readiness wait")
	attach := flags.Bool("attach", false, "attach to the machine console")
	profileName := flags.String("profile", "", "Go-authored hardware profile")
	cpus := flags.Int("cpus", 0, "virtual CPU override")
	memory := flags.Int("memory", 0, "memory override in MiB")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *name == "" || flags.NArg() != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm run --name <name> [options] <image>")
		return 2
	}
	if *attach {
		fmt.Fprintln(c.Stderr, "vm: --attach is not implemented yet")
		return 1
	}
	image, err := c.Store.ResolveImage(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	probeOverride := c.stackProbeOverride
	if *probesFile != "" {
		probeOverride, err = vmprobe.ReadOverride(*probesFile)
		if err != nil {
			return c.fail(err)
		}
	}
	effectiveProbes := vmprobe.Resolve(image.Probes, probeOverride)
	if *waitReady && c.Ready == nil && (effectiveProbes == nil || effectiveProbes.Readiness == nil) {
		return c.fail(fmt.Errorf("image %q and probes override provide no readiness probe", image.Tag))
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	machineDir := filepath.Join(c.Store.Dir(), "machines", id)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	diskPath, err := c.Disk.Clone(ctx, image, machineDir)
	if err != nil {
		return c.fail(err)
	}
	nics, err := buildMachineNICs(c.Store, id, networkNames, ips, macs)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	parsedPublications, err := parseRunPublications(publications)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	if len(parsedPublications) != 0 && !*allowEgress {
		_ = os.RemoveAll(machineDir)
		return c.fail(errors.New("--publish requires --allow-egress"))
	}
	machine := domain.Machine{
		ID: id, Name: *name, Image: image.Tag, BackingImageID: image.ID,
		BackingImageHash: image.Hash, DiskPath: diskPath,
		Arch: image.Arch, CPUs: image.CPUs, MemoryMiB: image.MemoryMiB,
		NICs:        nics,
		AllowEgress: *allowEgress, Publications: parsedPublications, BootOnceNetwork: image.BootOnceNetwork,
		VsockCID: vsock.CIDForID(id), SSHUser: image.SSHUser,
		ImageProbes: image.Probes, ProbeOverride: probeOverride, Probes: effectiveProbes,
		Env:   maps.Clone(c.stackEnv),
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
		Stack: c.stackOwner,
	}
	if *profileName != "" {
		definition, err := c.Profiles.Resolve(ctx, *profileName)
		if err != nil {
			_ = os.RemoveAll(machineDir)
			return c.fail(err)
		}
		applyProfile(&machine, definition)
	}
	if *cpus != 0 {
		machine.CPUs = *cpus
	}
	if *memory != 0 {
		machine.MemoryMiB = *memory
	}
	if machine.CPUs < 1 || machine.MemoryMiB < 1 {
		_ = os.RemoveAll(machineDir)
		return c.fail(errors.New("CPU and memory values must be positive"))
	}
	machine.ConfigDrivePath, err = guestenv.CreateConfigDrive(machineDir, machine.ID, machine.Env)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	if err := c.Store.Add(machine); err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	running, err := service.Start(ctx, machine.ID)
	if err != nil {
		_, _ = c.Store.Update(machine.ID, func(current *domain.Machine) error {
			current.Publications = nil
			return nil
		})
		_, _ = c.Store.Remove(machine.ID)
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	if *waitReady {
		readyCtx, readyCancel := context.WithTimeout(context.Background(), *readyTimeout)
		defer readyCancel()
		if c.Ready != nil {
			if err := c.Ready.Wait(readyCtx, running); err != nil {
				return c.fail(err)
			}
		} else {
			observation, waitErr := c.Probes.Wait(readyCtx, running, "readiness")
			if saveErr := c.saveObservation(running.ID, observation); saveErr != nil {
				return c.fail(saveErr)
			}
			if waitErr != nil {
				return c.fail(waitErr)
			}
		}
	}
	fmt.Fprintln(c.Stdout, running.ID)
	return 0
}

func (c *CLI) shell(args []string) int {
	if len(args) < 1 || (len(args) > 1 && (args[1] != "--" || len(args) == 2)) {
		fmt.Fprintln(c.Stderr, "usage: vm shell <machine> [-- <command> [args...]]")
		return 2
	}
	machine, err := c.Store.Resolve(args[0])
	if err != nil {
		return c.fail(err)
	}
	if machine.State != domain.MachineRunning {
		return c.fail(fmt.Errorf("machine %q is %s, want running", machine.Name, machine.State))
	}
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	executable, err := os.Executable()
	if err != nil {
		return c.fail(fmt.Errorf("locate vm executable: %w", err))
	}
	client := vmshell.Client{
		VMExecutable: executable,
		Identity:     sshIdentity, Runner: c.ShellRunner,
		Stdin: c.Stdin, Stdout: c.Stdout, Stderr: c.Stderr,
	}
	var remoteCommand []string
	if len(args) > 1 {
		remoteCommand = args[2:]
	}
	if err := client.Open(machine, remoteCommand); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code := exitErr.ExitCode()
			if code > 0 {
				return code
			}
		}
		return c.fail(err)
	}
	return 0
}

func (c *CLI) health(args []string) int {
	flags := flag.NewFlagSet("health", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	wait := flags.Bool("wait", false, "retry until healthy")
	timeout := flags.Duration("timeout", 2*time.Minute, "overall health-check deadline")
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print stable name and status fields only")
	flags.BoolVar(&quiet, "quiet", false, "print stable name and status fields only")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() == 0 || *timeout <= 0 {
		fmt.Fprintln(c.Stderr, "usage: vm health [--wait] [--timeout <duration>] [-q] <machine> [machine...]")
		return 2
	}
	failed := false
	for _, target := range flags.Args() {
		machine, err := c.Store.Resolve(target)
		if err != nil {
			fmt.Fprintf(c.Stderr, "vm: %v\n", err)
			failed = true
			continue
		}
		status, detail := string(domain.ProbeUnknown), ""
		if machine.State != domain.MachineRunning {
			status, detail, failed = string(machine.State), "QEMU is not running", true
		} else if machine.Probes == nil || machine.Probes.Health == nil {
			status, detail, failed = string(domain.ProbeUnknown), "no health probe registered", true
		} else if c.Probes == nil {
			status, detail, failed = string(domain.ProbeUnavailable), "probe runner is unavailable", true
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), *timeout)
			var observation domain.ProbeObservation
			if *wait {
				observation, err = c.Probes.Wait(ctx, machine, "health")
			} else {
				observation = c.Probes.Check(ctx, machine, "health")
			}
			cancel()
			if saveErr := c.saveObservation(machine.ID, observation); saveErr != nil {
				return c.fail(saveErr)
			}
			status, detail = string(observation.Status), observation.Detail
			if err != nil || observation.Status != domain.ProbeHealthy {
				failed = true
			}
		}
		if quiet {
			fmt.Fprintf(c.Stdout, "%s\t%s\n", machine.Name, status)
		} else {
			fmt.Fprintf(c.Stdout, "%s\t%s\t%s\n", machine.Name, status, detail)
		}
	}
	if failed {
		return 1
	}
	return 0
}

func (c *CLI) inspect(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm inspect <machine>")
		return 2
	}
	machine, err := c.Store.Resolve(args[0])
	if err != nil {
		return c.fail(err)
	}
	encoder := json.NewEncoder(c.Stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(machine); err != nil {
		return c.fail(err)
	}
	return 0
}

func (c *CLI) saveObservation(target string, observation domain.ProbeObservation) error {
	_, err := c.Store.Update(target, func(machine *domain.Machine) error {
		if machine.Runtime == nil || observation.BootID != machine.Runtime.BootID {
			return fmt.Errorf("discard stale %s observation for machine %q", observation.Kind, machine.Name)
		}
		copy := observation
		copy.Detail = vmprobe.BoundDetail(copy.Detail)
		if observation.Kind == "health" {
			machine.HealthObservation = &copy
		} else {
			machine.ReadinessObservation = &copy
		}
		return nil
	})
	return err
}

func (c *CLI) vsockConnect(args []string) int {
	if len(args) != 2 {
		fmt.Fprintln(c.Stderr, "vm: internal vsock proxy requires CID and port")
		return 2
	}
	cid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil {
		return c.fail(fmt.Errorf("invalid vsock CID: %w", err))
	}
	port, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		return c.fail(fmt.Errorf("invalid vsock port: %w", err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	conn, err := c.Dialer.DialContext(ctx, uint32(cid), uint32(port))
	if err != nil {
		return c.fail(err)
	}
	defer conn.Close()
	writeDone := make(chan error, 1)
	go func() {
		_, err := io.Copy(conn, c.Stdin)
		writeDone <- err
	}()
	if _, err := io.Copy(c.Stdout, conn); err != nil {
		return c.fail(err)
	}
	select {
	case err := <-writeDone:
		if err != nil {
			return c.fail(err)
		}
	default:
	}
	return 0
}

func (c *CLI) lifecycle(command string, args []string) int {
	if len(args) != 1 {
		fmt.Fprintf(c.Stderr, "usage: vm %s <machine>\n", command)
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	var machine domain.Machine
	var err error
	switch command {
	case "start":
		machine, err = service.Start(ctx, args[0])
	case "stop":
		machine, err = service.Stop(ctx, args[0])
	case "freeze":
		machine, err = service.Freeze(ctx, args[0])
	case "unfreeze":
		machine, err = service.Unfreeze(ctx, args[0])
	}
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "%s\n", machine.ID)
	return 0
}

func (c *CLI) create(args []string) int {
	flags := flag.NewFlagSet("create", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	name := flags.String("name", "", "machine name")
	var networkNames, ips, macs stringList
	flags.Var(&networkNames, "network", "repeatable flat L2 network name")
	flags.Var(&ips, "ip", "repeatable [network:]guest address in CIDR notation")
	flags.Var(&macs, "mac", "repeatable [network:]guest MAC address override")
	image := flags.String("image", "", "image tag or ID")
	profileName := flags.String("profile", "default", "Go-authored hardware profile")
	arch := flags.String("arch", "", "machine architecture override")
	cpus := flags.Int("cpus", 0, "virtual CPU override")
	memory := flags.Int("memory", 0, "memory override in MiB")
	allowEgress := flags.Bool("allow-egress", false, "add a host-provided egress NIC")
	probesFile := flags.String("probes-file", "", "JSON or YAML readiness and health overrides")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if *name == "" || flags.NArg() != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm create --name <name> [--image <image>]")
		return 2
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	definition, err := c.Profiles.Resolve(ctx, *profileName)
	if err != nil {
		return c.fail(err)
	}
	nics, err := buildMachineNICs(c.Store, id, networkNames, ips, macs)
	if err != nil {
		return c.fail(err)
	}
	machine := domain.Machine{
		ID: id, Name: *name, Image: *image,
		NICs: nics, AllowEgress: *allowEgress,
		VsockCID: vsock.CIDForID(id), SSHUser: "vm",
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
	}
	var registeredImage *domain.Image
	if *image != "" {
		registered, resolveErr := c.Store.ResolveImage(*image)
		if resolveErr != nil {
			return c.fail(resolveErr)
		}
		registeredImage = &registered
		machine.Image = registered.Tag
		machine.BackingImageID = registered.ID
		machine.BackingImageHash = registered.Hash
		machine.SSHUser = registered.SSHUser
		machine.ImageProbes = registered.Probes
		machine.BootOnceNetwork = registered.BootOnceNetwork
	}
	if *probesFile != "" {
		override, readErr := vmprobe.ReadOverride(*probesFile)
		if readErr != nil {
			return c.fail(readErr)
		}
		machine.ProbeOverride = override
	}
	machine.Probes = vmprobe.Resolve(machine.ImageProbes, machine.ProbeOverride)
	applyProfile(&machine, definition)
	if *arch != "" {
		machine.Arch = *arch
	}
	if *cpus != 0 {
		machine.CPUs = *cpus
	}
	if *memory != 0 {
		machine.MemoryMiB = *memory
	}
	if machine.CPUs < 1 || machine.MemoryMiB < 1 {
		fmt.Fprintln(c.Stderr, "vm: --cpus and --memory must be positive")
		return 2
	}
	var machineDir string
	if registeredImage != nil {
		machineDir = filepath.Join(c.Store.Dir(), "machines", id)
		diskPath, cloneErr := c.Disk.Clone(ctx, *registeredImage, machineDir)
		if cloneErr != nil {
			_ = os.RemoveAll(machineDir)
			return c.fail(cloneErr)
		}
		machine.DiskPath = diskPath
	}
	if err := c.Store.Add(machine); err != nil {
		if machineDir != "" {
			_ = os.RemoveAll(machineDir)
		}
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, machine.ID)
	return 0
}

func requestedMAC(raw, id string) (string, error) {
	if raw == "" {
		return vmnetwork.MACForID(id), nil
	}
	mac, err := net.ParseMAC(raw)
	if err != nil || len(mac) != 6 {
		return "", fmt.Errorf("invalid MAC address %q", raw)
	}
	if mac[0]&1 != 0 {
		return "", fmt.Errorf("MAC address %q is multicast", raw)
	}
	return mac.String(), nil
}

type stringList []string

func (values *stringList) String() string { return strings.Join(*values, ",") }
func (values *stringList) Set(value string) error {
	*values = append(*values, value)
	return nil
}

func buildMachineNICs(store *state.Store, machineID string, networkNames, ips, macs []string) ([]domain.MachineNIC, error) {
	if len(networkNames) == 0 {
		networkNames = []string{"default"}
	}
	nics := make([]domain.MachineNIC, 0, len(networkNames))
	byName := make(map[string]int, len(networkNames))
	for _, requestedName := range networkNames {
		if _, duplicate := byName[requestedName]; duplicate {
			return nil, fmt.Errorf("network %q is attached more than once", requestedName)
		}
		network, err := vmnetwork.Resolve(store, requestedName)
		if err != nil {
			return nil, err
		}
		byName[requestedName] = len(nics)
		nics = append(nics, domain.MachineNIC{
			NetworkID: network.ID, NetworkName: network.Name,
			MAC: vmnetwork.MACForAttachment(machineID, network.ID),
		})
	}
	for _, raw := range ips {
		index, value, err := attachmentValue(raw, networkNames, byName, "IP")
		if err != nil {
			return nil, err
		}
		if nics[index].IP != "" {
			return nil, fmt.Errorf("network %q has more than one IP", networkNames[index])
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, fmt.Errorf("invalid IP address %q: %w", value, err)
		}
		nics[index].IP = prefix.String()
	}
	configuredMAC := make(map[int]bool, len(macs))
	for _, raw := range macs {
		index, value, err := attachmentValue(raw, networkNames, byName, "MAC")
		if err != nil {
			return nil, err
		}
		if configuredMAC[index] {
			return nil, fmt.Errorf("network %q has more than one MAC", networkNames[index])
		}
		nics[index].MAC, err = requestedMAC(value, machineID)
		if err != nil {
			return nil, err
		}
		configuredMAC[index] = true
	}
	return nics, nil
}

func attachmentValue(raw string, networkNames []string, byName map[string]int, kind string) (int, string, error) {
	for _, name := range networkNames {
		if value, found := strings.CutPrefix(raw, name+":"); found {
			if value == "" {
				return 0, "", fmt.Errorf("%s for network %q is empty", kind, name)
			}
			return byName[name], value, nil
		}
	}
	if len(networkNames) == 1 {
		return 0, raw, nil
	}
	return 0, "", fmt.Errorf("%s %q must name an attached network as <network>:%s", kind, raw, strings.ToLower(kind))
}

func (c *CLI) profiles(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm profiles")
		return 2
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tARCH\tCPUS\tMEMORY\tNIC\tDESCRIPTION")
	for _, definition := range c.Profiles.Builtins() {
		fmt.Fprintf(w, "%s\t%s\t%d\t%dMiB\t%s\t%s\n", definition.Name, definition.Arch,
			definition.CPUs, definition.MemoryMiB, definition.NICModel, definition.Description)
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func applyProfile(machine *domain.Machine, definition profileapi.Definition) {
	machine.Profile = definition.Name
	machine.Arch = definition.Arch
	machine.MachineType = definition.MachineType
	machine.CPUModel = definition.CPUModel
	machine.NICModel = definition.NICModel
	machine.Firmware = definition.Firmware
	if definition.CPUs > 0 {
		machine.CPUs = definition.CPUs
	}
	if definition.MemoryMiB > 0 {
		machine.MemoryMiB = definition.MemoryMiB
	}
}

func (c *CLI) network(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm network <create|list|inspect|export|hide|reconcile|destroy|pair> [options]")
		return 2
	}
	switch args[0] {
	case "pair":
		return c.networkPair(args[1:])
	case "export":
		return c.networkExport(args[1:])
	case "hide":
		return c.networkHide(args[1:])
	case "inspect":
		return c.networkInspect(args[1:])
	case "reconcile":
		return c.networkReconcile(args[1:])
	case "create":
		flags := flag.NewFlagSet("network create", flag.ContinueOnError)
		flags.SetOutput(c.Stderr)
		mtu := flags.Int("mtu", 1500, "network MTU")
		if err := flags.Parse(args[1:]); err != nil {
			return 2
		}
		if flags.NArg() != 1 || *mtu < 576 || *mtu > 65535 {
			fmt.Fprintln(c.Stderr, "usage: vm network create [--mtu <576-65535>] <name>")
			return 2
		}
		id, err := identifier.New()
		if err != nil {
			return c.fail(err)
		}
		network := domain.Network{ID: id, Name: flags.Arg(0), Bridge: linuxInterfaceName("vmb", id), MTU: *mtu, CreatedAt: time.Now().UTC(), Stack: c.stackOwner}
		if err := c.Store.AddNetwork(network); err != nil {
			return c.fail(err)
		}
		fmt.Fprintln(c.Stdout, network.ID)
		return 0
	case "list", "ls":
		if len(args) != 1 {
			fmt.Fprintln(c.Stderr, "usage: vm network list")
			return 2
		}
		if _, err := c.ensureDefaultNetwork(); err != nil {
			return c.fail(err)
		}
		networks, err := c.Store.ListNetworks()
		if err != nil {
			return c.fail(err)
		}
		w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
		exports, err := c.Store.ListNetworkExports()
		if err != nil {
			return c.fail(err)
		}
		exportsByNetwork := make(map[string]domain.NetworkExport, len(exports))
		for _, export := range exports {
			exportsByNetwork[export.NetworkID] = export
		}
		fmt.Fprintln(w, "ID\tNAME\tBRIDGE\tMTU\tEXPORT\tRUNTIME\tHOST IFACE\tMAC")
		for _, network := range networks {
			export, ok := exportsByNetwork[network.ID]
			if !ok {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\t-\t-\t-\t-\n", shortID(network.ID), network.Name, network.Bridge, network.MTU)
				continue
			}
			observed, observeErr := c.observeExport(network, export)
			if observeErr != nil {
				return c.fail(observeErr)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\t%s\n", shortID(network.ID), network.Name,
				network.Bridge, network.MTU, export.DesiredState, observed, export.HostInterface, export.HostMAC)
		}
		if err := w.Flush(); err != nil {
			return c.fail(err)
		}
		return 0
	case "destroy", "rm":
		if len(args) != 2 {
			fmt.Fprintln(c.Stderr, "usage: vm network destroy <network>")
			return 2
		}
		owned, err := c.Store.ResolveNetwork(args[1])
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(fmt.Errorf("network %q is owned by stack %q; use vm stack down with its config", owned.Name, owned.Stack))
		}
		network, err := c.Store.RemoveNetwork(args[1])
		if err != nil {
			return c.fail(err)
		}
		if c.Network != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if err := c.Network.Destroy(ctx, network); err != nil {
				if rollbackErr := c.Store.AddNetwork(network); rollbackErr != nil {
					return c.fail(fmt.Errorf("%v; additionally failed to restore network state: %w", err, rollbackErr))
				}
				return c.fail(err)
			}
		}
		fmt.Fprintln(c.Stdout, network.ID)
		return 0
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown network command %q\n", args[0])
		return 2
	}
}

func (c *CLI) ensureDefaultNetwork() (domain.Network, error) {
	id, err := identifier.New()
	if err != nil {
		return domain.Network{}, err
	}
	network := domain.Network{ID: id, Name: "default", Bridge: linuxInterfaceName("vmb", id), MTU: 1500, CreatedAt: time.Now().UTC()}
	return c.Store.EnsureDefaultNetwork(network)
}

func linuxInterfaceName(prefix, id string) string {
	compact := strings.ReplaceAll(id, "-", "")
	remaining := 15 - len(prefix)
	if len(compact) > remaining {
		compact = compact[:remaining]
	}
	return prefix + compact
}

func (c *CLI) list(args []string) int {
	flags := flag.NewFlagSet("list", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only machine IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only machine IDs")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(c.Stderr, "usage: vm list [-q]")
		return 2
	}
	machines, err := c.Store.List()
	if err != nil {
		return c.fail(err)
	}
	if quiet {
		for _, machine := range machines {
			fmt.Fprintln(c.Stdout, machine.ID)
		}
		return 0
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tSTATE\tHEALTH\tIMAGE\tCPUS\tMEMORY\tNETWORKS\tIPS")
	for _, machine := range machines {
		health := "unknown"
		if machine.HealthObservation != nil {
			health = fmt.Sprintf("%s (%s ago)", machine.HealthObservation.Status, time.Since(machine.HealthObservation.ObservedAt).Round(time.Second))
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%dMiB\t%s\t%s\n",
			shortID(machine.ID), machine.Name, machine.State, health, valueOrDash(machine.Image),
			machine.CPUs, machine.MemoryMiB, machineNetworks(machine), machineIPs(machine))
	}
	if err := w.Flush(); err != nil {
		return c.fail(err)
	}
	return 0
}

func machineNetworks(machine domain.Machine) string {
	values := make([]string, 0, len(machine.NICs))
	for _, nic := range machine.NICs {
		values = append(values, nic.NetworkName)
	}
	return valueOrDash(strings.Join(values, ","))
}

func machineIPs(machine domain.Machine) string {
	values := make([]string, 0, len(machine.NICs))
	for _, nic := range machine.NICs {
		if nic.IP != "" {
			values = append(values, nic.NetworkName+":"+nic.IP)
		}
	}
	return valueOrDash(strings.Join(values, ","))
}

func (c *CLI) clone(args []string) int {
	flags := flag.NewFlagSet("clone", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	name := flags.String("name", "", "new machine name")
	if len(args) == 3 && !strings.HasPrefix(args[0], "-") && args[1] == "--name" {
		args = []string{args[1], args[2], args[0]}
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 || *name == "" {
		fmt.Fprintln(c.Stderr, "usage: vm clone <machine> --name <new-name>")
		return 2
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	source, err := c.Store.Resolve(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	if source.State != domain.MachineStopped {
		return c.fail(fmt.Errorf("%w: %q is %s", state.ErrMachineRunning, source.Name, source.State))
	}
	machineDir := filepath.Join(c.Store.Dir(), "machines", id)
	var diskPath string
	if source.DiskPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		diskPath, err = c.Disk.Copy(ctx, source.DiskPath, machineDir)
		if err != nil {
			return c.fail(err)
		}
	}
	configDrivePath, err := guestenv.CreateConfigDrive(machineDir, id, source.Env)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	clone, err := c.Store.Clone(flags.Arg(0), domain.Machine{
		ID: id, Name: *name, VsockCID: vsock.CIDForID(id),
		DiskPath: diskPath, ConfigDrivePath: configDrivePath, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		if diskPath != "" || configDrivePath != "" {
			_ = os.RemoveAll(machineDir)
		}
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, clone.ID)
	return 0
}

func (c *CLI) destroy(args []string) int {
	flags := flag.NewFlagSet("destroy", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	force := flags.Bool("f", false, "force immediate termination of running machines")
	flags.BoolVar(force, "force", false, "force immediate termination of running machines")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm destroy [-f] <machine> [machine...]")
		return 2
	}
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	for _, target := range flags.Args() {
		owned, err := c.Store.Resolve(target)
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(fmt.Errorf("machine %q is owned by stack %q; use vm stack down with its config", owned.Name, owned.Stack))
		}
		if *force {
			machine := owned
			if err := c.clearPublications(machine); err != nil {
				return c.fail(err)
			}
			machine.Publications = nil
			if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				_, err = service.Kill(ctx, machine.ID)
				cancel()
				if err != nil {
					return c.fail(err)
				}
			}
		}
		machine, err := c.Store.Remove(target)
		if err != nil {
			return c.fail(err)
		}
		machineDir := filepath.Join(c.Store.Dir(), "machines", machine.ID)
		if err := os.RemoveAll(machineDir); err != nil {
			return c.fail(fmt.Errorf("remove machine storage %q: %w", machine.Name, err))
		}
		fmt.Fprintln(c.Stdout, machine.ID)
	}
	return 0
}

func (c *CLI) destroyImageMachines(machines []identifier.Candidate) error {
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	for _, candidate := range machines {
		machine, err := c.Store.Resolve(candidate.ID)
		if err != nil {
			return err
		}
		if err := c.clearPublications(machine); err != nil {
			return err
		}
		if len(machine.Publications) != 0 {
			if _, err := c.Store.Update(machine.ID, func(current *domain.Machine) error {
				current.Publications = nil
				return nil
			}); err != nil {
				return err
			}
		}
		if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, err = service.Kill(ctx, machine.ID)
			cancel()
			if err != nil {
				return err
			}
		}
		if _, err := c.Store.Remove(machine.ID); err != nil {
			return err
		}
		machineDir := filepath.Join(c.Store.Dir(), "machines", machine.ID)
		if err := os.RemoveAll(machineDir); err != nil {
			return fmt.Errorf("remove machine storage %q: %w", machine.Name, err)
		}
	}
	return nil
}

func (c *CLI) fail(err error) int {
	c.printError(err)
	return 1
}

func (c *CLI) usageFail(err error) int {
	c.printError(err)
	return 2
}

func (c *CLI) printError(err error) {
	fmt.Fprintf(c.Stderr, "vm: %v\n", err)
	var ambiguous *identifier.AmbiguousError
	if errors.As(err, &ambiguous) {
		for _, match := range ambiguous.Matches {
			fmt.Fprintf(c.Stderr, "  %s  %s\n", match.ID, match.Name)
		}
	}
	var inUse *state.ImageInUseError
	if errors.As(err, &inUse) {
		for _, machine := range inUse.Machines {
			fmt.Fprintf(c.Stderr, "  %s  %s\n", machine.ID, machine.Name)
		}
	}
}

func shortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

func shortHash(hash string) string {
	hash = strings.TrimPrefix(hash, "sha256:")
	return shortID(hash)
}

func valueOrDash(value string) string {
	if strings.TrimSpace(value) == "" {
		return "-"
	}
	return value
}

func (c *CLI) doctor() int {
	checks := host.NewInspector().Checks()
	for _, check := range checks {
		status := "ok"
		if !check.OK {
			status = "missing"
		}
		requirement := "optional"
		if check.Required {
			requirement = "required"
		}
		fmt.Fprintf(c.Stdout, "%-10s %-8s %-8s %s\n", check.Name, status, requirement, check.Detail)
	}
	if !host.Ready(checks) {
		fmt.Fprintln(c.Stderr, "vm: host is not ready; install required components shown above")
		return 1
	}
	return 0
}

func (c *CLI) printHelp(w io.Writer) {
	fmt.Fprint(w, `vm manages local virtual machines

Usage:
  vm [--state-dir <path>] <command> [options]

Global options:
  --state-dir <path>  Override the persistent state directory

Project config:
  The nearest ancestor .vm.cfg supplies project-wide global defaults.

Machine commands:
  create     Create a machine definition
  list       List machines
  clone      Clone a machine definition
  destroy    Destroy a machine
  publish    Publish a running machine's TCP port on host loopback
  unpublish  Remove a host-loopback TCP publication
  run        Create and start a machine from an image
  start      Start a stopped machine
  stop       Stop a running machine
  freeze     Freeze a running machine
  unfreeze   Resume a frozen machine
  shell      Open a shell or run a command in a machine
  health     Actively check machine health
  inspect    Show probe configuration and machine diagnostics

Image and network commands:
  build      Build and tag an image
  image      List, delete, and prune versioned images (images is an alias)
  network    Manage flat L2 networks
  profiles   List built-in hardware profiles

Stack commands:
  stack      Validate and manage a declarative YAML stack

Other commands:
  completion Generate shell completion
  doctor     Check host readiness
  host       Inspect, install, and configure host dependencies
  version    Print the version
  help       Show this help
`)
}

func Main() {
	os.Exit(ExitCode())
}

func ExitCode() int { return New(os.Stdout, os.Stderr).Run(os.Args[1:]) }
