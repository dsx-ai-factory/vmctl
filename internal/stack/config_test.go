package stack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, data string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "vm.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadStrictConfigAndResolvePaths(t *testing.T) {
	path := writeConfig(t, `name: demo
builds:
  base: {directory: ./build, tag: demo/base}
networks:
  lab: {mtu: 1400}
vms:
  gateway: {build: base, network: lab}
  node:
    image: demo/node
    network: lab
    depends_on: [gateway]
    wait_ready: true
    probes:
      readiness: {provider: ssh, user: vm, reboots: 2}
`)
	if err := os.Mkdir(filepath.Join(filepath.Dir(path), "build"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "build", "Image.pkr.hcl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(config.Builds["base"].Directory) {
		t.Fatalf("paths were not resolved: %#v", config.Builds["base"])
	}
	order, err := config.VMOrder()
	if err != nil || strings.Join(order, ",") != "gateway,node" {
		t.Fatalf("order = %v, %v", order, err)
	}
	probe := config.VMs["node"].Probes.Override.Readiness
	if probe.Reboots != 2 || probe.Attempts != 1 {
		t.Fatalf("normalized stack probe = %#v", probe)
	}
	normalized, err := Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(normalized), "1000000000") || !strings.Contains(string(normalized), "interval: 1s") {
		t.Fatalf("normalized probe durations are not strings:\n%s", normalized)
	}
}

func TestLoadRejectsUnknownFieldsAliasesAndCycles(t *testing.T) {
	for name, data := range map[string]string{
		"unknown":   "vms:\n  node: {image: x, surprise: true}\n",
		"alias":     "vms:\n  node: &node {image: x}\n",
		"duplicate": "vms:\n  one: {image: x}\nvms:\n  two: {image: x}\n",
		"scalar":    "vms:\n  node: {image: 42}\n",
		"duration":  "vms:\n  node: {image: x, wait_ready: true, ready_timeout: soon}\n",
		"cycle":     "vms:\n  one: {image: x, depends_on: [two]}\n  two: {image: x, depends_on: [one]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, data)); err == nil {
				t.Fatal("Load succeeded, want error")
			}
		})
	}
}

func TestLoadNormalizesOrderedNICsAndLegacyForm(t *testing.T) {
	config, err := Load(writeConfig(t, `networks:
  admin: {}
  data: {}
vms:
  multi:
    image: demo/node
    nics:
      - {network: admin, ip: "10.0.0.2/24", mac: "02-00-00-00-00-11"}
      - {network: data}
  legacy:
    image: demo/node
    network: admin
    mac: "02:00:00:00:00:12"
`))
	if err != nil {
		t.Fatal(err)
	}
	multi := config.VMs["multi"]
	if len(multi.NICs) != 2 || multi.NICs[0].Network != "admin" || multi.NICs[0].MAC != "02:00:00:00:00:11" {
		t.Fatalf("normalized multi NICs = %#v", multi.NICs)
	}
	legacy := config.VMs["legacy"]
	if len(legacy.NICs) != 1 || legacy.NICs[0].Network != "admin" || legacy.Network != "" || legacy.MAC != "" {
		t.Fatalf("normalized legacy NIC = %#v", legacy)
	}
	data, err := Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "nics:") {
		t.Fatalf("normalized config did not emit nics only:\n%s", data)
	}
}

func TestLoadRejectsInvalidNICForms(t *testing.T) {
	for name, vm := range map[string]string{
		"mixed":     "network: lab\n    nics: [{network: lab}]",
		"duplicate": "nics: [{network: lab}, {network: lab}]",
		"multicast": `nics: [{network: lab, mac: "01:00:00:00:00:01"}]`,
	} {
		t.Run(name, func(t *testing.T) {
			path := writeConfig(t, "networks:\n  lab: {}\nvms:\n  node:\n    image: demo/node\n    "+vm+"\n")
			if _, err := Load(path); err == nil {
				t.Fatal("Load succeeded, want NIC validation error")
			}
		})
	}
}
