// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func TestStackNICCapacityValidation(t *testing.T) {
	for _, version := range []string{"0.1", "0.2", "0.3", "0.4", "0.5", "0.6", "0.7"} {
		for _, test := range []struct {
			name, capacity string
			nics, resolved int
			invalid        bool
		}{
			{"zero", "0", 1, 0, true},
			{"negative", "-1", 1, -1, true},
			{"above maximum", "34", 1, 34, true},
			{"too few slots", "1", 2, 1, true},
			{"default too small", "", 9, 8, true},
			{"minimum", "1", 1, 1, false},
			{"maximum", "33", 33, 33, false},
			{"default full", "", 8, 8, false},
		} {
			t.Run(version+"/"+test.name, func(t *testing.T) {
				data := fmt.Sprintf("version: %q\nname: lab\nvms:\n  node:\n    image: base\n", version)
				if test.capacity != "" {
					data += "    max_nic_slots: " + test.capacity + "\n"
				}
				data += "    nics:\n"
				for i := 0; i < test.nics; i++ {
					data += fmt.Sprintf("      - network: net%d\n", i)
				}
				config, err := decode("/lab/stack.yaml", []byte(data))
				if !test.invalid {
					if err != nil {
						t.Fatal(err)
					}
					if test.capacity == "" && config.VMs["node"].MaxNICSlots != nil {
						t.Fatal("validation materialized an omitted max_nic_slots")
					}
					normalized, err := Marshal(config)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := decode("/lab/stack.yaml", normalized); err != nil {
						t.Fatalf("reload normalized stack: %v", err)
					}
					return
				}
				want := fmt.Sprintf("managed NIC slot capacity is invalid\n  stack: lab\n  machine: node\n  configured max NIC slots: %d\n  declared managed NICs: %d\n  supported range: 1 through 33, and at least the declared NIC count", test.resolved, test.nics)
				var detail *diagnostic.Error
				if !errors.As(err, &detail) || detail.Code != diagnostic.CodeInvalidInput || err.Error() != want {
					t.Fatalf("error = %v, want %s", err, want)
				}
			})
		}
	}
}

func TestStackNICCapacityExcludesEgressAndNativeUplinks(t *testing.T) {
	for _, nics := range []string{"[]", "[{network: default}]"} {
		_, err := Load(writeConfig(t, `version: "0.6"
name: lab
networks:
  uplink: {}
devices:
  nic: {image: registry.example/nic:latest}
vms:
  node:
    image: base
    max_nic_slots: 1
    nics: `+nics+`
    allow_egress: true
    devices:
      nic: {source: nic, port: host, network: uplink}
`))
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestStackEncodedEnvironmentLimit(t *testing.T) {
	value := strings.Repeat("'", 16384)
	if _, err := Load(writeConfig(t, fmt.Sprintf("name: lab\nvms:\n  node:\n    image: base\n    env:\n      A: {value: %q}\n", value))); err == nil {
		t.Fatal("Load accepted an encoded literal exceeding 64 KiB")
	}
	config, err := Load(writeConfig(t, "name: lab\nvms:\n  node:\n    image: base\n    env:\n      A: {valueFrom: {env: SOURCE}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = config.VMs["node"].ResolveEnv(func(string) (string, bool) { return value, true })
	if err == nil || err.Error() != "guest environment is too large\n  maximum encoded size: 65536 bytes" {
		t.Fatalf("resolved environment error = %v", err)
	}
}
