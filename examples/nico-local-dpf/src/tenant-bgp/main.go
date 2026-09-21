// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	defaultConfigPath  = "/etc/frr/frr.conf"
	defaultMetadataURL = "http://169.254.169.254"
	defaultTenantASN   = uint32(64512)
)

type options struct {
	configPath  string
	metadataURL string
	tenantASN   uint32
}

type route struct {
	Gateway string `json:"gateway"`
	Device  string `json:"dev"`
	Source  string `json:"prefsrc"`
}

type bgpConfig struct {
	Hostname  string
	Device    string
	HostIP    netip.Addr
	Gateway   netip.Addr
	LocalASN  uint32
	RemoteASN uint32
}

type dependencies struct {
	runCommand    func(context.Context, string, ...string) ([]byte, error)
	fetchMetadata func(context.Context, string) ([]byte, error)
	hostname      func() (string, error)
	owner         func() (int, int, error)
}

func main() {
	configPath := flag.String("config", defaultConfigPath, "FRR configuration path")
	metadataURL := flag.String("metadata-url", defaultMetadataURL, "NICo instance metadata base URL")
	tenantASN := flag.Uint("tenant-asn", uint(defaultTenantASN), "private ASN used by the example tenant")
	flag.Parse()

	if *tenantASN == 0 || uint64(*tenantASN) > uint64(^uint32(0)) {
		renderError(*configPath, fmt.Errorf("tenant ASN %d is outside the supported 32-bit range", *tenantASN))
		os.Exit(2)
	}

	err := configure(context.Background(), options{
		configPath:  *configPath,
		metadataURL: *metadataURL,
		tenantASN:   uint32(*tenantASN), // #nosec G115 -- The flag is checked for the nonzero uint32 range before this conversion.
	}, dependencies{
		runCommand:    commandOutput,
		fetchMetadata: httpGet,
		hostname:      os.Hostname,
		owner:         frrOwner,
	})
	if err != nil {
		renderError(*configPath, err)
		os.Exit(1)
	}
}

func renderError(configPath string, err error) {
	fmt.Fprintf(os.Stderr, "NICo tenant BGP configuration failed\n  FRR configuration: %s\n  cause: %v\nhint: verify that the tenant interface has a NICo lease and that FMDS is reachable\n", configPath, err)
}

func configure(ctx context.Context, opts options, deps dependencies) error {
	config, err := discover(ctx, opts, deps)
	if err != nil {
		return err
	}
	uid, gid, err := deps.owner()
	if err != nil {
		return fmt.Errorf("resolve FRR file ownership: %w", err)
	}
	if err := writeAtomic(opts.configPath, render(config), uid, gid); err != nil {
		return fmt.Errorf("write FRR configuration: %w", err)
	}
	return nil
}

func discover(ctx context.Context, opts options, deps dependencies) (bgpConfig, error) {
	metadataBase, err := url.Parse(opts.metadataURL)
	if err != nil {
		return bgpConfig{}, fmt.Errorf("parse metadata URL: %w", err)
	}
	metadataIP, err := netip.ParseAddr(metadataBase.Hostname())
	if err != nil || !metadataIP.Is4() {
		return bgpConfig{}, fmt.Errorf("metadata URL host must be an IPv4 address: %q", metadataBase.Hostname())
	}

	// An ICMP redirect for FMDS can replace the resolved route's next hop
	// with the metadata address. Read the matched FIB route to retain the
	// DHCP gateway, which is the DPU's tenant BGP address.
	routeOutput, err := deps.runCommand(ctx, "ip", "-4", "-json", "route", "get", "fibmatch", metadataIP.String())
	if err != nil {
		return bgpConfig{}, fmt.Errorf("resolve tenant route to FMDS: %w", err)
	}
	var routes []route
	if err := json.Unmarshal(routeOutput, &routes); err != nil {
		return bgpConfig{}, fmt.Errorf("decode tenant route to FMDS: %w", err)
	}
	if len(routes) != 1 {
		return bgpConfig{}, fmt.Errorf("expected one tenant route to FMDS, got %d", len(routes))
	}
	hostIP, err := netip.ParseAddr(routes[0].Source)
	if err != nil || !hostIP.Is4() {
		return bgpConfig{}, fmt.Errorf("tenant route has invalid preferred source %q", routes[0].Source)
	}
	gateway, err := netip.ParseAddr(routes[0].Gateway)
	if err != nil || !gateway.Is4() {
		return bgpConfig{}, fmt.Errorf("tenant route has invalid DPU gateway %q", routes[0].Gateway)
	}
	// A route through FMDS itself cannot identify the tenant's DPU BGP peer.
	if gateway == metadataIP {
		return bgpConfig{}, &diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: "Tenant route points to the metadata service",
			Fields: []diagnostic.Field{
				{Label: "metadata address", Value: metadataIP.String()},
				{Label: "tenant interface", Value: routes[0].Device},
			},
			Hint: "Check that the tenant DHCP route uses the DPU tenant address as its gateway.",
		}
	}
	if routes[0].Device == "" {
		return bgpConfig{}, errors.New("tenant route has no interface")
	}

	asnURL := strings.TrimRight(opts.metadataURL, "/") + "/latest/meta-data/asn"
	asnBytes, err := deps.fetchMetadata(ctx, asnURL)
	if err != nil {
		return bgpConfig{}, fmt.Errorf("read DPU ASN from FMDS: %w", err)
	}
	remoteASNValue, err := strconv.ParseUint(strings.TrimSpace(string(asnBytes)), 10, 32)
	if err != nil || remoteASNValue == 0 {
		return bgpConfig{}, fmt.Errorf("FMDS returned invalid DPU ASN %q", strings.TrimSpace(string(asnBytes)))
	}
	remoteASN := uint32(remoteASNValue)
	if remoteASN == opts.tenantASN {
		return bgpConfig{}, fmt.Errorf("tenant ASN %d must differ from DPU ASN", opts.tenantASN)
	}
	hostname, err := deps.hostname()
	if err != nil {
		return bgpConfig{}, fmt.Errorf("read host name: %w", err)
	}
	if hostname == "" {
		return bgpConfig{}, errors.New("host name is empty")
	}

	return bgpConfig{
		Hostname:  hostname,
		Device:    routes[0].Device,
		HostIP:    hostIP,
		Gateway:   gateway,
		LocalASN:  opts.tenantASN,
		RemoteASN: remoteASN,
	}, nil
}

