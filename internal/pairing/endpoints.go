package pairing

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
)

type EndpointCandidate struct {
	Endpoint     string `json:"endpoint"`
	Interface    string `json:"interface"`
	Scope        string `json:"scope"`
	DefaultRoute bool   `json:"default_route"`
}

type EndpointDiscoverer interface {
	Discover(int) ([]EndpointCandidate, error)
}

type HostEndpointDiscoverer struct{}

func (HostEndpointDiscoverer) Discover(port int) ([]EndpointCandidate, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("port must be between 1 and 65535")
	}
	defaults := defaultRouteInterfaces()
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("list host interfaces: %w", err)
	}
	var candidates []EndpointCandidate
	for _, networkInterface := range interfaces {
		if networkInterface.Flags&net.FlagUp == 0 || networkInterface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, addressErr := networkInterface.Addrs()
		if addressErr != nil {
			continue
		}
		for _, address := range addresses {
			prefix, parseErr := netip.ParsePrefix(address.String())
			if parseErr != nil || prefix.Addr().IsLoopback() || prefix.Addr().IsUnspecified() {
				continue
			}
			addr := prefix.Addr().Unmap()
			if addr.IsLinkLocalUnicast() && addr.Zone() == "" {
				addr = addr.WithZone(networkInterface.Name)
			}
			candidates = append(candidates, EndpointCandidate{
				Endpoint: netip.AddrPortFrom(addr, uint16(port)).String(), Interface: networkInterface.Name,
				Scope: endpointScope(addr), DefaultRoute: defaults[networkInterface.Name],
			})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].DefaultRoute != candidates[j].DefaultRoute {
			return candidates[i].DefaultRoute
		}
		if scopeRank(candidates[i].Scope) != scopeRank(candidates[j].Scope) {
			return scopeRank(candidates[i].Scope) < scopeRank(candidates[j].Scope)
		}
		return candidates[i].Endpoint < candidates[j].Endpoint
	})
	return candidates, nil
}

func endpointScope(address netip.Addr) string {
	switch {
	case address.IsLinkLocalUnicast():
		return "link-local"
	case address.IsPrivate():
		return "private"
	case address.IsGlobalUnicast():
		return "global"
	default:
		return "other"
	}
}

func scopeRank(scope string) int {
	switch scope {
	case "global":
		return 0
	case "private":
		return 1
	case "link-local":
		return 2
	default:
		return 3
	}
}

func defaultRouteInterfaces() map[string]bool {
	result := map[string]bool{}
	file, err := os.Open("/proc/net/route")
	if err == nil {
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) > 2 && fields[1] == "00000000" && fields[2] != "00000000" {
				result[fields[0]] = true
			}
		}
		_ = file.Close()
	}
	file, err = os.Open("/proc/net/ipv6_route")
	if err == nil {
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) >= 10 && fields[0] == strings.Repeat("0", 32) && fields[1] == "00" {
				result[fields[len(fields)-1]] = true
			}
		}
		_ = file.Close()
	}
	return result
}
