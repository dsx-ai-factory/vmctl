// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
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

type relayConfig struct {
	adminLink    [4]byte
	adminDNS     [4]byte
	oobLink      [4]byte
	server       *net.UDPAddr
	adminPXE     [4]byte
	oobPXE       [4]byte
	hostBootFile []byte
	hostLeases   map[string][4]byte
}

type receivedPacket struct {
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
	cfg, err := configFromEnvironment(os.Getenv, interfaceIPv4)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	// Network attachment and IP forwarding are owned by the pod manifest.
	connections := map[string]*net.UDPConn{}
	defer closeConnections(connections)
	for _, name := range []string{"eth0", "admin", "oob"} {
		connection, err := listenUDP(ctx, name)
		if err != nil {
			return fmt.Errorf("listen on DHCP interface %s: %w", name, err)
		}
		connections[name] = connection
	}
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
			case packets <- receivedPacket{interfaceName: name, data: buffer[:n], err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}
	for name, connection := range connections {
		go readPackets(connection, name)
	}
	state := relayState{metadata: map[string]bootMetadata{}}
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
				if _, err := connections[target].WriteToUDP(response, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}); err != nil {
					return fmt.Errorf("broadcast DHCP reply on %s: %w", target, err)
				}
				continue
			}
			localReply, err := localHostReply(cfg, packet.interfaceName, packet.data)
			if err != nil {
				return err
			}
			if localReply != nil {
				if _, err := connections[packet.interfaceName].WriteToUDP(localReply, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}); err != nil {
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
			if _, err := connections["eth0"].WriteToUDP(request, cfg.server); err != nil {
				return fmt.Errorf("forward DHCP request to NICo: %w", err)
			}
		}
	}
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
		return nil, errors.Join(errors.New("UDP listener has an unexpected type"), packet.Close())
	}
	return connection, nil
}

func configFromEnvironment(lookup func(string) string, address func(string) ([4]byte, error)) (relayConfig, error) {
	required := func(name string) (string, error) {
		value := strings.TrimSpace(lookup(name))
		if value == "" {
			return "", fmt.Errorf("%s is required", name)
		}
		return value, nil
	}
	adminLink, err := address("admin")
	if err != nil {
		return relayConfig{}, fmt.Errorf("read admin relay address: %w", err)
	}
	adminDNS, err := requiredIPv4(required, "NICO_SITE_UNBOUND_VIP")
	if err != nil {
		return relayConfig{}, err
	}
	oobLink, err := address("oob")
	if err != nil {
		return relayConfig{}, fmt.Errorf("read OOB relay address: %w", err)
	}
	adminPXE, err := requiredIPv4(required, "NICO_LOCAL_PXE_ADMIN_TFTP_IP")
	if err != nil {
		return relayConfig{}, err
	}
	oobPXE, err := requiredIPv4(required, "NICO_LOCAL_PXE_BMC_TFTP_IP")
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
	serverName := valueOrDefault(lookup("NICO_LOCAL_DHCP_SERVER"), "nico-dhcp.nico-system.svc.cluster.local.:67")
	server, err := net.ResolveUDPAddr("udp4", serverName)
	if err != nil {
		return relayConfig{}, fmt.Errorf("resolve NICo DHCP server: %w", err)
	}
	return relayConfig{adminLink: adminLink, adminDNS: adminDNS, oobLink: oobLink, server: server,
		adminPXE: adminPXE, oobPXE: oobPXE,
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
		if err != nil {
			return [4]byte{}, fmt.Errorf("parse address on %s: %w", name, err)
		}
		if prefix.Addr().Is4() {
			return prefix.Addr().As4(), nil
		}
	}
	return [4]byte{}, fmt.Errorf("interface %s has no IPv4 address", name)
}

type relayState struct {
	serverID []byte
	metadata map[string]bootMetadata
}