func render(config bgpConfig) []byte {
	return []byte(fmt.Sprintf(`frr defaults datacenter
hostname %s
log syslog informational
service integrated-vtysh-config
!
router bgp %d
 bgp router-id %s
 no bgp ebgp-requires-policy
 no bgp network import-check
 neighbor %s remote-as %d
 neighbor %s description NICo-DPU-via-%s
 neighbor %s timers 3 9
 !
 address-family ipv4 unicast
  network %s/32
  neighbor %s activate
 exit-address-family
exit
!
`, config.Hostname, config.LocalASN, config.HostIP, config.Gateway,
		config.RemoteASN, config.Gateway, config.Device, config.Gateway,
		config.HostIP, config.Gateway))
}

func commandOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...) // #nosec G204 -- Callers choose the fixed ip command; arguments are passed directly without a shell.
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	var exitError *exec.ExitError
	if errors.As(err, &exitError) && len(exitError.Stderr) != 0 {
		return nil, fmt.Errorf("%s: %s: %w", name, strings.TrimSpace(string(exitError.Stderr)), err)
	}
	return nil, fmt.Errorf("%s: %w", name, err)
}

func httpGet(ctx context.Context, target string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("create metadata request: %w", err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("request metadata: %w", err)
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 4096))
	closeErr := response.Body.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("metadata returned HTTP %s", response.Status)
	}
	return body, nil
}

func frrOwner() (int, int, error) {
	account, err := user.Lookup("frr")
	if err != nil {
		return 0, 0, fmt.Errorf("look up frr user: %w", err)
	}
	group, err := user.LookupGroup("frr")
	if err != nil {
		return 0, 0, fmt.Errorf("look up frr group: %w", err)
	}
	uid, err := strconv.Atoi(account.Uid)
	if err != nil {
		return 0, 0, fmt.Errorf("parse frr user ID: %w", err)
	}
	gid, err := strconv.Atoi(group.Gid)
	if err != nil {
		return 0, 0, fmt.Errorf("parse frr group ID: %w", err)
	}
	return uid, gid, nil
}

func writeAtomic(path string, contents []byte, uid, gid int) (returnErr error) {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	closed := false
	renamed := false
	defer func() {
		if !closed {
			returnErr = errors.Join(returnErr, temporary.Close())
		}
		if !renamed {
			removeErr := os.Remove(temporaryPath)
			if removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				returnErr = errors.Join(returnErr, removeErr)
			}
		}
	}()

	if err := temporary.Chmod(0o640); err != nil {
		return fmt.Errorf("set temporary configuration mode: %w", err)
	}
	if err := temporary.Chown(uid, gid); err != nil {
		return fmt.Errorf("set temporary configuration owner: %w", err)
	}
	if _, err := temporary.Write(contents); err != nil {
		return fmt.Errorf("write temporary configuration: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		return fmt.Errorf("sync temporary configuration: %w", err)
	}
	if err := temporary.Close(); err != nil {
		closed = true
		return fmt.Errorf("close temporary configuration: %w", err)
	}
	closed = true
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace configuration: %w", err)
	}
	renamed = true

	directoryHandle, err := os.Open(directory) // #nosec G304 -- The operator-selected FRR configuration directory is opened only to fsync the atomic replacement.
	if err != nil {
		return fmt.Errorf("open configuration directory: %w", err)
	}
	syncErr := directoryHandle.Sync()
	closeErr := directoryHandle.Close()
	if syncErr != nil || closeErr != nil {
		return errors.Join(syncErr, closeErr)
	}
	return nil
}
