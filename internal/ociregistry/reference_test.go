package ociregistry

import "testing"

func TestParseReferenceRequiresExplicitRegistryAndSelector(t *testing.T) {
	tests := []struct {
		raw  string
		push bool
		ok   bool
	}{
		{"registry.example.com/team/image:v1", true, true},
		{"registry.example.com/team/image@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", false, true},
		{"127.0.0.1:5000/team/image:v1", true, true},
		{"team/image:v1", true, false},
		{"registry.example.com/team/image", true, false},
		{"registry.example.com/team/image", false, false},
		{"registry.example.com/team/image@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", true, false},
	}
	for _, test := range tests {
		t.Run(test.raw, func(t *testing.T) {
			_, err := ParseReference(test.raw, test.push)
			if (err == nil) != test.ok {
				t.Fatalf("ParseReference(%q, %v) error = %v", test.raw, test.push, err)
			}
		})
	}
}

func TestLocalNameUsesFinalRepositoryComponent(t *testing.T) {
	reference, err := ParseReference("registry.example.com/team/nested/ubuntu-vm:v1", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := LocalName(reference); got != "ubuntu-vm" {
		t.Fatalf("LocalName = %q", got)
	}
}
