// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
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
	adminClients = macSet("02:00:00:01:00:02", "02:00:00:02:00:02", "02:00:00:03:00:02")
	blankDPUs    = macSet("02:00:00:01:00:03", "02:00:00:02:00:03", "02:00:00:03:00:03")
)

type relayConfig struct {
	interfaces []string
	adminLink  [4]byte
	oobLink    [4]byte
	server     *net.UDPAddr
	adminPXE   [4]byte
	oobPXE     [4]byte
	adminTFTP  []byte
	oobTFTP    []byte
	oobBootURL []byte
	hostClass  []byte
	hostArch   []byte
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
	state := relayState{serverIDs: map[[4]byte][]byte{}, metadata: map[string]map[byte][]byte{}}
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
	hostClass := ""
	hostArchitecture := []byte(nil)
	switch hostArch {
	case "x86_64":
		hostClass = "HTTPClient:Arch:00016:UNDI:003000"
		hostArchitecture = []byte{0, 16}
	case "aarch64":
		hostClass = "HTTPClient:Arch:00019:UNDI:003000"
		hostArchitecture = []byte{0, 19}
	default:
		return relayConfig{}, fmt.Errorf("unsupported NICo-local host architecture: %s", hostArch)
	}
	serverName := valueOrDefault(lookup("NICO_LOCAL_DHCP_SERVER"), "nico-dhcp.nico-system.svc.cluster.local.:67")
	server, err := net.ResolveUDPAddr("udp4", serverName)
	if err != nil {
		return relayConfig{}, fmt.Errorf("resolve NICo DHCP server: %w", err)
	}
	return relayConfig{interfaces: interfaces, adminLink: adminLink, oobLink: oobLink, server: server,
		adminPXE: adminPXE, oobPXE: oobPXE, adminTFTP: []byte(adminPXEString(adminPXE)),
		oobTFTP: []byte(adminPXEString(oobPXE)), oobBootURL: []byte(bootURL),
		hostClass: []byte(hostClass), hostArch: hostArchitecture}, nil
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
		var synthesized bool
		message, synthesized = synthesizeIdentity(message, mac, cfg)
		if message == nil {
			return nil, nil
		}
		if synthesized {
			log.Printf("added OVMF UEFI HTTP identity for %s", net.HardwareAddr(mac))
		}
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

func synthesizeIdentity(message, mac []byte, cfg relayConfig) ([]byte, bool) {
	requestList := optionValue(message, 55)
	if !adminClients[string(mac)] || optionValue(message, 12) != nil || optionValue(message, 60) != nil || optionValue(message, 93) != nil || requestList == nil || !containsByte(requestList, 17) {
		return message, false
	}
	message = appendOption(message, 60, cfg.hostClass)
	if message == nil {
		return nil, false
	}
	message = appendOption(message, 93, cfg.hostArch)
	return message, message != nil
}

func addBootstrap(message, mac, class, architecture []byte, cfg relayConfig) ([]byte, []byte) {
	typeValue := optionValue(message, 53)
	if !(bytesEqual(typeValue, []byte{2}) || bytesEqual(typeValue, []byte{5})) || optionValue(message, 67) != nil {
		return message, nil
	}
	var boot, serverName []byte
	var server [4]byte
	tftp := false
	if adminClients[string(mac)] {
		if !strings.HasPrefix(string(class), "PXEClient") {
			return message, nil
		}
		arm := bytesEqual(architecture, []byte{0, 11}) || bytesEqual(architecture, []byte{0, 19}) || strings.Contains(string(class), "Arch:00011") || strings.Contains(string(class), "Arch:00019")
		boot = []byte("x86_64/ipxe.efi")
		if arm {
			boot = []byte("aarch64/ipxe.efi")
		}
		server, serverName, tftp = cfg.adminPXE, cfg.adminTFTP, true
	} else if blankDPUs[string(mac)] {
		if strings.HasPrefix(string(class), "HTTPClient") {
			boot = cfg.oobBootURL
		} else {
			boot, server, serverName, tftp = []byte("aarch64/qcow-imager.efi"), cfg.oobPXE, cfg.oobTFTP, true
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
func containsByte(value []byte, wanted byte) bool {
	for _, item := range value {
		if item == wanted {
			return true
		}
	}
	return false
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
func valueOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}
