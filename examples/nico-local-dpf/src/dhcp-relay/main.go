// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	adminClients       = macSet("02:00:00:01:00:02", "02:00:00:02:00:02", "02:00:00:03:00:02")
	blankDPUs          = macSet("02:00:00:01:00:03", "02:00:00:02:00:03", "02:00:00:03:00:03")
	ipv4ForwardingPath = "/proc/sys/net/ipv4/ip_forward"
)

type relayConfig struct {
	interfaces   []string
	adminLink    [4]byte
	adminDNS     [4]byte
	oobLink      [4]byte
	server       *net.UDPAddr
	adminPXE     [4]byte
	oobPXE       [4]byte
	adminTFTP    []byte
	oobTFTP      []byte
	oobBootURL   []byte
	hostBootFile []byte
	hostLeases   map[string][4]byte
}

type receivedPacket struct {
	connection    *net.UDPConn
	interfaceName string
	data          []byte
	err           error
}

func main() {
	if err := run(); err != nil {
		log.Printf("nico-local-dhcp-relay: %v", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := configFromEnvironment(os.Getenv)
	if err != nil {
		return err
	}
	if err := enableIPv4Forwarding(ipv4ForwardingPath); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	upstream, err := listenUDP(ctx, "eth0")
	if err != nil {
		return fmt.Errorf("listen for NICo DHCP replies: %w", err)
	}
	defer upstream.Close()
	clients := make(map[string]*net.UDPConn, len(cfg.interfaces))
	for _, name := range cfg.interfaces {
		connection, err := listenUDP(ctx, name)
		if err != nil {
			closeConnections(clients)
			return fmt.Errorf("listen on client interface %s: %w", name, err)
		}
		clients[name] = connection
	}
	defer closeConnections(clients)
	eth0, err := interfaceIPv4("eth0")
	if err != nil {
		return err
	}
	packets := make(chan receivedPacket)
	readPackets := func(connection *net.UDPConn, name string) {
		for {
			buffer := make([]byte, 65535)
			n, _, err := connection.ReadFromUDP(buffer)
			select {
			case packets <- receivedPacket{connection: connection, interfaceName: name, data: buffer[:n], err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}
	go readPackets(upstream, "eth0")
	for name, connection := range clients {
		go readPackets(connection, name)
	}
	state := relayState{
		serverIDs: map[[4]byte][]byte{},
		metadata:  map[string]map[byte][]byte{},
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case packet := <-packets:
			if packet.err != nil {
				if ctx.Err() != nil || errors.Is(packet.err, net.ErrClosed) {
					return nil
				}
				return fmt.Errorf("read DHCP packet on %s: %w", packet.interfaceName, packet.err)
			}
			if packet.interfaceName == "eth0" {
				target, response, err := state.reply(cfg, eth0, packet.data)
				if err != nil {
					return err
				}
				if response == nil {
					continue
				}
				if _, err := clients[target].WriteToUDP(response, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}); err != nil {
					return fmt.Errorf("broadcast DHCP reply on %s: %w", target, err)
				}
				continue
			}
			localReply, err := localHostReply(cfg, packet.interfaceName, packet.data)
			if err != nil {
				return err
			}
			if localReply != nil {
				if _, err := packet.connection.WriteToUDP(localReply, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}); err != nil {
					return fmt.Errorf("broadcast lab-local host DHCP reply on %s: %w", packet.interfaceName, err)
				}
				mac, _ := clientMAC(packet.data)
				client := hostDHCPClient(packet.data)
				log.Printf("served lab-local host DHCP client=%s mac=%s lease=%s boot=%s",
					client, net.HardwareAddr(mac), net.IP(localReply[16:20]), cfg.hostBootFile)
				// Mirror native-firmware observations to NICo so its ordinary
				// discovery lifecycle remains intact, but never use the NICo
				// DHCP reply as the owner of this lab-local lease. Chainloaded
				// iPXE is already identified by the assigned address when it
				// calls the boot API and must not retrigger DHCP discovery.
				if client == "ipxe" {
					continue
				}
			}
			request, err := state.request(cfg, eth0, packet.interfaceName, packet.data)
			if err != nil {
				return err
			}
			if request == nil {
				continue
			}
			if _, err := upstream.WriteToUDP(request, cfg.server); err != nil {
				return fmt.Errorf("forward DHCP request to NICo: %w", err)
			}
		}
	}
}

func enableIPv4Forwarding(path string) error {
	current, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read IPv4 forwarding state: %w", err)
	}
	if strings.TrimSpace(string(current)) == "1" {
		return nil
	}
	if err := os.WriteFile(path, []byte("1\n"), 0o644); err != nil {
		return fmt.Errorf("enable IPv4 forwarding between admin and OOB: %w", err)
	}
	return nil
}

func closeConnections(connections map[string]*net.UDPConn) {
	for _, connection := range connections {
		if err := connection.Close(); err != nil {
			log.Printf("warning: close DHCP listener: %v", err)
		}
	}
}

func listenUDP(ctx context.Context, interfaceName string) (*net.UDPConn, error) {
	listener := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var controlErr error
		if err := raw.Control(func(fd uintptr) {
			controlErr = errors.Join(
				unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1),
				unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_BROADCAST, 1),
				unix.SetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE, interfaceName),
			)
		}); err != nil {
			return err
		}
		return controlErr
	}}
	packet, err := listener.ListenPacket(ctx, "udp4", ":67")
	if err != nil {
		return nil, err
	}
	connection, ok := packet.(*net.UDPConn)
	if !ok {
		packet.Close()
		return nil, errors.New("UDP listener has an unexpected type")
	}
	return connection, nil
}

