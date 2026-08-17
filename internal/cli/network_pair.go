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

func (c *CLI) pairService() pairing.Service {
	return pairing.Service{Store: c.Store, EndpointCheck: c.PairEndpointCheck}
}

func (c *CLI) networkPairOffer(args []string) int {
	flags := flag.NewFlagSet("network pair offer", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	advertise := flags.String("advertise", "", "numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 51820, "local WireGuard UDP listen port")
	mtu := flags.Int("mtu", 0, "WireGuard interface MTU (default: network MTU plus encapsulation overhead)")
	quiet := flags.Bool("quiet", false, "print only the offer token")
	flags.BoolVar(quiet, "q", false, "print only the offer token")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair offer", err))
	}
	if flags.NArg() != 1 || *listenPort < 1 || *listenPort > 65535 || *mtu < 0 || *mtu > 65535 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network pair offer options are invalid", Fields: []diagnostic.Field{{Label: "usage", Value: "vm network pair offer [options] <network>"}, {Label: "expected listen port", Value: "1–65535"}}})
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
	network, err := c.resolveNetwork(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	pair, offer, err := c.pairService().Offer(network, pairing.OfferOptions{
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
		fmt.Fprintf(c.Stderr, "Network: %s\nPair: %s\nFingerprint: %s\nVerify this fingerprint with the responder.\n", network.Name, pair.ID, fingerprint)
	}
	fmt.Fprintln(c.Stdout, token)
	return 0
}

func (c *CLI) networkPairAccept(args []string) int {
	flags := flag.NewFlagSet("network pair accept", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	advertise := flags.String("advertise", "", "optional numeric endpoint advertised to the peer")
	listenPort := flags.Int("listen-port", 0, "fixed local WireGuard UDP port (default: automatic)")
	keepalive := flags.Duration("persistent-keepalive", 0, "WireGuard persistent keepalive interval")
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	quiet := flags.Bool("quiet", false, "print only the response token")
	flags.BoolVar(quiet, "q", false, "print only the response token")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair accept", err))
	}
	if flags.NArg() != 2 || *listenPort < 0 || *listenPort > 65535 || *keepalive < 0 || *keepalive%time.Second != 0 {
		return c.usageFail(&diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "network pair acceptance options are invalid", Fields: []diagnostic.Field{{Label: "usage", Value: "vm network pair accept [options] <network> TOKEN"}, {Label: "expected", Value: "one local network, one offer token, a valid listen port, and a whole-second non-negative keepalive"}}})
	}
	if *advertise != "" {
		if err := validateAdvertisedEndpoint(*advertise); err != nil {
			return c.fail(err)
		}
	}
	offer, err := pairing.DecodeOffer(flags.Arg(1))
	if err != nil {
		return c.fail(pairTokenError("offer", err))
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
	network, err := c.resolveNetwork(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	pair, response, err := c.pairService().Accept(network, offer, pairing.AcceptOptions{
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
		fmt.Fprintf(c.Stderr, "Configured network pair %s for %s. Response fingerprint: %s\n", pair.ID, network.Name, responseFingerprint)
	}
	fmt.Fprintln(c.Stdout, token)
	return 0
}

func (c *CLI) networkPairComplete(args []string) int {
	flags := flag.NewFlagSet("network pair complete", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	yes := flags.Bool("yes", false, "confirm the displayed fingerprint")
	if err := flags.Parse(args); err != nil {
		return c.usageFail(flagParseError("vm network pair complete", err))
	}
	if flags.NArg() != 2 {
		return c.usageFail(requiredInput("network and response token", "vm network pair complete", "vm network pair complete [--yes] <network> TOKEN"))
	}
	response, err := pairing.DecodeResponse(flags.Arg(1))
	if err != nil {
		return c.fail(pairTokenError("response", err))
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
	network, err := c.resolveNetwork(flags.Arg(0))
	if err != nil {
		return c.fail(err)
	}
	pair, err := c.pairService().Complete(network, response)
	if err != nil {
		return c.fail(err)
	}
	c.tryReconcilePair(pair)
	fmt.Fprintf(c.Stdout, "configured %s %s %s\n", pair.ID, network.Name, pair.RemoteNetworkName)
	return 0
}

func (c *CLI) networkPairDecode(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("pair token", "vm network pair decode", "vm network pair decode TOKEN"))
	}
	decoded, err := pairing.Decode(args[0])
	if err != nil {
		return c.fail(pairTokenError("offer or response", err))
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
	pairs, err := c.Store.ListNetworkPairs()
	if err != nil {
		return c.fail(err)
	}
	w := tabwriter.NewWriter(c.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PAIR\tLOCAL NETWORK\tREMOTE NETWORK\tEXCHANGE\tRUNTIME\tLAST HANDSHAKE\tENDPOINT")
	for _, pair := range pairs {
		observation := c.observePair(pair)
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", pair.ID, pair.LocalNetworkName(),
			pair.RemoteNetworkName, pair.ExchangeState, observation.Runtime,
			formatPairHandshake(observation.LatestHandshake), pair.RemoteEndpoint)
	}
	_ = w.Flush()
	return 0
}

type networkPairView struct {
	Configuration domain.NetworkPair     `json:"configuration"`
	Runtime       domain.PairObservation `json:"runtime"`
}

func (c *CLI) networkPairInspect(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network pair", "vm network pair inspect", "vm network pair inspect <pair>"))
	}
	pair, err := c.Store.NetworkPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.writeJSON(networkPairView{Configuration: pair, Runtime: c.observePair(pair)})
}

func (c *CLI) networkPairReconcile(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network pair", "vm network pair reconcile", "vm network pair reconcile <pair>"))
	}
	pair, err := c.Store.NetworkPair(args[0])
	if err != nil {
		return c.fail(err)
	}
	if pair.ExchangeState != domain.PairConfigured {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair cannot be reconciled", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "exchange state", Value: string(pair.ExchangeState)}, {Label: "required exchange state", Value: string(domain.PairConfigured)}}, Hint: "complete the pairing exchange before reconciling it"})
	}
	if pair.ProtocolVersion != 2 || len(pair.Segments) != 1 || pair.LocalNetworkID == "" {
		return c.fail(&diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "legacy stack pair cannot be reconciled as a network pair", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "configured network count", Value: strconv.Itoa(len(pair.Segments))}}, Hint: "remove the legacy pair on both hosts, then pair one network by name"})
	}
	if err := c.reconcilePair(pair); err != nil {
		return c.fail(err)
	}
	observation := c.observePair(pair)
	fmt.Fprintf(c.Stdout, "applied %s %s runtime=%s last-handshake=%s\n", pair.ID,
		pair.LocalNetworkName(), observation.Runtime, formatPairHandshake(observation.LatestHandshake))
	return 0
}

func (c *CLI) networkPairCancel(args []string) int {
	if len(args) != 1 {
		return c.usageFail(requiredInput("network pair", "vm network pair cancel", "vm network pair cancel <pair>"))
	}
	pair, err := c.Store.NetworkPair(args[0])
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
	pair, err := c.Store.NetworkPair(args[0])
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

func (c *CLI) reconcilePair(pair domain.NetworkPair) error {
	if c.PairRuntime == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network pair runtime is unavailable", Fields: []diagnostic.Field{{Label: "required runtime", Value: "WireGuard"}}}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return c.PairRuntime.Reconcile(ctx, pair)
}

func (c *CLI) tryReconcilePair(pair domain.NetworkPair) {
	if err := c.reconcilePair(pair); err == nil {
		return
	}
	fmt.Fprintf(c.Stderr, "warning: network pair %s is configured but its runtime is not active\n", pair.ID)
	fmt.Fprintf(c.Stderr, "  hint: run `sudo vm --state-dir %q network pair reconcile %s`\n", c.Store.Dir(), pair.ID)
}

func (c *CLI) observePair(pair domain.NetworkPair) domain.PairObservation {
	if c.PairRuntime == nil {
		return domain.PairObservation{Runtime: domain.PairRuntimeUnknown, Detail: "pair runtime is unavailable", ObservedAt: time.Now().UTC()}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return c.PairRuntime.ObservePair(ctx, pair)
}

func formatPairHandshake(value time.Time) string {
	if value.IsZero() {
		return "never"
	}
	return value.UTC().Format(time.RFC3339)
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

func pairTokenError(kind string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInvalidInput, Summary: "network pair token is invalid",
		Fields: []diagnostic.Field{{Label: "expected token", Value: kind}, {Label: "reason", Value: cause.Error()}},
		Hint:   "copy the complete token exactly as printed; create a new v2 offer when the token starts with vmp1",
		Cause:  cause,
	}
}
