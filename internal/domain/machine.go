package domain

import "time"

type MachineState string

const (
	MachineStopped MachineState = "stopped"
	MachineRunning MachineState = "running"
	MachineFrozen  MachineState = "frozen"
)

type Machine struct {
	ID        string       `json:"id"`
	Name      string       `json:"name"`
	Image     string       `json:"image"`
	Arch      string       `json:"arch"`
	CPUs      int          `json:"cpus"`
	MemoryMiB int          `json:"memory_mib"`
	Network   string       `json:"network"`
	IP        string       `json:"ip,omitempty"`
	State     MachineState `json:"state"`
	CreatedAt time.Time    `json:"created_at"`
}
