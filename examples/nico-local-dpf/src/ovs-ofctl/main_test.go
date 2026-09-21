// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"reflect"
	"syscall"
	"testing"
)

func TestNativeInvocation(t *testing.T) {
	for _, tt := range []struct {
		name string
		args []string
		want []string
	}{
		{"SFC bundle", []string{"-t", "5", "--bundle", "add-flows", "br-sfc", "/tmp/flows with spaces"},
			[]string{"-t", "30", "--bundle", "add-flows", "br-sfc", "/tmp/flows with spaces"}},
		{"other bridge", []string{"-t", "5", "--bundle", "add-flows", "br-other", "/tmp/flows"}, nil},
		{"other timeout", []string{"-t", "60", "--bundle", "add-flows", "br-sfc", "/tmp/flows"}, nil},
		{"delete", []string{"-t", "5", "del-flows", "br-sfc"}, nil},
		{"inspect", []string{"-t", "5", "show", "br-sfc"}, nil},
		{"empty", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := append([]string(nil), tt.args...)
			want := tt.want
			if want == nil {
				want = tt.args
			}
			env := []string{"OVS_RUNDIR=/var/run/openvswitch"}
			err := run(tt.args, env, func(path string, args, gotEnv []string) error {
				if path != nativeOfctl || !reflect.DeepEqual(args, append([]string{"ovs-ofctl"}, want...)) || !reflect.DeepEqual(env, gotEnv) {
					t.Fatalf("unexpected native invocation: %q %q %q", path, args, gotEnv)
				}
				return nil
			})
			if err != nil || !reflect.DeepEqual(before, tt.args) {
				t.Fatalf("run changed caller arguments or failed: %v", err)
			}
		})
	}
}

func TestExecFailure(t *testing.T) {
	err := run(nil, nil, func(string, []string, []string) error { return syscall.ENOENT })
	if !errors.Is(err, syscall.ENOENT) {
		t.Fatalf("lost native execution failure: %v", err)
	}
	want := "Cannot start native OpenFlow client\n  expected executable: /usr/local/libexec/nico-native-ovs-ofctl\n  system error: no such file or directory"
	if err.Error() != want {
		t.Fatalf("diagnostic = %q; want %q", err.Error(), want)
	}
}