func configFromEnvironment(lookup func(string) string) (relayConfig, error) {
	required := func(name string) (string, error) {
		value := strings.TrimSpace(lookup(name))
		if value == "" {
			return "", fmt.Errorf("%s is required", name)
		}
		return value, nil
	}
	interfacesText, err := required("NICO_LOCAL_RELAY_CLIENT_INTERFACES")
	if err != nil {
		return relayConfig{}, err
	}
	var interfaces []string
	seen := map[string]bool{}
	for _, name := range strings.Split(interfacesText, ",") {
		name = strings.TrimSpace(name)
		if name != "admin" && name != "oob" {
			return relayConfig{}, fmt.Errorf("unsupported client interface %q", name)
		}
		if seen[name] {
			return relayConfig{}, fmt.Errorf("client interface %q is duplicated", name)
		}
		seen[name] = true
		interfaces = append(interfaces, name)
	}
	if len(interfaces) != 2 || !seen["admin"] || !seen["oob"] {
		return relayConfig{}, errors.New("DPF relay requires separate admin and oob client interfaces")
	}
	adminLink, err := requiredIPv4(required, "NICO_LOCAL_RELAY_ADMIN_IP")
	if err != nil {
		return relayConfig{}, err
	}
	adminDNS, err := requiredIPv4(required, "NICO_SITE_UNBOUND_VIP")
	if err != nil {
		return relayConfig{}, err
	}
	oobLink, err := requiredIPv4(required, "NICO_LOCAL_RELAY_BMC_IP")
	if err != nil {
		return relayConfig{}, err
	}
	adminPXE, err := requiredIPv4(required, "NICO_LOCAL_PXE_ADMIN_TFTP_IP")
	if err != nil {
		return relayConfig{}, err
	}
	oobPXE, err := requiredIPv4(required, "NICO_LOCAL_PXE_BMC_TFTP_IP")
	if err != nil {
		return relayConfig{}, err
	}
	bootURL, err := required("NICO_LOCAL_PXE_BMC_BOOT_URL")
	if err != nil {
		return relayConfig{}, err
	}
	hostArch, err := required("NICO_LOCAL_HOST_ARCH")
	if err != nil {
		return relayConfig{}, err
	}
	hostBootFile := ""
	switch hostArch {
	case "x86_64":
		hostBootFile = "x86_64/ipxe.efi"
	case "aarch64":
		hostBootFile = "aarch64/ipxe.efi"
	default:
		return relayConfig{}, fmt.Errorf("unsupported NICo-local host architecture: %s", hostArch)
	}
	hostLeases, err := parseMACAddressMap(lookup("NICO_LOCAL_HOST_LEASES"))
	if err != nil {
		return relayConfig{}, fmt.Errorf("parse NICO_LOCAL_HOST_LEASES: %w", err)
	}
	if len(hostLeases) != len(adminClients) {
		return relayConfig{}, errors.New("NICO_LOCAL_HOST_LEASES must contain exactly the three modeled host MACs")
	}
	for client := range adminClients {
		if _, ok := hostLeases[client]; !ok {
			return relayConfig{}, errors.New("NICO_LOCAL_HOST_LEASES must contain exactly the three modeled host MACs")
		}
	}
	serverName := valueOrDefault(lookup("NICO_LOCAL_DHCP_SERVER"), "nico-dhcp.nico-system.svc.cluster.local.:67")
	server, err := net.ResolveUDPAddr("udp4", serverName)
	if err != nil {
		return relayConfig{}, fmt.Errorf("resolve NICo DHCP server: %w", err)
	}
	return relayConfig{interfaces: interfaces, adminLink: adminLink, adminDNS: adminDNS, oobLink: oobLink, server: server,
		adminPXE: adminPXE, oobPXE: oobPXE, adminTFTP: []byte(adminPXEString(adminPXE)),
		oobTFTP: []byte(adminPXEString(oobPXE)), oobBootURL: []byte(bootURL),
		hostBootFile: []byte(hostBootFile), hostLeases: hostLeases}, nil
}

