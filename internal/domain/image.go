package domain

import "time"

type Image struct {
	ID                      string             `json:"id"`
	Tag                     string             `json:"tag"`
	Hash                    string             `json:"hash"`
	Version                 int64              `json:"version"`
	Current                 bool               `json:"current"`
	DiskPath                string             `json:"disk_path"`
	Format                  string             `json:"format"`
	Arch                    string             `json:"arch"`
	CPUs                    int                `json:"cpus"`
	MemoryMiB               int                `json:"memory_mib"`
	BootOnceNetwork         bool               `json:"boot_once_network,omitempty"`
	SSHUser                 string             `json:"ssh_user,omitempty"`
	Probes                  *ProbeRegistration `json:"probes,omitempty"`
	SizeBytes               int64              `json:"size_bytes,omitempty"`
	ContentDigest           string             `json:"content_digest,omitempty"`
	Managed                 bool               `json:"managed"`
	IdentityVersion         int                `json:"identity_version,omitempty"`
	ProfileSuite            string             `json:"profile_suite,omitempty"`
	ProfileName             string             `json:"profile_name,omitempty"`
	ProfileProtocol         int                `json:"profile_protocol,omitempty"`
	ProfileDefinitionDigest string             `json:"profile_definition_digest,omitempty"`
	ProfileBuildDigest      string             `json:"profile_build_digest,omitempty"`
	CreatedAt               time.Time          `json:"created_at"`
}
