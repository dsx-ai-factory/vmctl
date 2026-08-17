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
	"time"

	vmbackend "github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/lifecycle"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmprobe "github.com/awrenn/vm/internal/probe"
	vmshell "github.com/awrenn/vm/internal/shell"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/vsock"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func (c *CLI) run(args []string) int {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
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
	profileName := flags.String("profile", "", "Go-authored VM profile")
	cpus := flags.Int("cpus", 0, "virtual CPU override")
	memory := flags.Int("memory", 0, "memory override in MiB")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm run", err))
	}
	if *name == "" || flags.NArg() > 1 || (flags.NArg() == 0 && *profileName == "") {
		if *name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "expected option", Value: "--name <name>"}}})
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "usage", Value: "vm run --name <name> [options] [image]"}, {Label: "expected", Value: "an image argument or --profile with a built image"}}})
	}
	if *attach {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "attached mode is not supported", Fields: []diagnostic.Field{{Label: "option", Value: "--attach"}}, Hint: "omit '--attach' to start the machine in detached mode"})
	}
	explicitImage := ""
	if flags.NArg() == 1 {
		explicitImage = flags.Arg(0)
	}
	preflightCtx, preflightCancel := context.WithTimeout(context.Background(), 15*time.Second)
	definition, selectedImage, err := c.resolveProfileImage(preflightCtx, *profileName, explicitImage, true)
	preflightCancel()
	if err != nil {
		return c.fail(err)
	}
	image := *selectedImage
	if err := c.reconcileRuntimeState(); err != nil {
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
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine cannot wait for a disabled readiness probe", Fields: []diagnostic.Field{{Label: "machine", Value: *name}, {Label: "image", Value: image.Tag}}, Hint: "enable the readiness probe or omit '--wait-ready'"})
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
	nics, err := buildMachineNICs(c.Store, id, *name, networkNames, ips, macs)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	if definition != nil && len(definition.NICs) != 0 && !profileNICCountValid(*definition, len(nics)) {
		_ = os.RemoveAll(machineDir)
		return c.fail(profileNICCountError(*definition, len(nics)))
	}
	parsedPublications, err := parseRunPublications(publications)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	effectiveAllowEgress := *allowEgress || (definition != nil && definition.AllowEgress)
	if len(parsedPublications) != 0 && !effectiveAllowEgress {
		_ = os.RemoveAll(machineDir)
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publishing requires an egress NIC", Fields: []diagnostic.Field{{Label: "machine", Value: *name}}, Hint: "add '--allow-egress' when creating or running the machine"})
	}
	machine := domain.Machine{
		ID: id, Name: *name, Image: image.Tag, BackingImageID: image.ID,
		BackingImageHash: image.Hash, DiskPath: diskPath,
		Arch: image.Arch, CPUs: image.CPUs, MemoryMiB: image.MemoryMiB,
		NICs:        nics,
		AllowEgress: effectiveAllowEgress, Publications: parsedPublications, BootOnceNetwork: image.BootOnceNetwork,
		VsockCID: vsock.CIDForID(id), SSHUser: image.SSHUser,
		ImageProbes: image.Probes, ProbeOverride: probeOverride, Probes: effectiveProbes,
		Env:   maps.Clone(c.stackEnv),
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
		Stack: c.stackOwner,
	}
	if definition != nil {
		applyProfile(&machine, *definition)
	}
	if *cpus != 0 {
		machine.CPUs = *cpus
	}
	if *memory != 0 {
		machine.MemoryMiB = *memory
	}
	if machine.CPUs < 1 || machine.MemoryMiB < 1 {
		_ = os.RemoveAll(machineDir)
		return c.fail(machineResourcesError(machine))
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
	startOptions := vmbackend.StartOptions{WaitForCloudInit: *waitReady}
	running, err := service.Start(ctx, machine.ID, startOptions)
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
		return c.usageFail(requiredInput("machine", "vm shell", "vm shell <machine> [-- <command> [args...]]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	machine, err := c.Store.Resolve(args[0])
	if err != nil {
		return c.fail(err)
	}
	if machine.State != domain.MachineRunning {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine shell is unavailable", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "running"}}, Hint: fmt.Sprintf("run 'vm start %s' first", machine.Name)})
	}
	sshIdentity, err := identity.Ensure(filepath.Join(c.Store.Dir(), "ssh"))
	if err != nil {
		return c.fail(err)
	}
	executable, err := os.Executable()
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm executable path could not be determined", Hint: "retry using the repository-built vm executable", Cause: err})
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
	flags.SetOutput(io.Discard)
	wait := flags.Bool("wait", false, "retry until healthy")
	timeout := flags.Duration("timeout", 2*time.Minute, "overall health-check deadline")
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print stable name and status fields only")
	flags.BoolVar(&quiet, "quiet", false, "print stable name and status fields only")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm health", err))
	}
	if flags.NArg() == 0 {
		return c.usageFail(requiredInput("machine", "vm health", "vm health [--wait] [--timeout <duration>] [-q] <machine> [machine...]"))
	}
	if *timeout <= 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "timeout must be greater than zero", Fields: []diagnostic.Field{{Label: "command", Value: "vm health"}, {Label: "received timeout", Value: timeout.String()}}})
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	failed := false
	for _, target := range flags.Args() {
		machine, err := c.Store.Resolve(target)
		if err != nil {
			c.printError(err)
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
		return c.usageFail(requiredInput("machine", "vm inspect", "vm inspect <machine>"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "probe result is stale", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "probe", Value: observation.Kind}, {Label: "reason", Value: "machine runtime changed during the probe"}}, Hint: "run the probe again"}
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
		return 2
	}
	cid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vsock endpoint is invalid", Fields: []diagnostic.Field{{Label: "field", Value: "CID"}}, Cause: err})
	}
	port, err := strconv.ParseUint(args[1], 10, 32)
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vsock endpoint is invalid", Fields: []diagnostic.Field{{Label: "field", Value: "port"}}, Cause: err})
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

