package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/awrenn/vm/internal/netd"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "vm-netd: must run as root")
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: vm-netd <prepare|release> [options]")
		return 2
	}
	service := netd.New()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch args[0] {
	case "prepare":
		flags := flag.NewFlagSet("prepare", flag.ContinueOnError)
		bridge := flags.String("bridge", "", "managed bridge")
		tap := flags.String("tap", "", "managed TAP")
		uid := flags.Int("uid", -1, "TAP owner UID")
		mtu := flags.Int("mtu", 0, "interface MTU")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			return 2
		}
		if err := service.Prepare(ctx, *bridge, *tap, *uid, *mtu); err != nil {
			fmt.Fprintf(os.Stderr, "vm-netd: %v\n", err)
			return 1
		}
		return 0
	case "release":
		flags := flag.NewFlagSet("release", flag.ContinueOnError)
		tap := flags.String("tap", "", "managed TAP")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			return 2
		}
		if err := service.Release(ctx, *tap); err != nil {
			fmt.Fprintf(os.Stderr, "vm-netd: %v\n", err)
			return 1
		}
		return 0
	case "delete-bridge":
		flags := flag.NewFlagSet("delete-bridge", flag.ContinueOnError)
		bridge := flags.String("bridge", "", "managed bridge")
		if err := flags.Parse(args[1:]); err != nil || flags.NArg() != 0 {
			return 2
		}
		if err := service.DeleteBridge(ctx, *bridge); err != nil {
			fmt.Fprintf(os.Stderr, "vm-netd: %v\n", err)
			return 1
		}
		return 0
	default:
		fmt.Fprintf(os.Stderr, "vm-netd: unknown command %q\n", args[0])
		return 2
	}
}