func requiredIPv4(required func(string) (string, error), name string) ([4]byte, error) {
	text, err := required(name)
	if err != nil {
		return [4]byte{}, err
	}
	address, err := netip.ParseAddr(text)
	if err != nil || !address.Is4() {
		return [4]byte{}, fmt.Errorf("%s must be an IPv4 address", name)
	}
	return address.As4(), nil
}

func adminPXEString(address [4]byte) string { return netip.AddrFrom4(address).String() }

func interfaceIPv4(name string) ([4]byte, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return [4]byte{}, fmt.Errorf("find interface %s: %w", name, err)
	}
	addresses, err := iface.Addrs()
	if err != nil {
		return [4]byte{}, fmt.Errorf("list addresses on %s: %w", name, err)
	}
	for _, item := range addresses {
		prefix, err := netip.ParsePrefix(item.String())
		if err == nil && prefix.Addr().Is4() {
			return prefix.Addr().As4(), nil
		}
	}
	return [4]byte{}, fmt.Errorf("interface %s has no IPv4 address", name)
}

type relayState struct {
	serverIDs map[[4]byte][]byte
	metadata  map[string]map[byte][]byte
}

func (s *relayState) request(cfg relayConfig, relay [4]byte, source string, packet []byte) ([]byte, error) {
	if len(packet) < 240 || packet[0] != 1 || !allZero(packet[24:28]) {
		return nil, nil
	}
	if packet[3] >= 16 {
		return nil, nil
	}
	message := append([]byte(nil), packet...)
	message[3]++
	mac, ok := clientMAC(message)
	if !ok {
		return nil, nil
	}
	isAdmin := adminClients[string(mac)]
	if (source == "admin") != isAdmin {
		return nil, nil
	}
	link := cfg.oobLink
	if isAdmin {
		link = cfg.adminLink
	}
	messageType := optionValue(message, 53)
	metadata := s.metadata[string(mac)]
	if metadata == nil {
		metadata = map[byte][]byte{}
		s.metadata[string(mac)] = metadata
	}
	if bytesEqual(messageType, []byte{1}) {
		delete(metadata, 60)
		delete(metadata, 93)
		for _, code := range []byte{60, 93} {
			if value := optionValue(message, code); value != nil {
				metadata[code] = append([]byte(nil), value...)
			}
		}
	} else if bytesEqual(messageType, []byte{3}) && metadata[60] != nil && metadata[93] != nil {
		for _, code := range []byte{5, 60, 93} {
			message = removeOption(message, code)
		}
		for _, code := range []byte{60, 93} {
			message = appendOption(message, code, metadata[code])
			if message == nil {
				return nil, nil
			}
		}
	}
	copy(message[24:28], relay[:])
	if serverID := s.serverIDs[link]; serverID != nil {
		replaceOption(message, 54, serverID)
	}
	message = addLinkSelection(message, link)
	return message, nil
}