func (c *CLI) lifecycle(command string, args []string, options ...vmbackend.StartOptions) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("machine", "vm "+command, "vm "+command+" <machine>"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	var machine domain.Machine
	var err error
	switch command {
	case "start":
		machine, err = service.Start(ctx, args[0], options...)
	case "stop":
		machine, err = service.Stop(ctx, args[0])
	case "kill":
		machine, err = service.Kill(ctx, args[0])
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
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "machine name")
	var networkNames, ips, macs stringList
	flags.Var(&networkNames, "network", "repeatable flat L2 network name")
	flags.Var(&ips, "ip", "repeatable [network:]guest address in CIDR notation")
	flags.Var(&macs, "mac", "repeatable [network:]guest MAC address override")
	image := flags.String("image", "", "image tag or ID")
	profileName := flags.String("profile", "default", "Go-authored VM profile")
	arch := flags.String("arch", "", "machine architecture override")
	cpus := flags.Int("cpus", 0, "virtual CPU override")
	memory := flags.Int("memory", 0, "memory override in MiB")
	allowEgress := flags.Bool("allow-egress", false, "add a host-provided egress NIC")
	probesFile := flags.String("probes-file", "", "JSON or YAML readiness and health overrides")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm create", err))
	}
	if *name == "" || flags.NArg() != 0 {
		if *name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm create"}, {Label: "expected option", Value: "--name <name>"}, {Label: "usage", Value: "vm create --name <name> [--image <image>]"}}})
		}
		return c.usageFail(unexpectedArguments("vm create", flags.Args(), "vm create --name <name> [--image <image>]"))
	}
	preflightCtx, preflightCancel := context.WithTimeout(context.Background(), 15*time.Second)
	definition, registeredImage, err := c.resolveProfileImage(preflightCtx, *profileName, *image, false)
	preflightCancel()
	if err != nil {
		return c.fail(err)
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nics, err := buildMachineNICs(c.Store, id, *name, networkNames, ips, macs)
	if err != nil {
		return c.fail(err)
	}
	if definition != nil && len(definition.NICs) != 0 && !profileNICCountValid(*definition, len(nics)) {
		return c.fail(profileNICCountError(*definition, len(nics)))
	}
	machine := domain.Machine{
		ID: id, Name: *name, Image: *image,
		NICs: nics, AllowEgress: *allowEgress || (definition != nil && definition.AllowEgress),
		VsockCID: vsock.CIDForID(id), SSHUser: "vm",
		State: domain.MachineStopped, CreatedAt: time.Now().UTC(),
	}
	if registeredImage != nil {
		machine.Image = registeredImage.Tag
		machine.BackingImageID = registeredImage.ID
		machine.BackingImageHash = registeredImage.Hash
		machine.SSHUser = registeredImage.SSHUser
		machine.ImageProbes = registeredImage.Probes
		machine.BootOnceNetwork = registeredImage.BootOnceNetwork
	}
	if *probesFile != "" {
		override, readErr := vmprobe.ReadOverride(*probesFile)
		if readErr != nil {
			return c.fail(readErr)
		}
		machine.ProbeOverride = override
	}
	machine.Probes = vmprobe.Resolve(machine.ImageProbes, machine.ProbeOverride)
	if definition != nil {
		applyProfile(&machine, *definition)
	}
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
		return c.usageFail(machineResourcesError(machine))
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
	if machineDir != "" {
		machine.ConfigDrivePath, err = guestenv.CreateConfigDrive(machineDir, machine.ID, machine.Env)
		if err != nil {
			_ = os.RemoveAll(machineDir)
			return c.fail(err)
		}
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
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "MAC address is invalid", Fields: []diagnostic.Field{{Label: "option", Value: "--mac"}, {Label: "received value", Value: raw}, {Label: "expected format", Value: "a unicast 48-bit MAC address"}}, Cause: err}
	}
	if mac[0]&1 != 0 {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "MAC address is multicast", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "expected", Value: "a unicast MAC address"}}}
	}
	return mac.String(), nil
}

