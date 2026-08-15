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
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/guestenv"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/imageartifact"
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

func (c *CLI) Run(args []string) (exitCode int) {
	args, stateDir, err := parseGlobalOptions(args)
	if err != nil {
		return c.usageFail(err)
	}
	if stateDir == "" {
		config, err := projectconfig.Discover("")
		if err != nil {
			return c.usageFail(err)
		}
		stateDir = config.StateDir
	}
	if stateDir != "" {
		c.useStateDir(stateDir)
	}
	defer func() {
		if err := c.Store.Close(); err != nil && exitCode == 0 {
			exitCode = c.fail(err)
		}
	}()
	if len(args) == 0 {
		return c.usageFail(&diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: "command required",
			Fields:  []diagnostic.Field{{Label: "usage", Value: "vm [--state-dir <path>] <command> [options]"}},
			Hint:    "run 'vm help' to see available commands",
		})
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
		return c.usageFail(&diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: fmt.Sprintf("unknown command %q", args[0]),
			Fields:  []diagnostic.Field{{Label: "requested command", Value: args[0]}},
			Hint:    "run 'vm help' to see available commands",
		})
	}
}

func parseGlobalOptions(args []string) ([]string, string, error) {
	if len(args) == 0 {
		return args, "", nil
	}
	if args[0] == "--state-dir" {
		if len(args) < 2 || args[1] == "" {
			return nil, "", &diagnostic.Error{
				Code:    diagnostic.CodeInvalidInput,
				Summary: "state directory path is required",
				Fields: []diagnostic.Field{
					{Label: "option", Value: "--state-dir"},
					{Label: "expected", Value: "a path after '--state-dir'"},
				},
			}
		}
		return args[2:], args[1], nil
	}
	if strings.HasPrefix(args[0], "--state-dir=") {
		dir := strings.TrimPrefix(args[0], "--state-dir=")
		if dir == "" {
			return nil, "", &diagnostic.Error{
				Code:    diagnostic.CodeInvalidInput,
				Summary: "state directory path is required",
				Fields: []diagnostic.Field{
					{Label: "option", Value: "--state-dir"},
					{Label: "expected", Value: "a non-empty path after '--state-dir='"},
				},
			}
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
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "TAP device cannot be opened", Fields: []diagnostic.Field{{Label: "expected path", Value: "/dev/net/tun"}}, Hint: "run 'vm doctor' to inspect host permissions", Cause: err})
	}
	return 0
}

func (c *CLI) reconcileRuntimeState() error {
	if c.Reconciler == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := c.Reconciler.Reconcile(ctx); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "runtime state could not be reconciled", Hint: "inspect machine and network state before retrying", Cause: err}
	}
	return nil
}

func (c *CLI) build(args []string) int {
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	tag := flags.String("t", "", "image tag")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm build", err))
	}
	if *tag == "" || flags.NArg() != 1 {
		summary := "image tag is required"
		fields := []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "expected option", Value: "-t <tag>"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		if *tag != "" {
			summary, fields = "build directory is required", []diagnostic.Field{{Label: "command", Value: "vm build"}, {Label: "usage", Value: "vm build -t <tag> <directory>"}}
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: fields})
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
	case "export":
		return c.imageExport(args[1:])
	case "import":
		return c.imageImport(args[1:])
	case "prune":
		return c.imagesPrune(args[1:])
	default:
		return c.usageFail(unknownSubcommand("image", args[0], "delete, export, import, list, ls, prune, or rm"))
	}
}

func (c *CLI) imageExport(args []string) int {
	target, output, err := parseImageExportArgs(args)
	if err != nil {
		return c.usageFail(err)
	}
	image, err := c.Store.ResolveImage(target)
	if err != nil {
		return c.fail(err)
	}
	if err := c.Store.VerifyImage(image); err != nil {
		return c.fail(err)
	}
	if output == "-" {
		if err := imageartifact.Write(c.Stdout, image); err != nil {
			return c.fail(imageExportError(target, "standard output", err))
		}
		return 0
	}
	if err := writeImageArtifactFile(output, func(writer io.Writer) error {
		return imageartifact.Write(writer, image)
	}); err != nil {
		return c.fail(imageExportError(target, output, err))
	}
	fmt.Fprintln(c.Stdout, image.Hash)
	return 0
}

