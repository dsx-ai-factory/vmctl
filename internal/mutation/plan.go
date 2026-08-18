// Package mutation defines the small contracts shared by resource-specific
// mutation services. It deliberately does not define a universal executor:
// resolving, planning, applying, and reconciling remain resource-specific.
package mutation

type ResourceKind string

const (
	ResourceMachine     ResourceKind = "machine"
	ResourceStack       ResourceKind = "stack"
	ResourceNetwork     ResourceKind = "network"
	ResourceNetworkPair ResourceKind = "network-pair"
	ResourceImage       ResourceKind = "image"
)

type ResourceRef struct {
	Kind ResourceKind
	ID   string
}

type Operation string
type Step string
type ReconciliationPolicy string

// Plan is the read-only view shared by lifecycle tooling. Concrete resource
// plans retain their typed targets, prerequisites, compensation, and apply
// inputs; this interface is not an execution or serialization boundary.
type Plan interface {
	Resource() ResourceRef
	Operation() Operation
	Steps() []Step
	Reconciliation() ReconciliationPolicy
}
