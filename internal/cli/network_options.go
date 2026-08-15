package cli

import (
	"flag"
	"fmt"
	"net"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
)

type repeatedString []string

func (values *repeatedString) String() string { return strings.Join(*values, ",") }

func (values *repeatedString) Set(value string) error {
	*values = append(*values, value)
	return nil
}

type machineNetworkOption struct {
	Name string
	IP   string
}

type machineNetworkOptions struct {
	networks repeatedString
	ips      repeatedString
}

func (options *machineNetworkOptions) bind(flags *flag.FlagSet) {
	flags.Var(&options.networks, "network", "flat L2 network name (repeatable)")
	flags.Var(&options.ips, "ip", "guest CIDR or <network>:<CIDR> (repeatable)")
}

func (options machineNetworkOptions) attachments() ([]machineNetworkOption, error) {
	networks := []string(options.networks)
	if len(networks) == 0 {
		networks = []string{"default"}
	}

	attachments := make([]machineNetworkOption, 0, len(networks))
	indexes := make(map[string]int, len(networks))
	for _, name := range networks {
		if name == "" {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network name cannot be empty", Fields: []diagnostic.Field{{Label: "option", Value: "--network"}}}
		}
		if _, exists := indexes[name]; exists {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network is attached more than once", Fields: []diagnostic.Field{{Label: "network", Value: name}}, Hint: "specify each network only once"}
		}
		indexes[name] = len(attachments)
		attachments = append(attachments, machineNetworkOption{Name: name})
	}

	for _, value := range options.ips {
		name, cidr, qualified, err := parseIPOption(value)
		if err != nil {
			return nil, err
		}
		if !qualified {
			if len(attachments) != 1 {
				return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address does not identify a network", Fields: []diagnostic.Field{{Label: "received IP", Value: value}, {Label: "attached networks", Value: strings.Join(networks, ", ")}}, Hint: "use '--ip <network>:<CIDR>'"}
			}
			name = attachments[0].Name
		}
		index, attached := indexes[name]
		if !attached {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address references an unattached network", Fields: []diagnostic.Field{{Label: "network", Value: name}, {Label: "received IP", Value: value}}, Hint: fmt.Sprintf("attach the network with '--network %s' or correct the --ip value", name)}
		}
		if attachments[index].IP != "" {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network has more than one IP address", Fields: []diagnostic.Field{{Label: "network", Value: name}, {Label: "received IPs", Value: attachments[index].IP + ", " + cidr}}, Hint: "specify at most one --ip value for each network"}
		}
		attachments[index].IP = cidr
	}
	return attachments, nil
}

func parseIPOption(value string) (name, cidr string, qualified bool, err error) {
	if normalized, normalizeErr := normalizeCIDR(value); normalizeErr == nil {
		return "", normalized, false, nil
	}
	name, rawCIDR, found := strings.Cut(value, ":")
	if !found || name == "" || rawCIDR == "" {
		return "", "", false, invalidIP(value, nil)
	}
	normalized, normalizeErr := normalizeCIDR(rawCIDR)
	if normalizeErr != nil {
		return "", "", false, invalidIP(value, normalizeErr)
	}
	return name, normalized, true, nil
}

func invalidIP(value string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "IP address is invalid", Fields: []diagnostic.Field{{Label: "option", Value: "--ip"}, {Label: "received value", Value: value}, {Label: "expected format", Value: "<CIDR> or <network>:<CIDR>"}}, Cause: cause}
}

func normalizeCIDR(value string) (string, error) {
	ip, network, err := net.ParseCIDR(value)
	if err != nil {
		return "", fmt.Errorf("invalid CIDR: %w", err)
	}
	ones, _ := network.Mask.Size()
	return fmt.Sprintf("%s/%d", ip.String(), ones), nil
}
