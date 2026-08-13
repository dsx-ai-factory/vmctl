package cli

import (
	"fmt"
	"io"
	"os"

	"github.com/awrenn/vm/internal/host"
)

const version = "0.0.0-dev"

type CLI struct {
	Stdout io.Writer
	Stderr io.Writer
}

func New(stdout, stderr io.Writer) *CLI {
	return &CLI{Stdout: stdout, Stderr: stderr}
}

func (c *CLI) Run(args []string) int {
	if len(args) == 0 {
		c.printHelp(c.Stderr)
		return 2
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
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown command %q\n\n", args[0])
		c.printHelp(c.Stderr)
		return 2
	}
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
  vm <command> [options]

Machine commands:
  create     Create a machine definition
  list       List machines
  clone      Clone a machine definition
  destroy    Destroy a machine
  run        Create and start a machine from an image
  start      Start a stopped machine
  stop       Stop a running machine
  freeze     Freeze a running machine
  unfreeze   Resume a frozen machine
  shell      Open a shell in a machine

Image and network commands:
  build      Build and tag an image
  images     List images
  network    Manage flat L2 networks

Other commands:
  completion Generate shell completion
  doctor     Check host readiness
  version    Print the version
  help       Show this help
`)
}

func Main() {
	os.Exit(New(os.Stdout, os.Stderr).Run(os.Args[1:]))
}