func (c *CLI) imageImport(args []string) int {
	sourcePath, tag, replace, err := parseImageImportArgs(args)
	if err != nil {
		return c.usageFail(err)
	}
	var source io.Reader = c.Stdin
	var sourceFile *os.File
	if sourcePath != "-" {
		sourceFile, err = os.Open(sourcePath)
		if err != nil {
			code := diagnostic.CodeUnavailable
			summary := "image artifact cannot be opened"
			hint := "verify the artifact path and its permissions"
			if errors.Is(err, os.ErrNotExist) {
				code, summary = diagnostic.CodeNotFound, "image artifact was not found"
				hint = "correct the artifact path or use '-' to read from standard input"
			} else if errors.Is(err, os.ErrPermission) {
				code, summary = diagnostic.CodePermission, "image artifact cannot be read"
			}
			return c.fail(&diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: sourcePath}}, Hint: hint, Cause: err})
		}
		defer sourceFile.Close()
		info, statErr := sourceFile.Stat()
		if statErr != nil || !info.Mode().IsRegular() {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image artifact must be a regular file", Fields: []diagnostic.Field{{Label: "expected path", Value: sourcePath}}, Cause: statErr})
		}
		source = sourceFile
	}
	if _, err := c.Store.ListImages(); err != nil {
		return c.fail(err)
	}
	imageDirectory := filepath.Join(c.Store.Dir(), "images")
	if err := os.MkdirAll(imageDirectory, 0o700); err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image import storage cannot be created", Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err})
	}
	temporary, err := os.MkdirTemp(imageDirectory, ".import-")
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "temporary image import storage cannot be created", Fields: []diagnostic.Field{{Label: "expected path", Value: imageDirectory}}, Cause: err})
	}
	defer os.RemoveAll(temporary)
	image, provenance, err := imageartifact.Read(source, filepath.Join(temporary, "disk.import"))
	if err != nil {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "image artifact is invalid", Fields: []diagnostic.Field{{Label: "source", Value: sourcePath}, {Label: "problem", Value: err.Error()}}, Hint: "obtain a complete artifact exported by a compatible vm version", Cause: err})
	}
	if tag == "" {
		tag = provenance.Name
	}
	id, err := identifier.New()
	if err != nil {
		return c.fail(err)
	}
	image.ID, image.Tag, image.CreatedAt = id, tag, time.Now().UTC()
	published, err := c.Store.PublishImportedImage(image, replace)
	if err != nil {
		var structured *diagnostic.Error
		if errors.As(err, &structured) {
			return c.fail(err)
		}
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "image artifact could not be published", Fields: []diagnostic.Field{{Label: "source", Value: sourcePath}, {Label: "image", Value: tag}}, Cause: err})
	}
	fmt.Fprintln(c.Stdout, published.Hash)
	return 0
}

func parseImageExportArgs(args []string) (string, string, error) {
	var target, output string
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--output":
			index++
			if index >= len(args) || args[index] == "" {
				return "", "", requiredInput("output path", "vm image export", "vm image export <name|hash> --output <path|->")
			}
			output = args[index]
		case strings.HasPrefix(argument, "--output="):
			output = strings.TrimPrefix(argument, "--output=")
		case strings.HasPrefix(argument, "-"):
			return "", "", imageTransferOptionError("vm image export", argument)
		case target == "":
			target = argument
		default:
			return "", "", unexpectedArguments("vm image export", []string{argument}, "vm image export <name|hash> --output <path|->")
		}
	}
	if target == "" {
		return "", "", requiredInput("image", "vm image export", "vm image export <name|hash> --output <path|->")
	}
	if output == "" {
		return "", "", requiredInput("output path", "vm image export", "vm image export <name|hash> --output <path|->")
	}
	return target, output, nil
}

func parseImageImportArgs(args []string) (string, string, bool, error) {
	var source, tag string
	var replace bool
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--tag":
			index++
			if index >= len(args) || args[index] == "" {
				return "", "", false, requiredInput("image name", "vm image import", "vm image import <path|-> [--tag <name>] [--replace]")
			}
			tag = args[index]
		case strings.HasPrefix(argument, "--tag="):
			tag = strings.TrimPrefix(argument, "--tag=")
		case argument == "--replace":
			replace = true
		case strings.HasPrefix(argument, "-") && argument != "-":
			return "", "", false, imageTransferOptionError("vm image import", argument)
		case source == "":
			source = argument
		default:
			return "", "", false, unexpectedArguments("vm image import", []string{argument}, "vm image import <path|-> [--tag <name>] [--replace]")
		}
	}
	if source == "" {
		return "", "", false, requiredInput("image artifact", "vm image import", "vm image import <path|-> [--tag <name>] [--replace]")
	}
	return source, tag, replace, nil
}

