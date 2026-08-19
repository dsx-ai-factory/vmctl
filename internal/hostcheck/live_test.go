package hostcheck

import (
	"errors"
	"os/exec"
	"testing"
)

func TestLiveOwnsExecutableInventory(t *testing.T) {
	client := &Live{lookPath: func(name string) (string, error) {
		if name == "packer" {
			return "", exec.ErrNotFound
		}
		return "/tools/" + name, nil
	}}
	checks, err := client.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 8 {
		t.Fatalf("checks = %#v", checks)
	}
	for _, check := range checks {
		if check.Name == "packer" {
			if check.Required || check.Available {
				t.Fatalf("Packer check = %#v", check)
			}
			return
		}
	}
	t.Fatal("Packer check missing")
}

func TestLiveReturnsUnexpectedLookupFailure(t *testing.T) {
	cause := errors.New("lookup failed")
	client := &Live{lookPath: func(string) (string, error) { return "", cause }}
	_, err := client.Inspect()
	if !errors.Is(err, cause) {
		t.Fatalf("Inspect() error = %v, want %v", err, cause)
	}
}
