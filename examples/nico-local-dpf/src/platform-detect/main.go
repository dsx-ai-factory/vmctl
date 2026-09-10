// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// platform-detect identifies the modeled DPU to native HBN hardware consumers.
// The native detector gives BlueField DMI board identity precedence over QEMU,
// incorrectly enabling physical ACL synchronization in this virtual lab.
package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		log.Printf("platform-detect: %v", err)
		os.Exit(1)
	}
}

func run(args []string, output io.Writer) error {
	if len(args) != 0 {
		return errors.New("usage: platform-detect (no arguments)")
	}
	if _, err := fmt.Fprint(output, "qemu,bluefield"); err != nil {
		return fmt.Errorf("write virtual BlueField platform: %w", err)
	}
	return nil
}
