package profile

import (
	"archive/tar"
	"bytes"
	"io"
	"testing"
	"testing/fstest"
)

func TestLoadEmbeddedSuiteMergesDefaultsAndStreamsBuildContext(t *testing.T) {
	files := fstest.MapFS{
		"profiles/defaults.yaml":                        {Data: []byte("name: network-services\ndescription: Network appliances\ndefaults:\n  arch: x86_64\n  cpus: 2\n  memory_mib: 2048\n  nic_model: virtio-net-pci\n  environment:\n    LOG_LEVEL: info\n")},
		"profiles/dhcp-server/profile.yaml":             {Data: []byte("name: dhcp-server\ndescription: DHCP appliance\nimage:\n  name: services/dhcp\n  build: image\ndefaults:\n  cpus: 4\n  nics:\n    - role: service\n    - role: admin\n      optional: true\n  environment:\n    DHCP_LEASE: 12h\n")},
		"profiles/dhcp-server/image/Image.pkr.hcl":      {Data: []byte("packer {}\n")},
		"profiles/dhcp-server/image/scripts/install.sh": {Data: []byte("#!/bin/sh\n"), Mode: 0o755},
	}
	suite, err := LoadEmbedded(files, "profiles")
	if err != nil {
		t.Fatal(err)
	}
	catalog := suite.Catalog()
	if catalog.Suite != "network-services" || len(catalog.Profiles) != 1 {
		t.Fatalf("catalog = %#v", catalog)
	}
	definition := catalog.Profiles[0]
	if definition.Name != "network-services/dhcp-server" || definition.CPUs != 4 || definition.MemoryMiB != 2048 || definition.Environment["LOG_LEVEL"] != "info" || definition.Environment["DHCP_LEASE"] != "12h" {
		t.Fatalf("definition = %#v", definition)
	}
	if definition.DefinitionDigest == "" || definition.BuildDigest == "" {
		t.Fatalf("missing digests: %#v", definition)
	}
	if len(definition.NICs) != 2 || definition.NICs[0].Optional || !definition.NICs[1].Optional {
		t.Fatalf("NIC defaults = %#v", definition.NICs)
	}
	var archive bytes.Buffer
	if err := suite.WriteBuildContext(&archive, "dhcp-server"); err != nil {
		t.Fatal(err)
	}
	reader := tar.NewReader(&archive)
	seen := map[string]string{}
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		seen[header.Name] = string(data)
	}
	if seen["Image.pkr.hcl"] != "packer {}\n" || seen["scripts/install.sh"] != "#!/bin/sh\n" {
		t.Fatalf("archive entries = %#v", seen)
	}
}

func TestLoadEmbeddedSuiteRejectsRequiredNICAfterOptionalNIC(t *testing.T) {
	files := fstest.MapFS{
		"profiles/defaults.yaml":            {Data: []byte("name: suite\ndefaults: {arch: x86_64, cpus: 1, memory_mib: 512}\n")},
		"profiles/node/profile.yaml":        {Data: []byte("name: node\nimage: {name: suite/node, build: image}\ndefaults:\n  nics:\n    - {role: admin, optional: true}\n    - {role: service}\n")},
		"profiles/node/image/Image.pkr.hcl": {Data: []byte("packer {}\n")},
	}
	if _, err := LoadEmbedded(files, "profiles"); err == nil {
		t.Fatal("LoadEmbedded accepted a required NIC after an optional NIC")
	}
}

func TestLoadEmbeddedSuiteRejectsUnknownYAMLAndMissingEntrypoint(t *testing.T) {
	for name, files := range map[string]fstest.MapFS{
		"duplicate field": {
			"profiles/defaults.yaml": {Data: []byte("name: suite\nname: repeated\n")},
		},
		"unknown field": {
			"profiles/defaults.yaml": {Data: []byte("name: suite\nunknown: true\n")},
		},
		"missing entrypoint": {
			"profiles/defaults.yaml":     {Data: []byte("name: suite\ndefaults: {arch: x86_64, cpus: 1, memory_mib: 512}\n")},
			"profiles/test/profile.yaml": {Data: []byte("name: test\nimage: {name: test/image, build: image}\n")},
			"profiles/test/image/empty":  {Data: nil},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadEmbedded(files, "profiles"); err == nil {
				t.Fatal("LoadEmbedded succeeded")
			}
		})
	}
}

func TestLoadEmbeddedSuiteAcceptsProfileOnlyEnvironmentDefaults(t *testing.T) {
	files := fstest.MapFS{
		"profiles/defaults.yaml":            {Data: []byte("name: suite\ndefaults: {arch: x86_64, cpus: 1, memory_mib: 512}\n")},
		"profiles/node/profile.yaml":        {Data: []byte("name: node\nimage: {name: suite/node, build: image}\ndefaults:\n  environment: {ROLE: node}\n")},
		"profiles/node/image/Image.pkr.hcl": {Data: []byte("packer {}\n")},
	}
	suite, err := LoadEmbedded(files, "profiles")
	if err != nil {
		t.Fatal(err)
	}
	if got := suite.Catalog().Profiles[0].Environment["ROLE"]; got != "node" {
		t.Fatalf("ROLE = %q", got)
	}
}