func (s *relayState) reply(cfg relayConfig, relay [4]byte, packet []byte) (string, []byte, error) {
	if len(packet) < 240 || packet[0] != 2 || !bytesEqual(packet[24:28], relay[:]) {
		return "", nil, nil
	}
	message := append([]byte(nil), packet...)
	mac, ok := clientMAC(message)
	if !ok {
		return "", nil, nil
	}
	// Host boot-network replies are owned by localHostReply. Native firmware
	// requests are still mirrored upstream as lifecycle observations, so drop
	// the corresponding NICo/Kea response instead of racing two DHCP servers.
	if adminClients[string(mac)] {
		return "", nil, nil
	}
	isAdmin := adminClients[string(mac)]
	link := cfg.oobLink
	target := "oob"
	if isAdmin {
		link = cfg.adminLink
		target = "admin"
	}
	if serverID := optionValue(message, 54); serverID != nil {
		s.serverIDs[link] = append([]byte(nil), serverID...)
		replaceOption(message, 54, link[:])
	}
	message = removeOption(message, 82)
	clear(message[24:28])
	metadata := s.metadata[string(mac)]
	message, boot := addBootstrap(message, mac, metadata[60], metadata[93], cfg)
	if message == nil {
		return "", nil, nil
	}
	if boot != nil {
		log.Printf("added firmware bootstrap for %s: %s", net.HardwareAddr(mac), boot)
	}
	return target, message, nil
}

// localHostReply owns only the deterministic lab boot-network lease for the
// three modeled host firmware NICs. NICo intentionally rejects direct DHCP
// from an assigned DPU-backed host because production serves that lease through
// the DPU. The lab cannot put its pre-OS firmware behind the virtual DPU, so it
// supplies the equivalent fixed address here and still delegates every boot
// decision to the exact NICo iPXE NBP and its /api/v0/pxe/boot request.
func localHostReply(cfg relayConfig, source string, request []byte) ([]byte, error) {
	if source != "admin" {
		return nil, nil
	}
	if len(request) < 240 {
		return nil, errors.New("lab-local host DHCP request is truncated")
	}
	if request[0] != 1 || !allZero(request[24:28]) {
		return nil, nil
	}
	mac, ok := clientMAC(request)
	if !ok {
		return nil, errors.New("lab-local host DHCP request has an invalid client MAC")
	}
	lease, ok := cfg.hostLeases[string(mac)]
	if !ok {
		return nil, nil
	}
	var responseType byte
	switch value := optionValue(request, 53); {
	case bytesEqual(value, []byte{1}):
		responseType = 2
	case bytesEqual(value, []byte{3}):
		if serverID := optionValue(request, 54); serverID != nil && !bytesEqual(serverID, cfg.adminLink[:]) {
			return nil, nil
		}
		if requested := optionValue(request, 50); requested != nil && !bytesEqual(requested, lease[:]) {
			return nil, nil
		}
		responseType = 5
	default:
		return nil, nil
	}
	response := make([]byte, 241)
	copy(response[:240], request[:240])
	response[0] = 2
	response[3] = 0
	clear(response[12:28])
	copy(response[16:20], lease[:])
	copy(response[20:24], cfg.adminPXE[:])
	copy(response[236:240], []byte{99, 130, 83, 99})
	response[240] = 255
	leaseTime := make([]byte, 4)
	binary.BigEndian.PutUint32(leaseTime, 3600)
	for _, option := range []struct {
		code  byte
		value []byte
	}{
		{code: 53, value: []byte{responseType}},
		{code: 1, value: []byte{255, 255, 255, 0}},
		{code: 3, value: cfg.adminLink[:]},
		// Scout resolves its root filesystem URL after the same boot-network
		// lease is acquired. Use the site's real recursive resolver.
		{code: 6, value: cfg.adminDNS[:]},
		{code: 51, value: leaseTime},
		{code: 54, value: cfg.adminLink[:]},
		{code: 66, value: cfg.adminTFTP},
		{code: 67, value: cfg.hostBootFile},
	} {
		response = appendOption(response, option.code, option.value)
		if response == nil {
			return nil, fmt.Errorf("append DHCP option %d to lab-local host reply", option.code)
		}
	}
	return response, nil
}

func hostDHCPClient(request []byte) string {
	if optionValue(request, 175) != nil {
		return "ipxe"
	}
	return "firmware"
}

