package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/pairing"
	vmstack "github.com/awrenn/vm/internal/stack"
)

func (c *CLI) networkPair(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(c.Stderr, "usage: vm network pair <offer|accept|complete|decode|endpoints|list|inspect|reconcile|cancel|remove>")
		return 2
	}
	switch args[0] {
	case "offer":
		return c.networkPairOffer(args[1:])
	case "accept":
		return c.networkPairAccept(args[1:])
	case "complete":
		return c.networkPairComplete(args[1:])
	case "decode":
		return c.networkPairDecode(args[1:])
	case "endpoints":
		return c.networkPairEndpoints(args[1:])
	case "list", "ls":
		return c.networkPairList(args[1:])
	case "inspect":
		return c.networkPairInspect(args[1:])
	case "reconcile":
		return c.networkPairReconcile(args[1:])
	case "cancel":
		return c.networkPairCancel(args[1:])
	case "remove", "rm":
		return c.networkPairRemove(args[1:])
	default:
		fmt.Fprintf(c.Stderr, "vm: unknown network pair command %q\n", args[0])
		return 2
	}
}

func (c *CLI) pairService() pairing.Service { return pairing.Service{Store: c.Store} }

func (c *CLI) networkPairOffer(args []string) int {
	flags := flag.NewFlagSet("network pair offer", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	advertise := flags.String("advertise", "", "numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 51820, "local WireGuard UDP listen port")
	mtu := flags.Int("mtu", 1380, "WireGuard interface MTU")
	quiet := flags.Bool("quiet", false, "print only the offer token")
	flags.BoolVar(quiet, "q", false, "print only the offer token")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *listenPort < 1 || *listenPort > 65535 {
		fmt.Fprintln(c.Stderr, "vm: network pair offer requires no arguments and a listen port between 1 and 65535")
		return 2
	}
	if *advertise == "" {
		if *quiet || !c.interactive() {
			c.printEndpointRetry(*listenPort)
			return 2
		}
		selected, err := c.selectEndpoint(*listenPort)
		if err != nil {
			return c.fail(err)
		}
		*advertise = selected
	}
	if err := validateAdvertisedEndpoint(*advertise); err != nil {
		return c.fail(err)
	}
	config, err := vmstack.Load(*file)
	if err != nil {
		return c.fail(err)
	}
	pair, offer, err := c.pairService().Offer(config, pairing.OfferOptions{
		Endpoint: *advertise, ListenPort: *listenPort, MTU: *mtu,
	})
	if err != nil {
		return c.fail(err)
	}
	token, err := pairing.EncodeOffer(offer)
	if err != nil {
		return c.fail(err)
	}
	if !*quiet {
		fingerprint, _ := pairing.Fingerprint(offer)
		fmt.Fprintf(c.Stderr, "Pair: %s\nFingerprint: %s\nVerify this fingerprint with the responder.\n", pair.ID, fingerprint)
	}
	fmt.Fprintln(c.Stdout, token)
	return 0
}

func (c *CLI) networkPairAccept(args []string) int {
	flags := flag.NewFlagSet("network pair accept", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	advertise := flags.String("advertise", "", "optional numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 0, "fixed local WireGuard UDP port (default: automatic)")
	keepalive := flags.Duration("persistent-keepalive", 0, "WireGuard persistent keepalive interval")
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	quiet := flags.Bool("quiet", false, "print only the response token")
	flags.BoolVar(quiet, "q", false, "print only the response token")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 || *listenPort < 0 || *listenPort > 65535 || *keepalive < 0 || *keepalive%time.Second != 0 {
		fmt.Fprintln(c.Stderr, "vm: network pair accept requires one offer token and a whole-second non-negative keepalive")
		return 2
	}
	if *advertise != "" {
		if err := validateAdvertisedEndpoint(*advertise); err != nil {
			return c.fail(err)
		}
	}
	offer, err := pairing.DecodeOffer(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	fingerprint, _ := pairing.Fingerprint(offer)
	if !*yes {
		if *quiet || !c.interactive() {
			fmt.Fprintf(c.Stderr, "vm: fingerprint confirmation required; verify %s and retry with --yes\n", fingerprint)
			return 2
		}
		if !c.confirmFingerprint(fingerprint) {
			fmt.Fprintln(c.Stderr, "vm: pair acceptance cancelled")
			return 1
		}
	}
	config, err := vmstack.Load(*file)
	if err != nil {
		return c.fail(err)
	}
	pair, response, err := c.pairService().Accept(config, offer, pairing.AcceptOptions{
		Endpoint: *advertise, ListenPort: *listenPort, PersistentKeepalive: int(keepalive.Seconds()),
	})
	if err != nil {
		return c.fail(err)
	}
	c.tryReconcilePair(pair)
	token, err := pairing.EncodeResponse(response)
	if err != nil {
		return c.fail(err)
	}
	if !*quiet {
		responseFingerprint, _ := pairing.Fingerprint(response)
		fmt.Fprintf(c.Stderr, "Accepted pair %s. Response fingerprint: %s\n", pair.ID, responseFingerprint)
	}
	fmt.Fprintln(c.Stdout, token)
	return 0
}

func (c *CLI) networkPairComplete(args []string) int {
	flags := flag.NewFlagSet("network pair complete", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(c.Stderr, "vm: network pair complete requires one response token")
		return 2
	}
	response, err := pairing.DecodeResponse(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	fingerprint, _ := pairing.Fingerprint(response)
	if !*yes {
		if !c.interactive() {
			fmt.Fprintf(c.Stderr, "vm: fingerprint confirmation required; verify %s and retry with --yes\n", fingerprint)
			return 2
		}
		if !c.confirmFingerprint(fingerprint) {
			fmt.Fprintln(c.Stderr, "vm: pair completion cancelled")
			return 1
		}
	}
	config, err := vmstack.Load(*file)
	if err != nil {
		return c.fail(err)
	}
	pair, err := c.pairService().Complete(config, response)
	if err != nil {
		return c.fail(err)
	}
	c.tryReconcilePair(pair)
	fmt.Fprintf(c.Stdout, "paired %s\n", pair.ID)
	return 0
}

func (c *CLI) networkPairDecode(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(c.Stderr, "usage: vm network pair decode TOKEN")
		return 2
	}
	decoded, err := pairing.Decode(args[0])
	if err != nil {
		return c.fail(err)
	}
	data, err := json.MarshalIndent(decoded, "", "  ")
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.Stdout, string(data))
	return 0
}

func (c *CLI) networkPairEndpoints(args []string) int {
	flags := flag.NewFlagSet("network pair endpoints", flag.ContinueOnError)
	flags.SetOutput(c.Stderr)
	port := flags.Int("port", 51820, "advertised UDP port")
	jsonOutput := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	candidates, err := c.PairEndpoints.Discover(*port)
	if err != nil {
		return c.fail(err)
	}
	if *jsonOutput {
		return c.writeJSON(candidates)
	}
	c.printEndpointCandidates(c.Stdout, candidates)
	return 0
}

func (c *CLI) networkPairList(args []string) int {
	if len(args) != 0 {
		return 2
	}
	pairs, err := c.Store.ListStackPairs()
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PAIR\tROLE\tSTATE\tENDPOINT")
	for _, pair := range pairs {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", pair.ID, pair.Role, pair.State, pair.RemoteEndpoint)
	}
	_ = w.Flush()
	return 0
}

func (c *CLI) networkPairInspect(args []string) int {
	if len(args) != 1 {
		return 2
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.writeJSON(pair)
}

func (c *CLI) networkPairReconcile(args []string) int {
	if len(args) != 1 {
		return 2
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	if pair.State != domain.PairPaired {
		return c.fail(errors.New("pending pair has no peer to reconcile"))
	}
	if err := c.reconcilePair(pair); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "reconciled %s\n", pair.ID)
	return 0
}

func (c *CLI) networkPairCancel(args []string) int {
	if len(args) != 1 {
		return 2
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	if err := c.pairService().Cancel(pair); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "cancelled %s\n", pair.ID)
	return 0
}

func (c *CLI) networkPairRemove(args []string) int {
	if len(args) != 1 {
		return 2
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	if c.PairRuntime != nil {
		if err := c.PairRuntime.Remove(context.Background(), pair); err != nil {
			return c.fail(err)
		}
	}
	if err := c.pairService().Remove(pair); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "removed %s\n", pair.ID)
	return 0
}

func (c *CLI) reconcilePair(pair domain.StackPair) error {
	if c.PairRuntime == nil {
		return errors.New("WireGuard runtime is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.PairRuntime.Reconcile(ctx, pair)
}

func (c *CLI) tryReconcilePair(pair domain.StackPair) {
	if err := c.reconcilePair(pair); err == nil {
		return
	}
	fmt.Fprintf(c.Stderr, "warning: network pair %s is saved but its runtime is not active\n", pair.ID)
	fmt.Fprintf(c.Stderr, "  hint: run `sudo vm --state-dir %q network pair reconcile %s`\n", c.Store.Dir(), pair.ID)
}

func (c *CLI) interactive() bool {
	input, inputOK := c.Stdin.(*os.File)
	errorOutput, errorOK := c.Stderr.(*os.File)
	if !inputOK || !errorOK {
		return false
	}
	inputInfo, inputErr := input.Stat()
	errorInfo, errorErr := errorOutput.Stat()
	return inputErr == nil && errorErr == nil && inputInfo.Mode()&os.ModeCharDevice != 0 && errorInfo.Mode()&os.ModeCharDevice != 0
}

func (c *CLI) confirmFingerprint(fingerprint string) bool {
	fmt.Fprintf(c.Stderr, "Verify peer fingerprint %s. Type it to continue: ", fingerprint)
	line, _ := bufio.NewReader(c.Stdin).ReadString('\n')
	return strings.EqualFold(strings.TrimSpace(line), fingerprint)
}

func (c *CLI) selectEndpoint(port int) (string, error) {
	candidates, err := c.PairEndpoints.Discover(port)
	if err != nil {
		return "", err
	}
	fmt.Fprintln(c.Stderr, "Select the endpoint the other host can reach:")
	for index, candidate := range candidates {
		label := candidate.Scope
		if candidate.DefaultRoute {
			label += ", default route"
		}
		fmt.Fprintf(c.Stderr, "  %d. %-24s %-12s %s\n", index+1, candidate.Endpoint, candidate.Interface, label)
	}
	fmt.Fprintf(c.Stderr, "  %d. Enter another endpoint\n  q. Cancel\nSelection: ", len(candidates)+1)
	reader := bufio.NewReader(c.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	choice := strings.TrimSpace(line)
	if strings.EqualFold(choice, "q") {
		return "", errors.New("endpoint selection cancelled")
	}
	index, err := strconv.Atoi(choice)
	if err != nil || index < 1 || index > len(candidates)+1 {
		return "", errors.New("invalid endpoint selection")
	}
	if index <= len(candidates) {
		if candidates[index-1].Scope == "private" {
			fmt.Fprintln(c.Stderr, "Private endpoints must be routed from the peer or backed by an explicit UDP port forward.")
		}
		return candidates[index-1].Endpoint, nil
	}
	fmt.Fprint(c.Stderr, "Endpoint: ")
	line, err = reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	endpoint := strings.TrimSpace(line)
	return endpoint, validateAdvertisedEndpoint(endpoint)
}

func (c *CLI) printEndpointRetry(port int) {
	fmt.Fprintln(c.Stderr, "vm: --advertise is required when input is non-interactive or --quiet is used")
	if c.PairEndpoints != nil {
		if candidates, err := c.PairEndpoints.Discover(port); err == nil {
			c.printEndpointCandidates(c.Stderr, candidates)
		}
	}
	fmt.Fprintf(c.Stderr, "retry with: vm network pair offer --advertise <IP>:%d\n", port)
}

func (c *CLI) printEndpointCandidates(output io.Writer, candidates []pairing.EndpointCandidate) {
	w := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ENDPOINT\tINTERFACE\tSCOPE\tDEFAULT ROUTE")
	for _, candidate := range candidates {
		fmt.Fprintf(w, "%s\t%s\t%s\t%t\n", candidate.Endpoint, candidate.Interface, candidate.Scope, candidate.DefaultRoute)
	}
	_ = w.Flush()
}

func validateAdvertisedEndpoint(value string) error {
	endpoint, err := netip.ParseAddrPort(value)
	if err != nil || !endpoint.Addr().IsValid() || endpoint.Port() == 0 {
		return fmt.Errorf("advertised endpoint %q must be a numeric IP and port", value)
	}
	return nil
}
