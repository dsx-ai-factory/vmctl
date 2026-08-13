package profile

import (
	"encoding/json"
	"fmt"
	"os"
)

type Definition struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Arch        string `json:"arch"`
	MachineType string `json:"machine_type,omitempty"`
	CPUModel    string `json:"cpu_model,omitempty"`
	CPUs        int    `json:"cpus,omitempty"`
	MemoryMiB   int    `json:"memory_mib,omitempty"`
	NICModel    string `json:"nic_model,omitempty"`
	Firmware    string `json:"firmware,omitempty"`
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