func addBootstrap(message, mac, class, architecture []byte, cfg relayConfig) ([]byte, []byte) {
	typeValue := optionValue(message, 53)
	if !(bytesEqual(typeValue, []byte{2}) || bytesEqual(typeValue, []byte{5})) || optionValue(message, 67) != nil {
		return message, nil
	}
	var boot, serverName []byte
	var server [4]byte
	tftp := false
	if blankDPUs[string(mac)] {
		if strings.HasPrefix(string(class), "HTTPClient") {
			boot = cfg.oobBootURL
		} else {
			boot, server, serverName, tftp = []byte("aarch64/dpu-qcow-imager.efi"), cfg.oobPXE, cfg.oobTFTP, true
		}
	} else {
		return message, nil
	}
	if tftp {
		message = removeOption(removeOption(message, 43), 60)
		copy(message[20:24], server[:])
		if optionValue(message, 66) == nil {
			message = appendOption(message, 66, serverName)
			if message == nil {
				return nil, nil
			}
		}
	}
	message = appendOption(message, 67, boot)
	if message == nil {
		return nil, nil
	}
	return message, boot
}

func clientMAC(message []byte) ([]byte, bool) {
	length := int(message[2])
	if length <= 0 || length > 16 || 28+length > len(message) {
		return nil, false
	}
	return message[28 : 28+length], true
}

func optionEnd(message []byte) int {
	for offset := 240; offset < len(message); {
		code := message[offset]
		if code == 0 {
			offset++
			continue
		}
		if code == 255 {
			return offset
		}
		if offset+1 >= len(message) {
			return -1
		}
		offset += 2 + int(message[offset+1])
	}
	return -1
}

func optionBounds(message []byte, wanted byte) (int, int, bool) {
	for offset := 240; offset < len(message); {
		code := message[offset]
		if code == 0 {
			offset++
			continue
		}
		if code == 255 || offset+1 >= len(message) {
			return 0, 0, false
		}
		start := offset + 2
		end := start + int(message[offset+1])
		if end > len(message) {
			return 0, 0, false
		}
		if code == wanted {
			return start, end, true
		}
		offset = end
	}
	return 0, 0, false
}

func optionValue(message []byte, code byte) []byte {
	start, end, ok := optionBounds(message, code)
	if !ok {
		return nil
	}
	return message[start:end]
}
func replaceOption(message []byte, code byte, value []byte) bool {
	start, end, ok := optionBounds(message, code)
	if !ok || end-start != len(value) {
		return false
	}
	copy(message[start:end], value)
	return true
}
func removeOption(message []byte, code byte) []byte {
	start, end, ok := optionBounds(message, code)
	if !ok {
		return message
	}
	return append(message[:start-2], message[end:]...)
}
func appendOption(message []byte, code byte, value []byte) []byte {
	if len(value) > 255 {
		return nil
	}
	end := optionEnd(message)
	if end < 0 {
		return nil
	}
	result := make([]byte, 0, len(message)+len(value)+2)
	result = append(result, message[:end]...)
	result = append(result, code, byte(len(value)))
	result = append(result, value...)
	result = append(result, message[end:]...)
	return result
}
func addLinkSelection(message []byte, link [4]byte) []byte {
	return appendOption(message, 82, append([]byte{5, 4}, link[:]...))
}
func allZero(value []byte) bool {
	for _, item := range value {
		if item != 0 {
			return false
		}
	}
	return true
}
func bytesEqual(left, right []byte) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
func macSet(values ...string) map[string]bool {
	result := map[string]bool{}
	for _, value := range values {
		mac, err := net.ParseMAC(value)
		if err != nil {
			panic(err)
		}
		result[string(mac)] = true
	}
	return result
}
func parseMACAddressMap(value string) (map[string][4]byte, error) {
	result := map[string][4]byte{}
	addresses := map[[4]byte]bool{}
	for _, mapping := range strings.Split(value, ",") {
		macText, addressText, ok := strings.Cut(strings.TrimSpace(mapping), "=")
		if !ok {
			return nil, fmt.Errorf("invalid mapping %q; expected MAC=IPv4", mapping)
		}
		mac, err := net.ParseMAC(macText)
		if err != nil {
			return nil, fmt.Errorf("invalid MAC %q: %w", macText, err)
		}
		address, err := netip.ParseAddr(addressText)
		if err != nil || !address.Is4() {
			return nil, fmt.Errorf("invalid IPv4 address %q", addressText)
		}
		address4 := address.As4()
		if _, exists := result[string(mac)]; exists {
			return nil, fmt.Errorf("duplicate MAC %s", mac)
		}
		if addresses[address4] {
			return nil, fmt.Errorf("duplicate IPv4 address %s", address)
		}
		result[string(mac)] = address4
		addresses[address4] = true
	}
	return result, nil
}
func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
