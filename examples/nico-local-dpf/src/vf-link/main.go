// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// vf-link models a host VF and its DPU representor across an existing virtual
// PCI wire. It transports Ethernet, not tenant routes, HBN policy or readiness.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type config struct {
	side, wire, sysfs string
	pf, vf, mtu       int
}

type link struct {
	Name     string `json:"ifname"`
	Alias    string `json:"ifalias"`
	Index    int    `json:"ifindex"`
	Peer     int    `json:"link_index"`
	PeerName string `json:"link"`
	MTU      int    `json:"mtu"`
	Info     struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
}

type runner func(string, ...string) ([]byte, error)

func main() {
	if err := run(os.Args[1:], execute); err != nil {
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			panic(errors.Join(err, writeErr))
		}
		os.Exit(1)
	}
}

func parse(args []string) (config, error) {
	c := config{}
	f := flag.NewFlagSet("vf-link", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.StringVar(&c.side, "side", "", "host or dpu")
	f.StringVar(&c.wire, "wire", "", "existing host-DPU Ethernet wire")
	f.StringVar(&c.sysfs, "sysfs-root", "/run/nico-local-hardware-sysfs", "modeled DPU sysfs directory")
	f.IntVar(&c.pf, "pf", -1, "physical function (0 or 1)")
	f.IntVar(&c.vf, "vf", -1, "virtual function (0 through 127)")
	f.IntVar(&c.mtu, "mtu", 1500, "initial endpoint MTU")
	if err := f.Parse(args); err != nil {
		return c, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid VF hardware arguments", Cause: err}
	}
	if f.NArg() != 0 || (c.side != "host" && c.side != "dpu") ||
		c.pf < 0 || c.pf > 1 || c.vf < 0 || c.vf > 127 || c.mtu < 1280 || c.mtu > 9212 {
		return c, invalid("Specify --side host|dpu, --wire, --pf 0|1 and --vf 0..127; MTU must be 1280..9212.")
	}
	if c.wire == "" || len(c.wire) > 15 || strings.ContainsAny(c.wire, "/: \t\n") ||
		c.wire == c.endpoint() || c.wire == c.peer() || !filepath.IsAbs(c.sysfs) || filepath.Clean(c.sysfs) == "/" {
		return c, invalid("Use an existing, distinct wire interface and an absolute, non-root sysfs directory.")
	}
	return c, nil
}

func invalid(hint string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Invalid VF hardware configuration", Hint: hint}
}

func (c config) endpoint() string {
	if c.side == "host" {
		return fmt.Sprintf("enp8s0f%dv%d", c.pf, c.vf)
	}
	return fmt.Sprintf("pf%dvf%d", c.pf, c.vf)
}

func (c config) peer() string { return fmt.Sprintf("vfl%dv%d", c.pf, c.vf) }
func (c config) channel() int { return c.pf*128 + c.vf }
func (c config) owner() string {
	return fmt.Sprintf("nico-vf-link:%s:%s:%d:%d", c.side, c.wire, c.pf, c.vf)
}

func run(args []string, command runner) error {
	c, err := parse(args)
	if err != nil {
		return err
	}
	if err := configure(c, command); err != nil {
		return err
	}
	if c.side == "dpu" {
		return representor(c, "/sys/class/net", func(source, target string) error {
			if err := unix.Mount(source, target, "", unix.MS_BIND, ""); err != nil {
				return failure("Cannot expose VF representor hardware attributes", target, err)
			}
			return nil
		})
	}
	return nil
}

func configure(c config, command runner) error {
	data, err := command("ip", "-j", "-d", "link", "show")
	if err != nil {
		return err
	}
	var links []link
	if err := json.Unmarshal(data, &links); err != nil {
		return failure("Cannot decode VF interface inventory", c.wire, err)
	}
	inventory := make(map[string]link)
	for _, item := range links {
		inventory[item.Name] = item
	}
	// iproute2 prints a peer name in the same namespace and a peer index
	// across namespaces. Resolve names from this same kernel snapshot.
	for name, item := range inventory {
		if item.Peer == 0 && item.PeerName != "" {
			item.Peer = inventory[item.PeerName].Index
			inventory[name] = item
		}
	}
	wire, exists := inventory[c.wire]
	if !exists || wire.MTU < c.mtu {
		return invalid("The wire must exist and its MTU must be at least the initial VF MTU.")
	}
	endpoint, endpointExists := inventory[c.endpoint()]
	peer, peerExists := inventory[c.peer()]
	if peerExists {
		if peer.Alias != c.owner() || peer.Info.Kind != "veth" || peer.Peer == 0 || peer.Peer == peer.Index ||
			(endpointExists && (endpoint.Alias != c.owner() || endpoint.Index != peer.Peer || endpoint.Peer != peer.Index)) {
			return invalid("An existing VF interface is not this wire's owned veth pair; inspect it before changing anything.")
		}
	} else if endpointExists {
		return invalid("The VF endpoint exists without its owned transport peer; inspect it before changing anything.")
	}
	if !peerExists {
		// Claim only the newly created pair. The veth creation path on the
		// guest ignores aliases; set both explicitly before exposing links.
		if _, err := command("ip", "link", "add", c.endpoint(), "mtu", strconv.Itoa(c.mtu),
			"type", "veth", "peer", "name", c.peer(), "mtu", strconv.Itoa(wire.MTU)); err != nil {
			return err
		}
		for _, name := range []string{c.endpoint(), c.peer()} {
			if _, err := command("ip", "link", "set", "dev", name, "alias", c.owner()); err != nil {
				return err
			}
		}
	}
	for _, name := range []string{c.endpoint(), c.peer()} {
		if name == c.endpoint() && peerExists && !endpointExists {
			continue // CNI owns the moved endpoint; only restore its peer.
		}
		if _, err := command("ethtool", "-K", name, "tx", "off", "gro", "off", "gso", "off", "tso", "off"); err != nil {
			return err
		}
		if _, err := command("ip", "link", "set", "dev", name, "up"); err != nil {
			return err
		}
	}
	for _, name := range []string{c.wire, c.peer()} {
		if err := ensureIngress(name, command); err != nil {
			return err
		}
	}
	// A virtio PF otherwise rejects unicast addressed to the distinct VF
	// MACs before tc can demultiplex them. Receive all destination MACs on
	// this shared hardware wire; the channel filters still isolate the VFs.
	if _, err := command("ip", "link", "set", "dev", c.wire, "promisc", "on"); err != nil {
		return err
	}
	// The outer 802.1ad ID identifies hardware functions, never VPCs. Inner
	// Ethernet headers (including tenant VLANs) remain unchanged. Untagged
	// PF frames do not match these ingress filters and keep their native path.
	tag, preference := strconv.Itoa(2048+c.channel()), strconv.Itoa(32000+c.channel())
	if _, err := command("tc", "filter", "replace", "dev", c.wire, "ingress", "protocol", "802.1ad", "pref", preference,
		"handle", "1", "flower", "skip_hw", "vlan_id", tag, "action", "vlan", "pop",
		"action", "mirred", "egress", "redirect", "dev", c.peer()); err != nil {
		return err
	}
	// A keyless flower rule matches every Ethernet frame and supports atomic
	// replacement. matchall rejects replacing its existing rule with EEXIST.
	_, err = command("tc", "filter", "replace", "dev", c.peer(), "ingress", "protocol", "all", "pref", "1",
		"handle", "1", "flower", "skip_hw", "action", "vlan", "push", "protocol", "802.1ad", "id", tag,
		"action", "mirred", "egress", "redirect", "dev", c.wire)
	return err
}

func ensureIngress(name string, command runner) error {
	data, err := command("tc", "-j", "qdisc", "show", "dev", name)
	if err != nil {
		return err
	}
	var qdiscs []struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(data, &qdiscs); err != nil {
		return failure("Cannot decode VF traffic-control inventory", name, err)
	}
	for _, qdisc := range qdiscs {
		if qdisc.Kind == "clsact" || qdisc.Kind == "ingress" {
			return nil
		}
	}
	// Never replace an existing qdisc: other VFs or native software can own
	// filters on this same wire.
	_, err = command("tc", "qdisc", "add", "dev", name, "clsact")
	return err
}

func representor(c config, netRoot string, mount func(string, string) error) error {
	source := filepath.Join(netRoot, c.endpoint())
	modeled := filepath.Join(c.sysfs, "net", c.endpoint())
	if err := os.MkdirAll(modeled, 0o755); err != nil { // #nosec G301,G703 -- The validated service sysfs root and generated VF identity select a public sysfs mirror directory.
		return failure("Cannot create VF hardware attributes", modeled, err)
	}
	for _, name := range []string{"address", "ifindex", "iflink", "mtu", "operstate", "type", "carrier", "dev_id", "dev_port"} {
		value, err := os.ReadFile(filepath.Join(source, name)) // #nosec G304,G703 -- The VF name is generated from bounded PF/VF numbers and sysfs attribute names come from a fixed list.
		if err != nil {
			if errors.Is(err, os.ErrNotExist) || (name == "carrier" && errors.Is(err, unix.EINVAL)) {
				continue
			}
			return failure("Cannot read VF representor attribute", name, err)
		}
		if err := os.WriteFile(filepath.Join(modeled, name), value, 0o644); err != nil { // #nosec G306,G703 -- Only fixed sysfs attributes in the generated VF mirror are written; public reads match kernel sysfs.
			return failure("Cannot write VF representor attribute", name, err)
		}
	}
	for _, attribute := range []struct{ name, value string }{
		{"phys_port_name", fmt.Sprintf("c1pf%dvf%d\n", c.pf, c.vf)},
		{"phys_switch_id", "020000000001\n"},
	} {
		if err := os.WriteFile(filepath.Join(modeled, attribute.name), []byte(attribute.value), 0o644); err != nil { // #nosec G306,G703 -- Only fixed switch identity attributes in the generated VF mirror are written; public reads match sysfs.
			return failure("Cannot write VF switch identity", attribute.name, err)
		}
	}
	target, err := filepath.EvalSymlinks(source)
	if err != nil {
		return failure("Cannot resolve VF representor sysfs", source, err)
	}
	a, err := os.Stat(modeled) // #nosec G703 -- The directory is the generated VF entry under the validated service sysfs root.
	if err != nil {
		return failure("Cannot inspect modeled VF sysfs", modeled, err)
	}
	b, err := os.Stat(target) // #nosec G703 -- The path resolves the generated VF entry from the kernel sysfs root.
	if err != nil {
		return failure("Cannot inspect VF sysfs mount", target, err)
	}
	if os.SameFile(a, b) {
		return nil
	}
	return mount(modeled, target)
}

func failure(summary, item string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary,
		Fields: []diagnostic.Field{{Label: "hardware item", Value: item}}, Cause: cause}
}

func execute(name string, args ...string) ([]byte, error) {
	output, err := subprocess.Output(context.Background(), subprocess.Spec{
		Operation: "configure VF hardware", Executable: name, Arguments: args, CaptureOutput: true,
	})
	if err != nil {
		fields := []diagnostic.Field{{Label: "command", Value: name + " " + strings.Join(args, " ")}}
		var process *subprocess.Failure
		if errors.As(err, &process) && strings.TrimSpace(process.Output) != "" {
			fields = append(fields, diagnostic.Field{Label: "tool output", Value: strings.TrimSpace(process.Output)})
		}
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable,
			Summary: "Cannot configure VF hardware", Fields: fields, Cause: err}
	}
	return output, nil
}