type stringList []string

func (values *stringList) String() string { return strings.Join(*values, ",") }
func (values *stringList) Set(value string) error {
	*values = append(*values, value)
	return nil
}

func buildMachineNICs(store *state.Store, machineID, machineName string, networkNames, ips, macs []string) ([]domain.MachineNIC, error) {
	if len(networkNames) == 0 {
		networkNames = []string{"default"}
	}
	nics := make([]domain.MachineNIC, 0, len(networkNames))
	byName := make(map[string]int, len(networkNames))
	for _, requestedName := range networkNames {
		if _, duplicate := byName[requestedName]; duplicate {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once", Fields: []diagnostic.Field{{Label: "machine", Value: machineName}, {Label: "network", Value: requestedName}}, Hint: "specify each network only once"}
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
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network has more than one IP address", Fields: []diagnostic.Field{{Label: "network", Value: networkNames[index]}, {Label: "received IPs", Value: nics[index].IP + ", " + value}}, Hint: "specify at most one --ip value for each network"}
		}
		prefix, err := netip.ParsePrefix(value)
		if err != nil {
			return nil, invalidIP(raw, err)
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
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network has more than one MAC address", Fields: []diagnostic.Field{{Label: "network", Value: networkNames[index]}}, Hint: "specify at most one --mac value for each network"}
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
	if kind == "IP" {
		return 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address does not identify a network", Fields: []diagnostic.Field{{Label: "received IP", Value: raw}, {Label: "attached networks", Value: strings.Join(networkNames, ", ")}}, Hint: "use '--ip <network>:<CIDR>'"}
	}
	return 0, "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: kind + " does not identify a network", Fields: []diagnostic.Field{{Label: "received value", Value: raw}, {Label: "attached networks", Value: strings.Join(networkNames, ", ")}}, Hint: fmt.Sprintf("use '--%s <network>:%s'", strings.ToLower(kind), strings.ToLower(kind))}
}

func applyProfile(machine *domain.Machine, definition profileapi.Definition) {
	machine.Profile = definition.Name
	machine.ProfileProtocol = definition.ProtocolVersion
	machine.ProfileDefinitionDigest = definition.DefinitionDigest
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
	if definition.AllowEgress {
		machine.AllowEgress = true
	}
	if len(definition.Environment) != 0 {
		environment := maps.Clone(definition.Environment)
		maps.Copy(environment, machine.Env)
		machine.Env = environment
	}
}
