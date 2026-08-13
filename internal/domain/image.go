package domain

import "time"

type Image struct {
	ID              string             `json:"id"`
	Tag             string             `json:"tag"`
	DiskPath        string             `json:"disk_path"`
	Format          string             `json:"format"`
	Arch            string             `json:"arch"`
	CPUs            int                `json:"cpus"`
	MemoryMiB       int                `json:"memory_mib"`
	BootOnceNetwork bool               `json:"boot_once_network,omitempty"`
	SSHUser         string             `json:"ssh_user,omitempty"`
	Probes          *ProbeRegistration `json:"probes,omitempty"`
	CreatedAt       time.Time          `json:"created_at"`
}
