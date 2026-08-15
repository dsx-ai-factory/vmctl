package cli

import (
	"bytes"
	"flag"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestMachineNetworkOptions(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		want    []machineNetworkOption
		wantErr string
	}{
		{name: "default", want: []machineNetworkOption{{Name: "default"}}},
		{name: "legacy single network and IP", args: []string{"--network", "admin", "--ip", "10.80.0.011/24"}, wantErr: "IP address is invalid"},
		{name: "legacy single network", args: []string{"--network", "admin", "--ip", "10.80.0.11/24"}, want: []machineNetworkOption{{Name: "admin", IP: "10.80.0.11/24"}}},
		{
			name: "ordered named attachments",
			args: []string{"--ip", "dataplane:10.81.0.11/24", "--network", "admin", "--ip", "admin:10.80.0.11/24", "--network", "dataplane"},
			want: []machineNetworkOption{{Name: "admin", IP: "10.80.0.11/24"}, {Name: "dataplane", IP: "10.81.0.11/24"}},
		},
		{name: "IPv6 legacy", args: []string{"--network", "admin", "--ip", "2001:db8::1/64"}, want: []machineNetworkOption{{Name: "admin", IP: "2001:db8::1/64"}}},
		{name: "duplicate network", args: []string{"--network", "admin", "--network", "admin"}, wantErr: "network is attached more than once"},
		{name: "unqualified multi NIC IP", args: []string{"--network", "admin", "--network", "data", "--ip", "10.0.0.2/24"}, wantErr: "use '--ip <network>:<CIDR>'"},
		{name: "unattached named IP", args: []string{"--network", "admin", "--ip", "data:10.0.0.2/24"}, wantErr: "references an unattached network"},
		{name: "duplicate IP", args: []string{"--network", "admin", "--ip", "admin:10.0.0.2/24", "--ip", "admin:10.0.0.3/24"}, wantErr: "more than one IP address"},
		{name: "invalid CIDR", args: []string{"--ip", "not-a-cidr"}, wantErr: "IP address is invalid"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			flags := flag.NewFlagSet("test", flag.ContinueOnError)
			var options machineNetworkOptions
			options.bind(flags)
			if err := flags.Parse(test.args); err != nil {
				t.Fatal(err)
			}
			got, err := options.attachments()
			if test.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, test.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("attachments = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestCreatePersistsOrderedMultiNICConfiguration(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	for _, network := range []domain.Network{
		{ID: "admin-id", Name: "admin", Bridge: "vmbadmin", MTU: 1500, CreatedAt: time.Now()},
		{ID: "data-id", Name: "dataplane", Bridge: "vmbdata", MTU: 1400, CreatedAt: time.Now()},
	} {
		if err := c.Store.AddNetwork(network); err != nil {
			t.Fatal(err)
		}
	}
	code := c.create([]string{
		"--name", "node", "--ip", "dataplane:10.81.0.11/24",
		"--network", "admin", "--ip", "admin:10.80.0.11/24", "--network", "dataplane",
	})
	if code != 0 {
		t.Fatalf("code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if len(machine.NICs) != 2 || machine.NICs[0].NetworkName != "admin" || machine.NICs[1].NetworkName != "dataplane" {
		t.Fatalf("NICs = %#v", machine.NICs)
	}
	if machine.NICs[0].IP != "10.80.0.11/24" || machine.NICs[1].IP != "10.81.0.11/24" {
		t.Fatalf("NIC IPs = %#v", machine.NICs)
	}
	if machine.NICs[0].MAC == machine.NICs[1].MAC {
		t.Fatalf("NIC MACs are not distinct: %#v", machine.NICs)
	}
}