func writeImageArtifactFile(path string, write func(io.Writer) error) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".vm-image-export-")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	writeErr := write(temporary)
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	if closeErr := temporary.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	if err := os.Link(temporaryPath, path); err != nil {
		return err
	}
	if err := os.Remove(temporaryPath); err != nil {
		_ = os.Remove(path)
		return err
	}
	directoryFile, err := os.Open(directory)
	if err != nil {
		return err
	}
	syncErr := directoryFile.Sync()
	closeErr := directoryFile.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	return nil
}

func imageExportError(target, destination string, cause error) error {
	code := diagnostic.CodeUnavailable
	summary := "image artifact could not be exported"
	hint := "verify the destination directory and available space"
	if errors.Is(cause, os.ErrExist) {
		code, summary = diagnostic.CodeConflict, "image artifact destination already exists"
		hint = "choose a different destination or remove the existing file"
	} else if errors.Is(cause, os.ErrPermission) {
		code, summary = diagnostic.CodePermission, "image artifact destination is not writable"
		hint = "choose a writable destination or correct its permissions"
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "image", Value: target}, {Label: "destination", Value: destination}}, Hint: hint, Cause: cause}
}

func imageTransferOptionError(command, option string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "unknown option", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "option", Value: option}}}
}

func (c *CLI) imagesList(args []string) int {
	flags := flag.NewFlagSet("images list", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only image IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only image IDs")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm images list", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm images list", flags.Args(), "vm images list [-q]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
	flags.SetOutput(io.Discard)
	force := flags.Bool("f", false, "destroy dependent machines and their storage")
	flags.BoolVar(force, "force", false, "destroy dependent machines and their storage")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm images delete", err))
	}
	if flags.NArg() == 0 {
		return c.usageFail(requiredInput("image", "vm images delete", "vm images delete [--force] <name|hash> [name|hash...]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
		if err := c.removeImageArtifacts(images, false); err != nil {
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
		return c.usageFail(unexpectedArguments("vm images prune", args, "vm images prune"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	images, err := c.Store.PruneImages()
	if err != nil {
		return c.fail(err)
	}
	if err := c.removeImageArtifacts(images, true); err != nil {
		return c.fail(err)
	}
	for _, image := range images {
		fmt.Fprintln(c.Stdout, image.Hash)
	}
	return 0
}

func (c *CLI) removeImageArtifacts(images []domain.Image, pruned bool) error {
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
				return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "managed image artifact failed deletion safety validation", Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "hash", Value: image.Hash}, {Label: "recorded path", Value: path}, {Label: "expected directory", Value: expected}}, Hint: "inspect the state database and image storage; no artifact was removed"}
			}
			if err := os.RemoveAll(expected); err != nil {
				return deletedImageArtifactError(image, expected, pruned, err)
			}
		} else if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return deletedImageArtifactError(image, path, pruned, err)
		}
		removedPaths[path] = struct{}{}
	}
	return nil
}

func deletedImageArtifactError(image domain.Image, path string, pruned bool, cause error) error {
	summary := "image was deleted but its artifact could not be removed"
	if pruned {
		summary = "image version was pruned but its artifact could not be removed"
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Fields: []diagnostic.Field{{Label: "image", Value: image.Tag}, {Label: "version", Value: strconv.FormatInt(image.Version, 10)}, {Label: "hash", Value: image.Hash}, {Label: "orphaned path", Value: path}}, Hint: "inspect and remove the orphaned directory manually", Cause: cause}
}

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
	profileName := flags.String("profile", "", "Go-authored hardware profile")
	cpus := flags.Int("cpus", 0, "virtual CPU override")
	memory := flags.Int("memory", 0, "memory override in MiB")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm run", err))
	}
	if *name == "" || flags.NArg() != 1 {
		if *name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "expected option", Value: "--name <name>"}}})
		}
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm run"}, {Label: "usage", Value: "vm run --name <name> [options] <image>"}}})
	}
	if *attach {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "attached mode is not supported", Fields: []diagnostic.Field{{Label: "option", Value: "--attach"}}, Hint: "omit '--attach' to start the machine in detached mode"})
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
	parsedPublications, err := parseRunPublications(publications)
	if err != nil {
		_ = os.RemoveAll(machineDir)
		return c.fail(err)
	}
	if len(parsedPublications) != 0 && !*allowEgress {
		_ = os.RemoveAll(machineDir)
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "port publishing requires an egress NIC", Fields: []diagnostic.Field{{Label: "machine", Value: *name}}, Hint: "add '--allow-egress' when creating or running the machine"})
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

