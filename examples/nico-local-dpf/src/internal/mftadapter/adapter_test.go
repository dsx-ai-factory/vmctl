// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mftadapter

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

func TestSupportedSettingsReachVendorWithNativePCIAddress(t *testing.T) {
	var got []string
	b := backend{
		resolve: func(device string) (string, error) {
			if device != "/dev/mst/mt*_pciconf0" {
				t.Fatalf("device=%q", device)
			}
			return "0000:01:00.0", nil
		},
		vendor: func(tool string, args []string) ([]byte, error) {
			if tool != "mlxconfig" {
				t.Fatal(tool)
			}
			got = args
			return []byte("device accepted\n"), nil
		},
	}
	var out bytes.Buffer
	err := run("mlxconfig", []string{"-d", "/dev/mst/mt*_pciconf0", "-y", "--with_default", "set", "PF_TOTAL_SF=63", "INTERNAL_CPU_MODEL=1", "SRIOV_EN=1", "NUM_OF_VFS=16", "LINK_TYPE_P1=ETH"}, &out, b)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"-d", "0000:01:00.0", "-y", "set", "INTERNAL_CPU_MODEL=1", "SRIOV_EN=1", "NUM_OF_VFS=16"}
	if !reflect.DeepEqual(got, want) || out.String() != "device accepted\n" {
		t.Fatalf("args=%v output=%q", got, &out)
	}
}

func TestWithDefaultFillsOnlyOmittedDeviceSettings(t *testing.T) {
	for _, tc := range []struct {
		args, want []string
	}{
		{[]string{"-y", "--with_default", "set", "NUM_OF_VFS=16"}, []string{"-y", "set", "NUM_OF_VFS=16", "INTERNAL_CPU_MODEL=1", "SRIOV_EN=1"}},
		{[]string{"--with_default", "set", "PF_TOTAL_SF=63"}, []string{"set", "INTERNAL_CPU_MODEL=1", "SRIOV_EN=1", "NUM_OF_VFS=2"}},
		{[]string{"set", "NUM_OF_VFS=16"}, []string{"set", "NUM_OF_VFS=16"}},
	} {
		got, err := configArgs(tc.args)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("args=%v got=%v want=%v err=%v", tc.args, got, tc.want, err)
		}
	}
}

func TestInvalidBoardProfileFailsBeforeAnyDeviceWrite(t *testing.T) {
	called := false
	b := backend{vendor: func(string, []string) ([]byte, error) { called = true; return nil, nil }}
	err := run("mlxconfig", []string{"set", "NUM_OF_VFS=16", "PF_TOTAL_SF=128"}, &bytes.Buffer{}, b)
	want := "Unsupported lab board profile setting\n  requested setting: PF_TOTAL_SF=128\n  supported setting: PF_TOTAL_SF=63"
	if err == nil || err.Error() != want || called {
		t.Fatalf("err=%v called=%v", err, called)
	}
}

func TestVendorFailureIsNeverConvertedToShimSuccess(t *testing.T) {
	sentinel := errors.New("device denied")
	b := backend{vendor: func(string, []string) ([]byte, error) { return nil, sentinel }}
	for _, args := range [][]string{{"set", "NUM_OF_VFS=16"}, {"set", "UNKNOWN_SETTING=1"}, {"q", "INTERNAL_CPU_MODEL"}} {
		if err := run("mlxconfig", args, &bytes.Buffer{}, b); !errors.Is(err, sentinel) {
			t.Fatalf("args=%v err=%v", args, err)
		}
	}
}

func TestPrivilegeModeAlwaysReachesDevice(t *testing.T) {
	for _, args := range [][]string{{"r", "--disable_rshim", "--disable_tracer", "--disable_counter_rd", "--disable_port_owner"}, {"p"}, {"q"}} {
		var got []string
		b := backend{vendor: func(tool string, args []string) ([]byte, error) {
			if tool != "mlxprivhost" {
				t.Fatal(tool)
			}
			got = args
			return nil, nil
		}}
		if err := run("mlxprivhost", args, &bytes.Buffer{}, b); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, []string{args[0]}) {
			t.Fatal(got)
		}
	}
}

func TestFactoryResetUpdatesDeviceDefaults(t *testing.T) {
	var got []string
	b := backend{vendor: func(_ string, args []string) ([]byte, error) { got = args; return nil, nil }}
	if err := run("mlxconfig", []string{"-y", "reset"}, &bytes.Buffer{}, b); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []string{"-y", "set", "INTERNAL_CPU_MODEL=1", "SRIOV_EN=1", "NUM_OF_VFS=2"}) {
		t.Fatal(got)
	}
}

func TestResetStatusFollowsSavedAndEffectiveDeviceState(t *testing.T) {
	c := control.Configuration{Saved: control.PCISettings{SRIOV: true, VFs: 16}, Effective: control.PCISettings{SRIOV: true, VFs: 2}}
	b := backend{resolve: func(s string) (string, error) { return s, nil }, configuration: func() (control.Configuration, error) { return c, nil }}
	var out bytes.Buffer
	args := []string{"-d", "0000:01:00.0", "s", "--json"}
	if err := run("mlxfwreset", args, &out, b); err != nil {
		t.Fatal(err)
	}
	want := "{\"reset_needed\":true,\"pending_nvconfig_parameters\":[\"NUM_OF_VFS\"],\"reasons\":[\"host power cycle required to activate saved mlx5 settings\"]}\n"
	if out.String() != want {
		t.Fatalf("got %q", &out)
	}
	c.Effective = c.Saved
	out.Reset()
	if err := run("mlxfwreset", args, &out, b); err != nil {
		t.Fatal(err)
	}
	if out.String() != "{\"reset_needed\":false,\"pending_nvconfig_parameters\":[],\"reasons\":[]}\n" {
		t.Fatalf("got %q", &out)
	}
	sentinel := errors.New("server missing")
	b.configuration = func() (control.Configuration, error) { return control.Configuration{}, sentinel }
	out.Reset()
	if err := run("mlxfwreset", args, &out, b); !errors.Is(err, sentinel) || out.Len() != 0 {
		t.Fatalf("err=%v output=%q", err, &out)
	}
}

func TestResetDoesNotAcknowledgeUnperformedAction(t *testing.T) {
	err := run("mlxfwreset", []string{"-y", "reset"}, &bytes.Buffer{}, backend{})
	want := "NIC reset requires a host power cycle\n  hint: power-cycle the attached host through the lab BMC to activate saved mlx5 settings"
	if err == nil || err.Error() != want {
		t.Fatalf("err=%v", err)
	}
}

func TestInventoryAliasResolvesNativePCIWithoutShadowSysfs(t *testing.T) {
	root := t.TempDir()
	bdf := "0000:05:00.0"
	device := filepath.Join(root, bdf)
	if err := os.Mkdir(device, 0700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{"vendor": "0x15b3\n", "device": "0xa2d6\n"} {
		if err := os.WriteFile(filepath.Join(device, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, alias := range []string{bdf, "05:00.0", "/dev/mst/mt41692_pciconf0", "/dev/mst/mt*_pciconf0"} {
		got, err := resolveDevice(alias, root)
		if err != nil || got != bdf {
			t.Fatalf("alias=%q got=%q err=%v", alias, got, err)
		}
	}
	if _, err := resolveDevice("0000:03:00.0", root); err == nil || !strings.Contains(err.Error(), "not the attached") {
		t.Fatalf("err=%v", err)
	}
}