type bootMetadata struct {
	class, architecture []byte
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
	_, isAdmin := cfg.hostLeases[string(mac)]
	if (source == "admin") != isAdmin {
		return nil, nil
	}
	link := cfg.oobLink
	if isAdmin {
		link = cfg.adminLink
	}
	messageType := optionValue(message, 53)
	metadata := s.metadata[string(mac)]
	if bytes.Equal(messageType, []byte{1}) {
		s.metadata[string(mac)] = bootMetadata{
			class:        bytes.Clone(optionValue(message, 60)),
			architecture: bytes.Clone(optionValue(message, 93)),
		}
	} else if bytes.Equal(messageType, []byte{3}) && metadata.class != nil && metadata.architecture != nil {
		for _, code := range []byte{5, 60, 93} {
			message = removeOption(message, code)
		}
		message = appendOption(message, 60, metadata.class)
		message = appendOption(message, 93, metadata.architecture)
		if message == nil {
			return nil, nil
		}
	}
	copy(message[24:28], relay[:])
	if !isAdmin && s.serverID != nil {
		replaceOption(message, 54, s.serverID)
	}
	message = addLinkSelection(message, link)
	return message, nil
}

func (s *relayState) reply(cfg relayConfig, relay [4]byte, packet []byte) (string, []byte, error) {
	if len(packet) < 240 || packet[0] != 2 || !bytes.Equal(packet[24:28], relay[:]) {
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
	if _, isHost := cfg.hostLeases[string(mac)]; isHost {
		return "", nil, nil
	}
	if serverID := optionValue(message, 54); serverID != nil {
		s.serverID = bytes.Clone(serverID)
		replaceOption(message, 54, cfg.oobLink[:])
	}
	message = removeOption(message, 82)
	clear(message[24:28])
	metadata := s.metadata[string(mac)]
	message, boot := addARMPXETransport(message, metadata, cfg.oobPXE)
	if message == nil {
		return "", nil, nil
	}
	if boot != nil {
		log.Printf("provided NICo iPXE transport for %s: %s", net.HardwareAddr(mac), boot)
	}
	return "oob", message, nil
}

// localHostReply owns only the deterministic lab boot-network lease for the
// configured host firmware NICs. NICo intentionally rejects direct DHCP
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
	case bytes.Equal(value, []byte{1}):
		responseType = 2
	case bytes.Equal(value, []byte{3}):
		if serverID := optionValue(request, 54); serverID != nil && !bytes.Equal(serverID, cfg.adminLink[:]) {
			return nil, nil
		}
		if requested := optionValue(request, 50); requested != nil && !bytes.Equal(requested, lease[:]) {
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
		{code: 66, value: []byte(netip.AddrFrom4(cfg.adminPXE).String())},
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

// NICo's HTTP boot path supplies its own NBP. The modeled ARM UEFI PXE path
// needs the TFTP copy of that same, unchanged NICo iPXE binary when no filename
// is supplied upstream. Its embedded script calls NICo's boot API; this adapter
// never selects an OS, installer, or local disk, and never overrides NICo's
// existing boot information. Class and architecture, not a MAC inventory, scope
// this transport adaptation to ARM PXE clients.
func addARMPXETransport(message []byte, client bootMetadata, server [4]byte) ([]byte, []byte) {
	typeValue := optionValue(message, 53)
	if !(bytes.Equal(typeValue, []byte{2}) || bytes.Equal(typeValue, []byte{5})) || optionValue(message, 67) != nil {
		return message, nil
	}
	if !allZero(message[108:236]) || optionValue(message, 52) != nil {
		return message, nil // Preserve the BOOTP filename or overloaded option fields too.
	}
	if !bytes.HasPrefix(client.class, []byte("PXEClient:")) || !bytes.Equal(client.architecture, []byte{0, 11}) {
		return message, nil
	}
	boot := []byte("aarch64/ipxe.efi")
	message = removeOption(removeOption(message, 43), 60)
	copy(message[20:24], server[:])
	if optionValue(message, 66) == nil {
		message = appendOption(message, 66, []byte(netip.AddrFrom4(server).String()))
		if message == nil {
			return nil, nil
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
	result = append(result, code, byte(len(value))) // #nosec G115 -- The guard above limits the option value to 255 bytes before encoding its one-byte length.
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