func (c *CLI) lifecycle(command string, args []string) int {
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
	flags.SetOutput(io.Discard)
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
		return c.usageFail(flagParseError("vm create", err))
	}
	if *name == "" || flags.NArg() != 0 {
		if *name == "" {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine name is required", Fields: []diagnostic.Field{{Label: "command", Value: "vm create"}, {Label: "expected option", Value: "--name <name>"}, {Label: "usage", Value: "vm create --name <name> [--image <image>]"}}})
		}
		return c.usageFail(unexpectedArguments("vm create", flags.Args(), "vm create --name <name> [--image <image>]"))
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
	definition, err := c.Profiles.Resolve(ctx, *profileName)
	if err != nil {
		return c.fail(err)
	}
	nics, err := buildMachineNICs(c.Store, id, *name, networkNames, ips, macs)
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

func (c *CLI) profiles(args []string) int {
	if len(args) != 0 {
		return c.usageFail(unexpectedArguments("vm profiles", args, "vm profiles"))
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
		return c.usageFail(requiredInput("network command", "vm network", "vm network <create|list|inspect|export|hide|reconcile|destroy|pair> [options]"))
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
		flags.SetOutput(io.Discard)
		mtu := flags.Int("mtu", 1500, "network MTU")
		if err := flags.Parse(args[1:]); err != nil {
			return c.usageFail(flagParseError("vm network create", err))
		}
		if flags.NArg() != 1 {
			return c.usageFail(requiredInput("network name", "vm network create", "vm network create [--mtu <576-65535>] <name>"))
		}
		if *mtu < 576 || *mtu > 65535 {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network MTU is invalid", Fields: []diagnostic.Field{{Label: "received MTU", Value: strconv.Itoa(*mtu)}, {Label: "expected range", Value: "576–65535"}}})
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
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
			return c.usageFail(unexpectedArguments("vm network list", args[1:], "vm network list"))
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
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
			return c.usageFail(requiredInput("network", "vm network destroy", "vm network destroy <network>"))
		}
		if err := c.reconcileRuntimeState(); err != nil {
			return c.fail(err)
		}
		owned, err := c.Store.ResolveNetwork(args[1])
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(stackOwnedError("network", owned.Name, owned.Stack))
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
					return c.fail(&diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "network runtime cleanup failed and its saved state could not be restored", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "possible saved state", Value: "deleted"}, {Label: "possible runtime state", Value: "present"}}, Hint: "inspect the state database and network namespace before retrying", Cause: err, Related: []error{rollbackErr}})
				}
				return c.fail(err)
			}
		}
		fmt.Fprintln(c.Stdout, network.ID)
		return 0
	default:
		return c.usageFail(unknownSubcommand("network", args[0], "create, list, inspect, export, hide, reconcile, destroy, or pair"))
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
	flags.SetOutput(io.Discard)
	quiet := false
	flags.BoolVar(&quiet, "q", false, "print only machine IDs")
	flags.BoolVar(&quiet, "quiet", false, "print only machine IDs")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm list", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm list", flags.Args(), "vm list [-q]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
	flags.SetOutput(io.Discard)
	name := flags.String("name", "", "new machine name")
	if len(args) == 3 && !strings.HasPrefix(args[0], "-") && args[1] == "--name" {
		args = []string{args[1], args[2], args[0]}
	}
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm clone", err))
	}
	if flags.NArg() != 1 || *name == "" {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "clone source and name are required", Fields: []diagnostic.Field{{Label: "command", Value: "vm clone"}, {Label: "usage", Value: "vm clone <machine> --name <new-name>"}}})
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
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
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine cannot be cloned", Fields: []diagnostic.Field{{Label: "machine", Value: source.Name}, {Label: "current state", Value: string(source.State)}, {Label: "required state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm stop %s' first", source.Name), Cause: state.ErrMachineRunning})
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
	flags.SetOutput(io.Discard)
	force := flags.Bool("f", false, "force immediate termination of running machines")
	flags.BoolVar(force, "force", false, "force immediate termination of running machines")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm destroy", err))
	}
	if flags.NArg() == 0 {
		return c.usageFail(requiredInput("machine", "vm destroy", "vm destroy [-f] <machine> [machine...]"))
	}
	if err := c.reconcileRuntimeState(); err != nil {
		return c.fail(err)
	}
	service := lifecycle.Service{Store: c.Store, Backend: c.Backend, Network: c.Network}
	for _, target := range flags.Args() {
		owned, err := c.Store.Resolve(target)
		if err != nil {
			return c.fail(err)
		}
		if owned.Stack != "" {
			return c.fail(stackOwnedError("machine", owned.Name, owned.Stack))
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
			return c.fail(deletedMachineStorageError(machine, machineDir, err))
		}
		fmt.Fprintln(c.Stdout, machine.ID)
	}
	return 0
}

