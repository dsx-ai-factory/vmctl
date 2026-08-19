package hostcheck

import (
	"errors"
	"testing"
)

func TestLiveOwnsExecutableInventory(t *testing.T) {
	client := &Live{lookPath: func(name string) (string, error) {
		if name == "packer" {
			return "", errors.New("missing")
		}
		return "/tools/" + name, nil
	}}
	checks := client.Inspect()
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
