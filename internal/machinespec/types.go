package machinespec

import "github.com/awrenn/vm/internal/domain"

type Source string

const (
	SourcePlatform Source = "platform"
	SourceImage    Source = "image"
	SourceProfile  Source = "profile"
	SourceStack    Source = "stack"
	SourceCommand  Source = "command"
)

type Field string

const (
	FieldIdentity          Field = "identity"
	FieldStack             Field = "stack"
	FieldImage             Field = "image"
	FieldProfile           Field = "profile"
	FieldProfileDefinition Field = "profile-definition"
	FieldArch              Field = "architecture"
	FieldMachineType       Field = "machine-type"
	FieldCPUModel          Field = "cpu-model"
	FieldCPUs              Field = "cpus"
	FieldMemory            Field = "memory"
	FieldNICModel          Field = "nic-model"
	FieldFirmware          Field = "firmware"
	FieldNICs              Field = "nics"
	FieldAllowEgress       Field = "allow-egress"
	FieldPublications      Field = "publications"
	FieldEnvironment       Field = "environment"
	FieldBootOnceNetwork   Field = "boot-once-network"
	FieldVsockCID          Field = "vsock-cid"
	FieldSSHUser           Field = "ssh-user"
	FieldProbes            Field = "probes"
)

type ProfileNIC struct {
	Role     string
	Optional bool
}

type ProfileDefaults struct {
	Name             string
	Protocol         int
	DefinitionDigest string
	Arch             string
	MachineType      string
	CPUModel         string
	CPUs             int
	MemoryMiB        int
	NICModel         string
	Firmware         string
	NICs             []ProfileNIC
	AllowEgress      bool
	Environment      map[string]string
}

type Overrides struct {
	Arch          string
	CPUs          int
	MemoryMiB     int
	AllowEgress   bool
	Environment   map[string]string
	ProbeOverride *domain.ProbeOverride
	Source        Source
}

type Input struct {
	ID       string
	Name     string
	Stack    string
	Source   Source
	VsockCID uint32

	Image         *domain.Image
	ImageSource   Source
	Profile       *ProfileDefaults
	ProfileSource Source

	NICs         []domain.MachineNIC
	Publications []domain.PortPublication
	Overrides    Overrides
}

type ImageIdentity struct {
	ID   string
	Tag  string
	Hash string
}

type ProfileIdentity struct {
	Name             string
	Protocol         int
	DefinitionDigest string
}

type Provenance struct {
	Fields      map[Field]Source
	Environment map[string]Source
}

type ResolvedMachineSpec struct {
	ID    string
	Name  string
	Stack string

	Image   ImageIdentity
	Profile ProfileIdentity

	Arch        string
	MachineType string
	CPUModel    string
	CPUs        int
	MemoryMiB   int
	NICModel    string
	Firmware    string

	NICs         []domain.MachineNIC
	AllowEgress  bool
	Publications []domain.PortPublication
	Environment  map[string]string

	BootOnceNetwork bool
	VsockCID        uint32
	SSHUser         string
	ImageProbes     *domain.ProbeRegistration
	ProbeOverride   *domain.ProbeOverride
	Probes          *domain.ProbeRegistration

	Provenance Provenance
}
