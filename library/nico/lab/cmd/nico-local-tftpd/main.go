// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	opReadRequest    = 1
	opData           = 3
	opAcknowledgment = 4
	opError          = 5
	opOptionAck      = 6
	defaultBlockSize = 512
	maxBlockSize     = 1432
	transferRetries  = 5
)

type readRequest struct {
	filename  string
	blockSize int
	options   []string
}

func main() {
	listen := flag.String("listen", ":69", "UDP address on which to serve TFTP")
	root := flag.String("root", "/aarch64", "read-only TFTP root")
	flag.Parse()

	address, err := net.ResolveUDPAddr("udp4", *listen)
	if err != nil {
		log.Fatal(err)
	}
	connection, err := net.ListenUDP("udp4", address)
	if err != nil {
		log.Fatal(err)
	}
	defer connection.Close()
	log.Printf("serving read-only TFTP from %s on %s", *root, connection.LocalAddr())
	log.Fatal(serve(connection, *root))
}

func serve(connection *net.UDPConn, root string) error {
	for {
		packet := make([]byte, 65535)
		count, client, err := connection.ReadFromUDP(packet)
		if err != nil {
			return err
		}
		requestPacket := append([]byte(nil), packet[:count]...)
		go serveRequest(client, requestPacket, root)
	}
}

func serveRequest(client *net.UDPAddr, packet []byte, root string) {
	request, err := parseReadRequest(packet)
	if err != nil {
		return
	}
	path, err := safePath(root, request.filename)
	if err != nil {
		sendError(client, 2, "access denied")
		return
	}
	contents, err := os.ReadFile(path) // #nosec G304 -- safePath proved that the requested file remains beneath the configured TFTP root
	if err != nil {
		sendError(client, 1, "file not found")
		return
	}

	connection, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return
	}
	defer connection.Close()
	if len(request.options) > 0 {
		response := optionAcknowledgment(request, len(contents))
		if err := sendAndAwaitAck(connection, client, response, 0); err != nil {
			return
		}
	}

	block := uint16(1)
	for offset := 0; ; block++ {
		end := min(offset+request.blockSize, len(contents))
		response := make([]byte, 4+end-offset)
		binary.BigEndian.PutUint16(response, opData)
		binary.BigEndian.PutUint16(response[2:], block)
		copy(response[4:], contents[offset:end])
		if err := sendAndAwaitAck(connection, client, response, block); err != nil {
			return
		}
		if end-offset < request.blockSize {
			log.Printf("served %s (%d bytes) to %s", request.filename, len(contents), client)
			return
		}
		offset = end
	}
}

func parseReadRequest(packet []byte) (readRequest, error) {
	if len(packet) < 6 || binary.BigEndian.Uint16(packet) != opReadRequest {
		return readRequest{}, errors.New("not a read request")
	}
	fields := bytes.Split(packet[2:], []byte{0})
	if len(fields) < 3 || len(fields[0]) == 0 || !strings.EqualFold(string(fields[1]), "octet") {
		return readRequest{}, errors.New("invalid read request")
	}
	request := readRequest{filename: string(fields[0]), blockSize: defaultBlockSize}
	for index := 2; index+1 < len(fields) && len(fields[index]) > 0; index += 2 {
		name := strings.ToLower(string(fields[index]))
		value := string(fields[index+1])
		switch name {
		case "blksize":
			size, err := strconv.Atoi(value)
			if err != nil || size < 8 {
				return readRequest{}, errors.New("invalid block size")
			}
			request.blockSize = min(size, maxBlockSize)
			request.options = append(request.options, "blksize")
		case "tsize":
			request.options = append(request.options, "tsize")
		}
	}
	return request, nil
}

func safePath(root, filename string) (string, error) {
	clean := filepath.Clean(strings.ReplaceAll(filename, "\\", "/"))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("unsafe path")
	}
	path := filepath.Join(root, clean)
	relative, err := filepath.Rel(root, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, "../") {
		return "", errors.New("unsafe path")
	}
	return path, nil
}

func optionAcknowledgment(request readRequest, size int) []byte {
	response := []byte{0, opOptionAck}
	for _, option := range request.options {
		value := strconv.Itoa(size)
		if option == "blksize" {
			value = strconv.Itoa(request.blockSize)
		}
		response = append(response, option...)
		response = append(response, 0)
		response = append(response, value...)
		response = append(response, 0)
	}
	return response
}

func sendAndAwaitAck(connection *net.UDPConn, client *net.UDPAddr, packet []byte, block uint16) error {
	ack := make([]byte, 64)
	for attempt := 0; attempt < transferRetries; attempt++ {
		if _, err := connection.WriteToUDP(packet, client); err != nil {
			return err
		}
		if err := connection.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			return err
		}
		for {
			count, source, err := connection.ReadFromUDP(ack)
			if err != nil {
				break
			}
			if source.IP.Equal(client.IP) && source.Port == client.Port && count >= 4 &&
				binary.BigEndian.Uint16(ack) == opAcknowledgment && binary.BigEndian.Uint16(ack[2:]) == block {
				return nil
			}
		}
	}
	return errors.New("TFTP acknowledgment timed out")
}

func sendError(client *net.UDPAddr, code uint16, message string) {
	connection, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return
	}
	defer connection.Close()
	packet := make([]byte, 4, 5+len(message))
	binary.BigEndian.PutUint16(packet, opError)
	binary.BigEndian.PutUint16(packet[2:], code)
	packet = append(packet, message...)
	packet = append(packet, 0)
	_, _ = connection.WriteToUDP(packet, client)
}

func (request readRequest) String() string {
	return fmt.Sprintf("%s (%d-byte blocks)", request.filename, request.blockSize)
}
