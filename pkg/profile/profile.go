package profile

import (
	"encoding/json"
	"fmt"
	"os"
)

type Definition struct {
	ProtocolVersion  int               `json:"protocol_version,omitempty"`
	Suite            string            `json:"suite,omitempty"`
	LocalName        string            `json:"local_name,omitempty"`
	Name             string            `json:"name"`
	Description      string            `json:"description,omitempty"`
	Arch             string            `json:"arch"`
	MachineType      string            `json:"machine_type,omitempty"`
	CPUModel         string            `json:"cpu_model,omitempty"`
	CPUs             int               `json:"cpus,omitempty"`
	MemoryMiB        int               `json:"memory_mib,omitempty"`
	NICModel         string            `json:"nic_model,omitempty"`
	Firmware         string            `json:"firmware,omitempty"`
	NICs             []NIC             `json:"nics,omitempty"`
	AllowEgress      bool              `json:"allow_egress,omitempty"`
	Environment      map[string]string `json:"environment,omitempty"`
	Image            Image             `json:"image,omitempty"`
	DefinitionDigest string            `json:"definition_digest,omitempty"`
	BuildDigest      string            `json:"build_digest,omitempty"`
}

type NIC struct {
	Role     string `json:"role" yaml:"role"`
	Optional bool   `json:"optional,omitempty" yaml:"optional,omitempty"`
}

type Image struct {
	Name  string `json:"name" yaml:"name"`
	Build string `json:"build" yaml:"build"`
}

// Serve implements the vm profile executable protocol. A profile executable
// normally consists only of a main function that calls Serve with a Definition.
func Serve(definition Definition) {
	if len(os.Args) != 2 || os.Args[1] != "describe" {
		fmt.Fprintln(os.Stderr, "usage: vm-profile-<name> describe")
		os.Exit(2)
	}
	if err := json.NewEncoder(os.Stdout).Encode(definition); err != nil {
		fmt.Fprintf(os.Stderr, "encode profile: %v\n", err)
		os.Exit(1)
	}
}
