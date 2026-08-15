package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDevelopmentAppArmorSetupUsesExactCheckoutPath(t *testing.T) {
	root := filepath.Join("..", "..")
	justfile, err := os.ReadFile(filepath.Join(root, "Justfile"))
	if err != nil {
		t.Fatal(err)
	}
	template, err := os.ReadFile(filepath.Join(root, "packaging", "apparmor", "vm-dev.in"))
	if err != nil {
		t.Fatal(err)
	}
	docs, err := os.ReadFile(filepath.Join(root, "docs", "development-apparmor.md"))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"setup-dev: build",
		`repo_root="{{ justfile_directory() }}"`,
		`dev_binary="$repo_root/build/bin/vm"`,
		"packaging/apparmor/vm-dev.in",
		"sudo apparmor_parser -r /etc/apparmor.d/vm-dev",
	} {
		if !strings.Contains(string(justfile), want) {
			t.Fatalf("Justfile development setup missing %q", want)
		}
	}
	for _, want := range []string{
		`profile vm-dev "@VM_DEV_BINARY@" flags=(unconfined)`,
		"userns,",
	} {
		if !strings.Contains(string(template), want) {
			t.Fatalf("development AppArmor template missing %q", want)
		}
	}
	if strings.Contains(string(template), "**") {
		t.Fatal("development AppArmor attachment must not contain a recursive wildcard")
	}
	for _, want := range []string{"exact absolute", "writable", "second `vm` binary"} {
		if !strings.Contains(string(docs), want) {
			t.Fatalf("development AppArmor documentation missing %q", want)
		}
	}
}
