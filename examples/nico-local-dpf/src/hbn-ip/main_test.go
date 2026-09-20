// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/examples/nico-local-dpf/src/internal/hardwarestate"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

var testSF = hardwarestate.SF{Key: "pci/0000:03:00.0/229383", AuxDev: "mlx5_core.sf.7", Netdev: "sf7", Number: 7}

func TestDiscoverySurvivesNVUEClearingDescription(t *testing.T) {
	aliases, err := identities([]hardwarestate.SF{testSF})
	if err != nil {
		t.Fatal(err)
	}
	// Native ifupdown2 clears ifalias when there is no configured description.
	// An altname survives that operation as well as the SF's primary rename.
	input := `[{"ifname":"p0_if","altnames":["` + hardwarestate.SFLinkIdentity(testSF.Key) + `"],"linkinfo":{"info_kind":"veth"}}]`
	output, err := annotate([]byte(input), aliases)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(output, []byte(`"parentdev":"mlx5_core.sf.7"`)) {
		t.Fatalf("lost discovery after description cleared: %s", output)
	}
}

func TestAnnotateOnlyInventoryBackedVethsPreservesKernelData(t *testing.T) {
	aliases, err := identities([]hardwarestate.SF{testSF})
	if err != nil {
		t.Fatal(err)
	}
	input := strings.ReplaceAll(`[
 {"ifname":"renamed_if","altnames":["IDENTITY"],"ifalias":"user description","linkinfo":{"info_kind":"veth"},"operstate":"DOWN","mtu":1400,"stats64":{"rx":{"bytes":9007199254740993}},"future":{"nested":[1,2,3]}},
 {"ifname":"sf7","linkinfo":{"info_kind":"veth"}},
 {"ifname":"unowned","altnames":["unknown"],"linkinfo":{"info_kind":"veth"}},
 {"ifname":"dummy","altnames":["IDENTITY"],"linkinfo":{"info_kind":"dummy"}},
 {"ifname":"physical","altnames":["IDENTITY"],"linkinfo":{"info_kind":"veth"},"parentdev":"real-parent","parentbus":"pci"}
]`, "IDENTITY", hardwarestate.SFLinkIdentity(testSF.Key))
	output, err := annotate([]byte(input), aliases)
	if err != nil {
		t.Fatal(err)
	}
	var before, after []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(input), &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(output, &after); err != nil {
		t.Fatal(err)
	}
	if string(after[0]["parentdev"]) != `"mlx5_core.sf.7"` || string(after[0]["parentbus"]) != `"auxiliary"` {
		t.Fatalf("renamed SF not identified: %s", output)
	}
	delete(after[0], "parentdev")
	delete(after[0], "parentbus")
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("adapter changed kernel data or unowned devices: %s", output)
	}
	// Removing the live interface must not synthesize it from inventory.
	output, err = annotate([]byte("[]\n"), aliases)
	if err != nil || string(output) != "[]\n" {
		t.Fatalf("empty link list = %q, %v", output, err)
	}
}

func TestInvalidInventoryAndJSONAreErrors(t *testing.T) {
	for _, state := range [][]hardwarestate.SF{{{Key: "bad", AuxDev: "pci.7"}}, {testSF, testSF}} {
		if _, err := identities(state); err == nil {
			t.Fatalf("accepted invalid inventory: %#v", state)
		}
	}
	for _, raw := range []string{`[`, `[{"altnames":12}]`, `[{"altnames":["owned"],"linkinfo":12}]`} {
		if _, err := annotate([]byte(raw), map[string]string{"owned": "mlx5_core.sf.7"}); err == nil {
			t.Fatalf("accepted invalid interface data: %s", raw)
		}
	}
}

func TestQueryScope(t *testing.T) {
	for _, test := range []struct {
		args string
		want bool
	}{
		{"-j -d -s address show", true}, {"-json link", true},
		{"-n tenant -j -d addr show dev renamed_if", true},
		{"-j route show", false}, {"-j route get address", false},
		{"-j link set dev sf7 up", false}, {"-j address add 10.0.0.1/32 dev sf7", false},
		{"link show", false}, {"-j -n link route show", false},
		{"-j -batch link", false},
	} {
		if got := interfaceQuery(strings.Fields(test.args)); got != test.want {
			t.Errorf("interfaceQuery(%q) = %v, want %v", test.args, got, test.want)
		}
	}
}

func TestPassthroughDoesNotRequireInventoryAndPreservesFailure(t *testing.T) {
	wantErr := errors.New("real ip failed")
	args := []string{"link", "set", "dev", "sf7", "down"}
	var stdout, stderr bytes.Buffer
	stdin := strings.NewReader("payload")
	runner := func(got []string, in io.Reader, out, errOut io.Writer) error {
		if !reflect.DeepEqual(got, args) || in != stdin || out != &stdout || errOut != &stderr {
			t.Fatal("changed command arguments or streams")
		}
		return wantErr
	}
	if err := run(args, "/nonexistent", runner, stdin, &stdout, &stderr); !errors.Is(err, wantErr) {
		t.Fatalf("lost child failure: %v", err)
	}
}

func TestRunReloadsInventoryAndReportsMissingInventory(t *testing.T) {
	directory := t.TempDir()
	runner := func(_ []string, _ io.Reader, out, _ io.Writer) error {
		_, err := io.WriteString(out, `[{"ifname":"p0_if","altnames":["`+hardwarestate.SFLinkIdentity(testSF.Key)+`"],"linkinfo":{"info_kind":"veth"}}]`)
		return err
	}
	var output bytes.Buffer
	err := run([]string{"-j", "link"}, directory, runner, nil, &output, io.Discard)
	want := "Cannot read the modeled SF inventory\n  expected path: " + filepath.Join(directory, "sfs.json") + "\n  hint: Mount the hardware owner's inventory directory into the HBN container."
	if err == nil || err.Error() != want || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing inventory diagnostic = %v, want %s", err, want)
	}
	var classified *diagnostic.Error
	if !errors.As(err, &classified) || classified.Code != diagnostic.CodeUnavailable {
		t.Fatalf("unclassified missing inventory: %v", err)
	}
	for _, state := range [][]hardwarestate.SF{{testSF}, {}} {
		if err := hardwarestate.SaveSFs(directory, state); err != nil {
			t.Fatal(err)
		}
		output.Reset()
		if err := run([]string{"-j", "link"}, directory, runner, nil, &output, io.Discard); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(output.String(), "parentdev") != (len(state) > 0) {
			t.Fatalf("stale inventory: %s", output.String())
		}
	}
}
