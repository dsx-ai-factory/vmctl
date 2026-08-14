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

func TestLoadOrderedMultiNICVM(t *testing.T) {
	path := writeConfig(t, `name: dual
networks:
  admin: {mtu: 1500}
  dataplane: {mtu: 1400}
vms:
  node:
    image: demo/node
    networks:
      - {network: admin, ip: 10.80.0.11/24}
      - {network: dataplane, ip: 10.81.0.11/24}
`)
	config, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	nics := NICConfigs(config.VMs["node"])
	if len(nics) != 2 || nics[0].Network != "admin" || nics[1].Network != "dataplane" {
		t.Fatalf("NICs = %#v", nics)
	}
}
