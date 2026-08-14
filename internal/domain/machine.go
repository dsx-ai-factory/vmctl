package domain

import "time"

type MachineState string

const (
	MachineStopped MachineState = "stopped"
	MachineRunning MachineState = "running"
	MachineFrozen  MachineState = "frozen"
)

type Machine struct {
	ID                   string             `json:"id"`
	Name                 string             `json:"name"`
	Image                string             `json:"image"`
	DiskPath             string             `json:"disk_path,omitempty"`
	Arch                 string             `json:"arch"`
	Profile              string             `json:"profile,omitempty"`
	MachineType          string             `json:"machine_type,omitempty"`
	CPUModel             string             `json:"cpu_model,omitempty"`
	NICModel             string             `json:"nic_model,omitempty"`
	Firmware             string             `json:"firmware,omitempty"`
	CPUs                 int                `json:"cpus"`
	MemoryMiB            int                `json:"memory_mib"`
	NICs                 []MachineNIC       `json:"nics"`
	Network              string             `json:"-"` // compatibility mirror of the first NIC
	MAC                  string             `json:"-"` // compatibility mirror of the first NIC
	IP                   string             `json:"-"` // compatibility mirror of the first NIC
	AllowEgress          bool               `json:"allow_egress,omitempty"`
	BootOnceNetwork      bool               `json:"boot_once_network,omitempty"`
	VsockCID             uint32             `json:"vsock_cid"`
	SSHUser              string             `json:"ssh_user"`
	ImageProbes          *ProbeRegistration `json:"image_probes,omitempty"`
	ProbeOverride        *ProbeOverride     `json:"probe_override,omitempty"`
	Probes               *ProbeRegistration `json:"probes,omitempty"`
	ReadinessObservation *ProbeObservation  `json:"readiness_observation,omitempty"`
	HealthObservation    *ProbeObservation  `json:"health_observation,omitempty"`
	State                MachineState       `json:"state"`
	Runtime              *Runtime           `json:"runtime,omitempty"`
	CreatedAt            time.Time          `json:"created_at"`
	Stack                string             `json:"stack,omitempty"`
}

type Runtime struct {
	PIDFile        string       `json:"pid_file"`
	QMPPath        string       `json:"qmp_path"`
	LogPath        string       `json:"log_path"`
	NICs           []RuntimeNIC `json:"nics,omitempty"`
	Tap            string       `json:"-"` // compatibility mirror of the first runtime NIC
	BootID         string       `json:"boot_id,omitempty"`
	GuestAgentPath string       `json:"guest_agent_path,omitempty"`
	SerialPath     string       `json:"serial_path,omitempty"`
	NamespacePID   int          `json:"namespace_pid,omitempty"`
}

type MachineNIC struct {
	NetworkID   string `json:"network_id"`
	NetworkName string `json:"network_name"`
	MAC         string `json:"mac"`
	IP          string `json:"ip,omitempty"`
}

type RuntimeNIC struct {
	NetworkID string `json:"network_id"`
	Tap       string `json:"tap"`
}

func (machine *Machine) SyncNICCompatibility() {
	machine.Network, machine.MAC, machine.IP = "", "", ""
	if len(machine.NICs) != 0 {
		machine.Network = machine.NICs[0].NetworkName
		machine.MAC = machine.NICs[0].MAC
		machine.IP = machine.NICs[0].IP
	}
}

func (runtime *Runtime) SyncNICCompatibility() {
	runtime.Tap = ""
	if len(runtime.NICs) != 0 {
		runtime.Tap = runtime.NICs[0].Tap
	}
}