func stackOwnedError(resource, name, stack string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: resource + " is managed by a stack", Fields: []diagnostic.Field{{Label: resource, Value: name}, {Label: "stack", Value: stack}}, Hint: "use 'vm stack down -f <path>' with the owning stack file"}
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
			return deletedMachineStorageError(machine, machineDir, err)
		}
	}
	return nil
}

func deletedMachineStorageError(machine domain.Machine, path string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine was deleted but its storage could not be removed", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "orphaned path", Value: path}}, Hint: "inspect and remove the orphaned directory manually", Cause: cause}
}

func (c *CLI) fail(err error) int {
	c.printError(err)
	return 1
}

func (c *CLI) usageFail(err error) int {
	c.printError(err)
	return 2
}

func requiredInput(resource, command, usage string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: resource + " is required", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "usage", Value: usage}}}
}

func unexpectedArguments(command string, args []string, usage string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "command does not accept these arguments", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "unexpected arguments", Value: strings.Join(args, " ")}, {Label: "usage", Value: usage}}}
}

func unknownSubcommand(resource, received, accepted string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: fmt.Sprintf("unknown %s command %q", resource, received), Fields: []diagnostic.Field{{Label: "requested command", Value: received}, {Label: "expected", Value: accepted}}, Hint: "run 'vm help' to see available commands"}
}

func flagParseError(command string, err error) error {
	message := err.Error()
	if option, found := strings.CutPrefix(message, "flag provided but not defined: -"); found {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option is not supported", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "received option", Value: "--" + strings.TrimSpace(option)}}, Hint: "run 'vm help' for command usage", Cause: err}
	}
	if option, found := strings.CutPrefix(message, "flag needs an argument: -"); found {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option value is required", Fields: []diagnostic.Field{{Label: "command", Value: command}, {Label: "option", Value: "--" + strings.TrimSpace(option)}}, Hint: "run 'vm help' for command usage", Cause: err}
	}
	if strings.HasPrefix(message, "invalid value ") {
		option := ""
		received := ""
		if quoted := strings.TrimPrefix(message, "invalid value "); strings.HasPrefix(quoted, "\"") {
			if end := strings.Index(quoted[1:], "\""); end >= 0 {
				received = quoted[1 : end+1]
			}
		}
		if marker := strings.Index(message, " for flag -"); marker >= 0 {
			remainder := message[marker+len(" for flag -"):]
			option, _, _ = strings.Cut(remainder, ":")
		}
		fields := []diagnostic.Field{{Label: "command", Value: command}}
		if option != "" {
			fields = append(fields, diagnostic.Field{Label: "option", Value: "--" + option})
		}
		if received != "" {
			fields = append(fields, diagnostic.Field{Label: "received value", Value: received})
		}
		if strings.Contains(option, "timeout") || option == "persistent-keepalive" {
			fields = append(fields, diagnostic.Field{Label: "expected", Value: "a duration such as '30s' or '2m'"})
		}
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "option value is invalid", Fields: fields, Hint: "run 'vm help' for command usage", Cause: err}
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "command options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: command}}, Hint: "run 'vm help' for command usage", Cause: err}
}

func machineResourcesError(machine domain.Machine) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "machine resources are invalid", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "resolved CPUs", Value: strconv.Itoa(machine.CPUs)}, {Label: "resolved memory", Value: fmt.Sprintf("%d MiB", machine.MemoryMiB)}, {Label: "expected", Value: "CPUs and memory greater than zero"}}}
}

func (c *CLI) printError(err error) {
	var structured *diagnostic.Error
	if errors.As(err, &structured) {
		fmt.Fprintf(c.Stderr, "vm: %s\n", structured.Error())
		return
	}
	structured = &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "operation failed", Cause: err}
	fmt.Fprintf(c.Stderr, "vm: %s\n", structured.Error())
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
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "host is not ready", Fields: []diagnostic.Field{{Label: "required components", Value: "one or more checks shown above are missing"}}, Hint: "install the required components and run 'vm doctor' again"})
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
  image      List, transfer, delete, and prune versioned images (images is an alias)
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
