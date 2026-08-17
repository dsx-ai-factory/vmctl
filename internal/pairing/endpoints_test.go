package pairing

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"
)

func TestHostEndpointAvailabilityCheckerUsesExactAddress(t *testing.T) {
	listener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	occupied := listener.LocalAddr().(*net.UDPAddr).AddrPort()
	checker := HostEndpointAvailabilityChecker{}
	if err := checker.Check(occupied); !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("occupied endpoint check = %v, want address-in-use", err)
	}
	available := netip.AddrPortFrom(netip.MustParseAddr("127.0.0.2"), occupied.Port())
	if err := checker.Check(available); err != nil {
		t.Fatalf("same port on another address check = %v", err)
	}
}

func TestEndpointAvailabilityDiagnostics(t *testing.T) {
	endpoint := netip.MustParseAddrPort("192.0.2.10:51820")
	tests := []struct {
		name  string
		cause error
		want  string
	}{
		{
			name: "occupied", cause: syscall.EADDRINUSE,
			want: "advertised endpoint is already in use\n" +
				"  advertised endpoint: 192.0.2.10:51820\n" +
				"  check: exact local UDP bind\n" +
				"  hint: choose an unused local address and port for '--advertise'",
		},
		{
			name: "permission", cause: syscall.EACCES,
			want: "advertised endpoint availability cannot be checked\n" +
				"  advertised endpoint: 192.0.2.10:51820\n" +
				"  reason: permission denied\n" +
				"  hint: choose an unprivileged UDP port (1024 or higher)",
		},
		{
			name: "unavailable", cause: errors.New("raw socket failure"),
			want: "advertised endpoint availability cannot be checked\n" +
				"  advertised endpoint: 192.0.2.10:51820\n" +
				"  reason: local UDP bind failed\n" +
				"  hint: verify the local address and host networking, then retry",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := endpointAvailabilityError(endpoint, test.cause)
			if err.Error() != test.want {
				t.Fatalf("error = %q, want %q", err, test.want)
			}
			if !errors.Is(err, test.cause) {
				t.Fatalf("error does not preserve cause: %v", err)
			}
		})
	}
}
