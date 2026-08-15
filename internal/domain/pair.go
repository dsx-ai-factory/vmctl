package domain

import "time"

type StackDeployment struct {
	ID             string    `json:"id"`
	StackName      string    `json:"stack_name"`
	SourceIdentity string    `json:"source_identity"`
	CreatedAt      time.Time `json:"created_at"`
}

type PairRole string

const (
	PairOfferer   PairRole = "offerer"
	PairResponder PairRole = "responder"
)

type PairState string

const (
	PairPending PairState = "pending"
	PairPaired  PairState = "paired"
)

type PairOperationState string

const (
	PairReady    PairOperationState = "ready"
	PairApplying PairOperationState = "applying"
)

type PairSegment struct {
	PairID      string `json:"pair_id"`
	NetworkName string `json:"network_name"`
	SegmentID   string `json:"segment_id"`
	VNI         int    `json:"vni"`
	Port        int    `json:"port"`
	MTU         int    `json:"mtu"`
}

type StackPair struct {
	ID                  string             `json:"id"`
	LocalDeploymentID   string             `json:"local_deployment_id"`
	RemoteDeploymentID  string             `json:"remote_deployment_id,omitempty"`
	Role                PairRole           `json:"role"`
	PrivateKeyPath      string             `json:"-"`
	PublicKey           string             `json:"public_key"`
	RemotePublicKey     string             `json:"remote_public_key,omitempty"`
	LocalAddress        string             `json:"local_address"`
	RemoteAddress       string             `json:"remote_address"`
	ListenPort          int                `json:"listen_port"`
	AdvertisedEndpoint  string             `json:"advertised_endpoint,omitempty"`
	RemoteEndpoint      string             `json:"remote_endpoint,omitempty"`
	PersistentKeepalive int                `json:"persistent_keepalive_seconds,omitempty"`
	WireGuardMTU        int                `json:"wireguard_mtu"`
	InterfaceName       string             `json:"interface_name"`
	NamespacePID        int                `json:"namespace_pid,omitempty"`
	State               PairState          `json:"state"`
	OperationState      PairOperationState `json:"operation_state"`
	OfferDigest         string             `json:"offer_digest"`
	Segments            []PairSegment      `json:"segments,omitempty"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
}
