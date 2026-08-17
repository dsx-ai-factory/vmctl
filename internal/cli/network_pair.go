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

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/pairing"
	vmstack "github.com/awrenn/vm/internal/stack"
)

func (c *CLI) networkPair(args []string) int {
	if len(args) == 0 {
		return c.usageFail(requiredInput("network pair command", "vm network pair", "vm network pair <offer|accept|complete|decode|endpoints|list|inspect|reconcile|cancel|remove>"))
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
		return c.usageFail(unknownSubcommand("network pair", args[0], "offer, accept, complete, decode, endpoints, list, inspect, reconcile, cancel, or remove"))
	}
}

func (c *CLI) pairService() pairing.Service { return pairing.Service{Store: c.Store} }

func (c *CLI) networkPairOffer(args []string) int {
	flags := flag.NewFlagSet("network pair offer", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	advertise := flags.String("advertise", "", "numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 51820, "local WireGuard UDP listen port")
	mtu := flags.Int("mtu", 1380, "WireGuard interface MTU")
	quiet := flags.Bool("quiet", false, "print only the offer token")
	flags.BoolVar(quiet, "q", false, "print only the offer token")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair offer", err))
	}
	if flags.NArg() != 0 || *listenPort < 1 || *listenPort > 65535 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network pair offer options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm network pair offer"}, {Label: "expected listen port", Value: "1–65535"}}})
	}
	if *advertise == "" {
		if *quiet || !c.interactive() {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "advertised endpoint is required", Fields: []diagnostic.Field{{Label: "option", Value: "--advertise"}, {Label: "reason", Value: "input is non-interactive or quiet mode is enabled"}}, Hint: fmt.Sprintf("retry with '--advertise <IP>:%d'", *listenPort)})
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
	flags.SetOutput(io.Discard)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	advertise := flags.String("advertise", "", "optional numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 0, "fixed local WireGuard UDP port (default: automatic)")
	keepalive := flags.Duration("persistent-keepalive", 0, "WireGuard persistent keepalive interval")
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	quiet := flags.Bool("quiet", false, "print only the response token")
	flags.BoolVar(quiet, "q", false, "print only the response token")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair accept", err))
	}
	if flags.NArg() != 1 || *listenPort < 0 || *listenPort > 65535 || *keepalive < 0 || *keepalive%time.Second != 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network pair acceptance options are invalid", Fields: []diagnostic.Field{{Label: "command", Value: "vm network pair accept"}, {Label: "expected", Value: "one offer token, a valid listen port, and a whole-second non-negative keepalive"}}})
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
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "fingerprint confirmation is required", Fields: []diagnostic.Field{{Label: "peer fingerprint", Value: fingerprint}}, Hint: "verify the fingerprint with the peer and retry with '--yes'"})
		}
		if !c.confirmFingerprint(fingerprint) {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair acceptance was cancelled"})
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
	flags.SetOutput(io.Discard)
	file := flags.String("f", "vm.yaml", "stack YAML file")
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair complete", err))
	}
	if flags.NArg() != 1 {
		return c.usageFail(requiredInput("response token", "vm network pair complete", "vm network pair complete [--yes] TOKEN"))
	}
	response, err := pairing.DecodeResponse(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	fingerprint, _ := pairing.Fingerprint(response)
	if !*yes {
		if !c.interactive() {
			return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "fingerprint confirmation is required", Fields: []diagnostic.Field{{Label: "peer fingerprint", Value: fingerprint}}, Hint: "verify the fingerprint with the peer and retry with '--yes'"})
		}
		if !c.confirmFingerprint(fingerprint) {
			return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair completion was cancelled"})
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
		return c.usageFail(requiredInput("pair token", "vm network pair decode", "vm network pair decode TOKEN"))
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
	flags.SetOutput(io.Discard)
	port := flags.Int("port", 51820, "advertised UDP port")
	jsonOutput := flags.Bool("json", false, "print JSON")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair endpoints", err))
	}
	if flags.NArg() != 0 {
		return c.usageFail(unexpectedArguments("vm network pair endpoints", flags.Args(), "vm network pair endpoints [--port PORT] [--json]"))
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
		return c.usageFail(unexpectedArguments("vm network pair list", args, "vm network pair list"))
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
		return c.usageFail(requiredInput("network pair", "vm network pair inspect", "vm network pair inspect <pair>"))
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.writeJSON(pair)
}

func (c *CLI) networkPairReconcile(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network pair", "vm network pair reconcile", "vm network pair reconcile <pair>"))
	}
	pair, err := c.Store.StackPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	if pair.State != domain.PairPaired {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair cannot be reconciled", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "current state", Value: string(pair.State)}, {Label: "required state", Value: string(domain.PairPaired)}}, Hint: "complete the pairing exchange before reconciling it"})
	}
	if err := c.reconcilePair(pair); err != nil {
		return c.fail(err)
	}
	fmt.Fprintf(c.Stdout, "reconciled %s\n", pair.ID)
	return 0
}

func (c *CLI) networkPairCancel(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network pair", "vm network pair cancel", "vm network pair cancel <pair>"))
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
		return c.usageFail(requiredInput("network pair", "vm network pair remove", "vm network pair remove <pair>"))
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
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network pair runtime is unavailable", Fields: []diagnostic.Field{{Label: "required runtime", Value: "WireGuard"}}}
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
	fmt.Fprintf(c.Stderr, "Verify peer fingerprint %s. Press Enter to accept the displayed fingerprint, or type it to confirm: ", fingerprint)
	line, _ := bufio.NewReader(c.Stdin).ReadString('\n')
	input := strings.TrimSpace(line)
	return input == "" || strings.EqualFold(input, fingerprint)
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
		return "", &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "endpoint selection was cancelled"}
	}
	index, err := strconv.Atoi(choice)
	if err != nil || index < 1 || index > len(candidates)+1 {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "endpoint selection is invalid", Hint: "select a listed endpoint number or enter another endpoint", Cause: err}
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
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "advertised endpoint is invalid", Fields: []diagnostic.Field{{Label: "received endpoint", Value: value}, {Label: "expected format", Value: "<numeric-IP>:<port>"}}, Cause: err}
	}
	return nil
}
