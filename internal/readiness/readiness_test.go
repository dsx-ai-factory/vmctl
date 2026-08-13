package readiness

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
)

type fakeDialer struct{ attempts int }

func (d *fakeDialer) DialContext(context.Context, uint32, uint32) (net.Conn, error) {
	d.attempts++
	if d.attempts == 1 {
		return nil, errors.New("not ready")
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		_, _ = server.Write([]byte("SSH-2.0-test\r\n"))
	}()
	return client, nil
}

type sequenceDialer struct {
	attempts int
	readyAt  map[int]bool
}

func (d *sequenceDialer) DialContext(context.Context, uint32, uint32) (net.Conn, error) {
	d.attempts++
	if !d.readyAt[d.attempts] {
		return nil, errors.New("not ready")
	}
	client, server := net.Pipe()
	go func() {
		defer server.Close()
		_, _ = server.Write([]byte("SSH-2.0-test\r\n"))
	}()
	return client, nil
}

func TestWaitRetriesUntilSSHBanner(t *testing.T) {
	dialer := &fakeDialer{}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := (SSH{Dialer: dialer, RetryInterval: time.Millisecond}).Wait(ctx, domain.Machine{Name: "node", VsockCID: 42})
	if err != nil {
		t.Fatal(err)
	}
	if dialer.attempts != 2 {
		t.Fatalf("attempts = %d, want 2", dialer.attempts)
	}
}

func TestPXEWaitRequiresSSHAfterInstallerReboot(t *testing.T) {
	dialer := &sequenceDialer{readyAt: map[int]bool{1: true, 2: true, 4: true}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := (SSH{Dialer: dialer, RetryInterval: time.Millisecond}).Wait(ctx, domain.Machine{
		Name: "node", VsockCID: 42, BootOnceNetwork: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if dialer.attempts != 4 {
		t.Fatalf("attempts = %d, want installer banners, reboot, and target banner", dialer.attempts)
	}
}
