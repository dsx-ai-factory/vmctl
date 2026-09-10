// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestModeledUplinkMTUHeadroom(t *testing.T) {
	for _, command := range []string{"ADD", "CHECK"} {
		for _, ifName := range []string{"p0_if", "p1_if"} {
			for _, tc := range []struct{ name, fields, want string }{
				{"nad", `"mtu":1500`, `"mtu":1550`},
				{"DPF precedence", `"mtu":9000,"args":{"cni":{"mtu":1500,"future":18446744073709551615},"other":true}`, `"mtu":9000,"args":{"cni":{"mtu":1550,"future":18446744073709551615},"other":true}`},
				{"jumbo", `"mtu":9000`, `"mtu":9050`},
				{"maximum", `"mtu":9000,"args":{"cni":{"mtu":9165}}`, `"mtu":9000,"args":{"cni":{"mtu":9215}}`},
				{"zero argument falls back", `"mtu":1500,"args":{"cni":{"mtu":0}}`, `"mtu":1550,"args":{"cni":{"mtu":0}}`},
				{"ignored argument stays ignored", `"mtu":1500,"args":{"cni":{"mtu":528}}`, `"mtu":1550,"args":{"cni":{"mtu":528}}`},
				{"upper argument falls back", `"mtu":1500,"args":{"cni":{"mtu":9216}}`, `"mtu":1550,"args":{"cni":{"mtu":9216}}`},
				{"unspecified", `"mtu":0`, `"mtu":0`},
				{"negative stays invalid", `"mtu":-1`, `"mtu":-1`},
			} {
				t.Run(command+"/"+ifName+"/"+tc.name, func(t *testing.T) {
					const identity = `"type":"ovs","deviceID":"mlx5_core.sf.26",`
					const retained = `,"bridge":"br-sfc","ipam":{"type":"static"},"prevResult":{"interfaces":[{"name":"tenant0"}]},"future":18446744073709551615}`
					input := []byte(`{` + identity + `"interface_type":"dpdk",` + tc.fields + retained)
					want := []byte(`{` + identity + `"interface_type":"system",` + tc.want + retained)
					modeled := func(string) (bool, error) { return true, nil }
					got, err := translate(command, ifName, input, modeled)
					if err != nil {
						t.Fatal(err)
					}
					var actual, expected any
					for _, item := range []struct {
						raw    []byte
						target *any
					}{{got, &actual}, {want, &expected}} {
						decoder := json.NewDecoder(bytes.NewReader(item.raw))
						decoder.UseNumber()
						if err := decoder.Decode(item.target); err != nil {
							t.Fatal(err)
						}
					}
					if !reflect.DeepEqual(actual, expected) {
						t.Fatalf("translation = %s, want %s", got, want)
					}
					for _, again := range [][]byte{input, got} {
						repeated, err := translate(command, ifName, again, modeled)
						if err != nil || !bytes.Equal(repeated, got) {
							t.Fatalf("MTU accumulated on repeat: %s, error %v", repeated, err)
						}
					}
				})
			}
		}
	}
}

func TestMalformedMTURequestsRemainUpstreamErrors(t *testing.T) {
	for _, fields := range []string{`"mtu":"1500"`, `"mtu":1.5`, `"args":[]`, `"args":{"cni":{"mtu":"1500"}}`, `"mtu":18446744073709551615`} {
		input := []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk",` + fields + `}`)
		output, err := translate("ADD", "p0_if", input, func(string) (bool, error) { t.Fatal("probed malformed request"); return false, nil })
		if err != nil || !bytes.Equal(input, output) {
			t.Fatalf("changed malformed request: %s, error %v", output, err)
		}
	}
}

func TestMTUHeadroomDoesNotAffectOtherBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, command, ifName, portType string
		modeled                         bool
	}{
		{"host PF", "ADD", "pf0hpf_if", "dpdk", true},
		{"host VF", "ADD", "pf0vf0_if", "dpdk", true},
		{"tenant", "ADD", "eth0", "dpdk", true},
		{"missing name", "ADD", "", "dpdk", true},
		{"physical uplink", "ADD", "p0_if", "dpdk", false},
		{"already adapted", "ADD", "p0_if", "system", true},
		{"delete", "DEL", "p0_if", "dpdk", true},
		{"version", "VERSION", "p0_if", "dpdk", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"` + tc.portType + `","mtu":9000,"args":{"cni":{"mtu":1500}}}`)
			output, err := translate(tc.command, tc.ifName, input, func(string) (bool, error) { return tc.modeled, nil })
			if err != nil {
				t.Fatal(err)
			}
			var got struct {
				MTU  int
				Args struct{ CNI struct{ MTU int } }
			}
			if err := json.Unmarshal(output, &got); err != nil {
				t.Fatal(err)
			}
			if got.MTU != 9000 || got.Args.CNI.MTU != 1500 {
				t.Fatalf("changed unrelated MTU: %s", output)
			}
		})
	}
}

func TestUplinkHeadroomRejectsUnrepresentableRequestBeforeDelegation(t *testing.T) {
	for _, fields := range []string{`"mtu":9166`, `"mtu":9000,"args":{"cni":{"mtu":9200}}`, `"mtu":9223372036854775807`} {
		input := []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk",` + fields + `}`)
		err := run("ADD", "p0_if", bytes.NewReader(input), io.Discard, io.Discard,
			func(string) (bool, error) { return true, nil },
			func([]byte, io.Writer, io.Writer) error { t.Fatal("delegated unsupported MTU"); return nil })
		var detail *diagnostic.Error
		if !errors.As(err, &detail) || detail.Code != diagnostic.CodeInvalidInput || err.Error() != "Requested modeled uplink MTU exceeds 9165 bytes with 50-byte headroom" {
			t.Fatalf("unexpected MTU diagnostic: %v", err)
		}
		// MTU headroom validation must never block release of a cached allocation.
		if _, err := translate("DEL", "p0_if", input, func(string) (bool, error) { return true, nil }); err != nil {
			t.Fatalf("blocked DEL: %v", err)
		}
	}
}
