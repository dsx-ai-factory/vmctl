// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestDELMissingRepresentorDoesNotBlockCleanup(t *testing.T) {
	input := `{"type":"ovs","deviceID":"mlx5_core.sf.35","interface_type":"dpdk","args":{"cni":{"mtu":1500}},"future":18446744073709551615}`
	for _, upstreamErr := range []error{nil, errors.New("native endpoint cleanup failed")} {
		probed, called := false, false
		err := run("DEL", "p1_if", strings.NewReader(input), io.Discard, io.Discard,
			func(string) (bool, error) {
				probed = true
				return false, errors.New("representor already disappeared")
			},
			func(got []byte, _, _ io.Writer) error {
				called = true
				if string(got) != input {
					t.Fatalf("DEL changed the original request: %s", got)
				}
				return upstreamErr
			})
		if probed || !called || !errors.Is(err, upstreamErr) {
			t.Errorf("DEL probed=%t delegated=%t error=%v; want no probe, delegation, and %v", probed, called, err, upstreamErr)
		}
	}
}
