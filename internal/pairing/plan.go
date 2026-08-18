package pairing

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/mutation"
)

var ErrInvalidPlan = errors.New("invalid network pairing plan")

type Operation = mutation.Operation

const (
	OperationOffer     Operation = "offer"
	OperationAccept    Operation = "accept"
	OperationComplete  Operation = "complete"
	OperationReconcile Operation = "reconcile"
	OperationCancel    Operation = "cancel"
	OperationRemove    Operation = "remove"
)

type Step = mutation.Step

const (
	StepGeneratePrivateKey Step = "generate-pair-private-key"
	StepWritePrivateKey    Step = "write-pair-private-key"
	StepRegisterPair       Step = "register-network-pair"
	StepConfigurePeer      Step = "configure-network-pair-peer"
	StepRecordApplying     Step = "record-pair-applying"
	StepConvergeRuntime    Step = "converge-pair-runtime"
	StepRecordApplied      Step = "record-pair-applied"
	StepObserveRuntime     Step = "observe-pair-runtime"
	StepRemoveRuntime      Step = "remove-pair-runtime"
	StepRemovePrivateKey   Step = "remove-pair-private-key"
	StepRemovePair         Step = "remove-network-pair"
)

type ReconciliationPolicy = mutation.ReconciliationPolicy

const (
	ReconciliationNone        ReconciliationPolicy = "none"
	ReconciliationApplyPair   ReconciliationPolicy = "apply-pair-runtime"
	ReconciliationObservePair ReconciliationPolicy = "observe-pair-runtime"
)

type Compensation struct {
	FailureStep Step
	Steps       []Step
}

type Plan struct {
	valid          bool
	operation      Operation
	network        domain.Network
	pair           domain.NetworkPair
	before         domain.NetworkPair
	offer          Offer
	offerOptions   OfferOptions
	acceptOptions  AcceptOptions
	reuse          bool
	steps          []Step
	compensations  []Compensation
	reconciliation ReconciliationPolicy
}

func (p Plan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceNetworkPair, ID: p.pair.ID}
}

func (p Plan) Operation() Operation { return p.operation }
func (p Plan) Network() domain.Network {
	return p.network
}
func (p Plan) Pair() domain.NetworkPair {
	pair := p.pair
	pair.Segments = append([]domain.PairSegment(nil), pair.Segments...)
	return pair
}
func (p Plan) ReusesIdentity() bool { return p.reuse }
func (p Plan) Steps() []Step        { return append([]Step(nil), p.steps...) }
func (p Plan) Compensations() []Compensation {
	result := make([]Compensation, len(p.compensations))
	for i, compensation := range p.compensations {
		result[i] = compensation
		result[i].Steps = append([]Step(nil), compensation.Steps...)
	}
	return result
}
func (p Plan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (s PairingService) PlanOffer(ctx context.Context, network domain.Network, options OfferOptions) (Plan, error) {
	if err := s.validateStore(network); err != nil {
		return Plan{}, err
	}
	if options.ListenPort == 0 {
		options.ListenPort = 51820
	}
	if options.MTU == 0 {
		options.MTU = network.MTU + vxlanIPv6Overhead
	}
	if err := validatePairMTU(network, options.MTU); err != nil {
		return Plan{}, err
	}
	if _, err := parseAdvertisedEndpoint(options.Endpoint); err != nil {
		return Plan{}, err
	}
	if existing, err := s.Store.NetworkPairForNetwork(ctx, network.ID); err == nil {
		offer, err := validateExistingOffer(network, existing, options)
		if err != nil {
			return Plan{}, err
		}
		return Plan{
			valid: true, operation: OperationOffer, network: network, pair: existing, before: existing,
			offer: offer, offerOptions: options, reuse: true, reconciliation: ReconciliationNone,
		}, nil
	} else if !errors.Is(err, identifier.ErrNotFound) {
		return Plan{}, err
	}
	if err := s.checkAdvertisedEndpoint(options.Endpoint); err != nil {
		return Plan{}, err
	}
	newID := s.NewID
	if newID == nil {
		newID = identifier.New
	}
	pairID, err := newID()
	if err != nil {
		return Plan{}, err
	}
	vni := pairVNI(pairID)
	if err := s.ensureVNIAvailable(ctx, pairID, vni); err != nil {
		return Plan{}, err
	}
	local, remote := pairAddresses(pairID, domain.PairOfferer)
	if err := s.ensureAddressesAvailable(ctx, pairID, local, remote); err != nil {
		return Plan{}, err
	}
	pair := domain.NetworkPair{
		ID: pairID, ProtocolVersion: 2, LocalNetworkID: network.ID, Role: domain.PairOfferer,
		LocalAddress: local, RemoteAddress: remote, ListenPort: options.ListenPort,
		AdvertisedEndpoint: options.Endpoint, WireGuardMTU: options.MTU,
		InterfaceName: interfaceName(pairID), ExchangeState: domain.PairOfferPending,
		ApplyState: domain.PairNotApplied,
		Segments: []domain.PairSegment{{PairID: pairID, NetworkID: network.ID, NetworkName: network.Name,
			SegmentID: pairID, VNI: vni, Port: 4789, MTU: network.MTU}},
	}
	return Plan{
		valid: true, operation: OperationOffer, network: network, pair: pair, offerOptions: options,
		steps:          []Step{StepGeneratePrivateKey, StepWritePrivateKey, StepRegisterPair},
		compensations:  []Compensation{{FailureStep: StepRegisterPair, Steps: []Step{StepRemovePrivateKey}}},
		reconciliation: ReconciliationNone,
	}, nil
}

func (s PairingService) ApplyOffer(ctx context.Context, plan Plan) (domain.NetworkPair, Offer, error) {
	if err := s.validatePlan(plan, OperationOffer); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	if err := s.validatePairSnapshot(ctx, plan); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	if plan.reuse {
		return plan.before, plan.offer, nil
	}
	if err := s.checkAdvertisedEndpoint(plan.offerOptions.Endpoint); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	segment := plan.pair.Segments[0]
	if err := s.ensureVNIAvailable(ctx, plan.pair.ID, segment.VNI); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	if err := s.ensureAddressesAvailable(ctx, plan.pair.ID, plan.pair.LocalAddress, plan.pair.RemoteAddress); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	pair, err := s.materializePair(plan.pair)
	if err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	offer, err := offerFromPair(pair)
	if err == nil {
		pair.OfferDigest, err = OfferHash(offer)
	}
	if err == nil {
		err = s.Store.AddNetworkPair(ctx, pair)
	}
	if err != nil {
		return domain.NetworkPair{}, Offer{}, s.cleanupUnregisteredPair(pair, err)
	}
	return pair, offer, nil
}

func (s PairingService) PlanAccept(ctx context.Context, network domain.Network, offer Offer, options AcceptOptions) (Plan, error) {
	if err := s.validateStore(network); err != nil {
		return Plan{}, err
	}
	if err := ValidateOffer(offer); err != nil {
		return Plan{}, invalidExchangeMaterial("offer", err)
	}
	var err error
	options, err = normalizeAcceptOptions(options)
	if err != nil {
		return Plan{}, err
	}
	if network.ID == offer.Network.ID {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "a network cannot be paired with itself", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "network ID", Value: network.ID}}, Hint: "use independently created networks on the two hosts"}
	}
	if network.MTU != offer.Network.MTU {
		return Plan{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "network MTUs do not match",
			Fields: []diagnostic.Field{
				{Label: "local network", Value: network.Name}, {Label: "local MTU", Value: strconv.Itoa(network.MTU)},
				{Label: "offered network", Value: offer.Network.Name}, {Label: "offered MTU", Value: strconv.Itoa(offer.Network.MTU)},
			}, Hint: "configure both networks with the same MTU and create a new offer",
		}
	}
	if err := s.ensureVNIAvailable(ctx, offer.PairID, offer.Segment.VNI); err != nil {
		return Plan{}, err
	}
	digest, err := OfferHash(offer)
	if err != nil {
		return Plan{}, err
	}
	if existing, err := s.Store.NetworkPairForNetwork(ctx, network.ID); err == nil {
		if existing.Role == domain.PairResponder && existing.ID == offer.PairID &&
			existing.RemoteNetworkID == offer.Network.ID && existing.RemotePublicKey == offer.PublicKey &&
			existing.OfferDigest == digest {
			if err := validateExistingAccept(existing, options); err != nil {
				return Plan{}, err
			}
			return Plan{
				valid: true, operation: OperationAccept, network: network, pair: existing, before: existing,
				offer: offer, acceptOptions: options, reuse: true, reconciliation: ReconciliationApplyPair,
			}, nil
		}
		return Plan{}, networkAlreadyPaired(network.Name, existing.ID)
	} else if !errors.Is(err, identifier.ErrNotFound) {
		return Plan{}, err
	}
	if options.Endpoint != "" {
		if err := s.checkAdvertisedEndpoint(options.Endpoint); err != nil {
			return Plan{}, err
		}
	}
	local, remote := pairAddresses(offer.PairID, domain.PairResponder)
	if err := s.ensureAddressesAvailable(ctx, offer.PairID, local, remote); err != nil {
		return Plan{}, err
	}
	pair := domain.NetworkPair{
		ID: offer.PairID, ProtocolVersion: 2, LocalNetworkID: network.ID, RemoteNetworkID: offer.Network.ID,
		RemoteNetworkName: offer.Network.Name, Role: domain.PairResponder,
		RemotePublicKey: offer.PublicKey, LocalAddress: local, RemoteAddress: remote,
		ListenPort: options.ListenPort, AdvertisedEndpoint: options.Endpoint, RemoteEndpoint: offer.Endpoint,
		PersistentKeepalive: options.PersistentKeepalive, WireGuardMTU: offer.WireGuardMTU,
		InterfaceName: interfaceName(offer.PairID), ExchangeState: domain.PairConfigured,
		ApplyState: domain.PairNotApplied, OfferDigest: digest,
		Segments: []domain.PairSegment{{PairID: offer.PairID, NetworkID: network.ID,
			NetworkName: network.Name, SegmentID: offer.Segment.ID, VNI: offer.Segment.VNI,
			Port: offer.Segment.Port, MTU: offer.Segment.MTU}},
	}
	return Plan{
		valid: true, operation: OperationAccept, network: network, pair: pair,
		offer: offer, acceptOptions: options,
		steps:          []Step{StepGeneratePrivateKey, StepWritePrivateKey, StepRegisterPair},
		compensations:  []Compensation{{FailureStep: StepRegisterPair, Steps: []Step{StepRemovePrivateKey}}},
		reconciliation: ReconciliationApplyPair,
	}, nil
}

func (s PairingService) ApplyAccept(ctx context.Context, plan Plan) (domain.NetworkPair, Response, error) {
	if err := s.validatePlan(plan, OperationAccept); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	if err := s.validatePairSnapshot(ctx, plan); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	if plan.reuse {
		pair := plan.before
		return pair, Response{
			PairID: pair.ID, OfferHash: pair.OfferDigest, Network: networkIdentity(plan.network),
			PublicKey: pair.PublicKey, Endpoint: pair.AdvertisedEndpoint,
		}, nil
	}
	if plan.acceptOptions.Endpoint != "" {
		if err := s.checkAdvertisedEndpoint(plan.acceptOptions.Endpoint); err != nil {
			return domain.NetworkPair{}, Response{}, err
		}
	}
	segment := plan.pair.Segments[0]
	if err := s.ensureVNIAvailable(ctx, plan.pair.ID, segment.VNI); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	if err := s.ensureAddressesAvailable(ctx, plan.pair.ID, plan.pair.LocalAddress, plan.pair.RemoteAddress); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	pair, err := s.materializePair(plan.pair)
	if err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	if err := s.Store.AddNetworkPair(ctx, pair); err != nil {
		return domain.NetworkPair{}, Response{}, s.cleanupUnregisteredPair(pair, err)
	}
	return pair, Response{
		PairID: pair.ID, OfferHash: pair.OfferDigest, Network: networkIdentity(plan.network),
		PublicKey: pair.PublicKey, Endpoint: pair.AdvertisedEndpoint,
	}, nil
}

func (s PairingService) PlanComplete(ctx context.Context, network domain.Network, response Response) (Plan, error) {
	if err := s.validateStore(network); err != nil {
		return Plan{}, err
	}
	if err := ValidateResponse(response); err != nil {
		return Plan{}, invalidExchangeMaterial("response", err)
	}
	pair, err := s.Store.NetworkPair(ctx, response.PairID)
	if err != nil {
		return Plan{}, err
	}
	if pair.ProtocolVersion != 2 {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "legacy stack pair cannot accept a network-pair response", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}}, Hint: "remove the legacy pair on both hosts, then create a new network pair"}
	}
	if pair.Role != domain.PairOfferer {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair response cannot be completed on this host", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "local role", Value: string(pair.Role)}}, Hint: "complete the response on the host that created the offer"}
	}
	if pair.LocalNetworkID != network.ID {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "pair response belongs to a different local network", Fields: []diagnostic.Field{{Label: "requested network", Value: network.Name}, {Label: "pair network", Value: pair.LocalNetworkName()}}, Hint: fmt.Sprintf("retry with network %q", pair.LocalNetworkName())}
	}
	if pair.OfferDigest != response.OfferHash {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair response does not match the pending offer", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}}, Hint: "use the response produced from this pair's latest offer"}
	}
	if response.Network.MTU != network.MTU {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network MTUs do not match", Fields: []diagnostic.Field{{Label: "local network", Value: network.Name}, {Label: "local MTU", Value: strconv.Itoa(network.MTU)}, {Label: "remote network", Value: response.Network.Name}, {Label: "remote MTU", Value: strconv.Itoa(response.Network.MTU)}}, Hint: "configure both networks with the same MTU and create a new offer"}
	}
	plan := Plan{
		valid: true, operation: OperationComplete, network: network, pair: pair, before: pair,
		reconciliation: ReconciliationApplyPair,
	}
	if pair.ExchangeState == domain.PairConfigured {
		if pair.RemoteNetworkID == response.Network.ID && pair.RemoteNetworkName == response.Network.Name &&
			pair.RemotePublicKey == response.PublicKey && pair.RemoteEndpoint == response.Endpoint {
			plan.reuse = true
			return plan, nil
		}
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair is already configured with a different peer", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "local network", Value: network.Name}}, Hint: "remove the existing pair on both hosts before creating another one"}
	}
	pair.RemoteNetworkID = response.Network.ID
	pair.RemoteNetworkName = response.Network.Name
	pair.RemotePublicKey = response.PublicKey
	pair.RemoteEndpoint = response.Endpoint
	pair.ExchangeState = domain.PairConfigured
	pair.ApplyState = domain.PairNotApplied
	plan.pair = pair
	plan.steps = []Step{StepConfigurePeer}
	return plan, nil
}

func (s PairingService) ApplyComplete(ctx context.Context, plan Plan) (domain.NetworkPair, error) {
	if err := s.validatePlan(plan, OperationComplete); err != nil {
		return domain.NetworkPair{}, err
	}
	if err := s.validateExistingSnapshot(ctx, plan); err != nil {
		return domain.NetworkPair{}, err
	}
	if plan.reuse {
		return plan.before, nil
	}
	pair := plan.pair
	pair.UpdatedAt = s.now()
	if err := s.Store.UpdateNetworkPair(ctx, pair); err != nil {
		return domain.NetworkPair{}, err
	}
	return pair, nil
}

func (s PairingService) PlanReconcile(ctx context.Context, target string) (Plan, error) {
	if s.Store == nil {
		return Plan{}, invalidPlan("network pair store is unavailable")
	}
	pair, err := s.Store.NetworkPair(ctx, target)
	if err != nil {
		return Plan{}, err
	}
	if err := validateReconcilePair(pair); err != nil {
		return Plan{}, err
	}
	if s.Runtime == nil {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "network pair runtime is unavailable", Fields: []diagnostic.Field{{Label: "required runtime", Value: "WireGuard"}}}
	}
	return Plan{
		valid: true, operation: OperationReconcile, pair: pair, before: pair,
		steps:          []Step{StepRecordApplying, StepConvergeRuntime, StepRecordApplied, StepObserveRuntime},
		reconciliation: ReconciliationObservePair,
	}, nil
}

func (s PairingService) ApplyReconcile(ctx context.Context, plan Plan) (domain.NetworkPair, error) {
	if err := s.validatePlan(plan, OperationReconcile); err != nil {
		return domain.NetworkPair{}, err
	}
	if s.Runtime == nil {
		return domain.NetworkPair{}, invalidPlan("network pair runtime is unavailable")
	}
	if err := s.validateExistingSnapshot(ctx, plan); err != nil {
		return domain.NetworkPair{}, err
	}
	if err := s.Runtime.Reconcile(ctx, plan.pair); err != nil {
		return domain.NetworkPair{}, err
	}
	current, err := s.Store.NetworkPair(ctx, plan.pair.ID)
	if err != nil {
		return domain.NetworkPair{}, err
	}
	return current, nil
}

func (s PairingService) PlanCancel(ctx context.Context, target string) (Plan, error) {
	if s.Store == nil {
		return Plan{}, invalidPlan("network pair store is unavailable")
	}
	pair, err := s.Store.NetworkPair(ctx, target)
	if err != nil {
		return Plan{}, err
	}
	if pair.ExchangeState != domain.PairOfferPending {
		return Plan{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "configured network pair cannot be cancelled", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "exchange state", Value: string(pair.ExchangeState)}}, Hint: "use 'sudo vm network pair remove <pair>' to remove a configured pair"}
	}
	return Plan{
		valid: true, operation: OperationCancel, pair: pair, before: pair,
		steps: []Step{StepRemovePrivateKey, StepRemovePair}, reconciliation: ReconciliationNone,
	}, nil
}

func (s PairingService) ApplyCancel(ctx context.Context, plan Plan) error {
	if err := s.validatePlan(plan, OperationCancel); err != nil {
		return err
	}
	if err := s.validateExistingSnapshot(ctx, plan); err != nil {
		return err
	}
	return s.cancel(ctx, plan.pair)
}

func (s PairingService) PlanRemove(ctx context.Context, target string) (Plan, error) {
	if s.Store == nil {
		return Plan{}, invalidPlan("network pair store is unavailable")
	}
	pair, err := s.Store.NetworkPair(ctx, target)
	if err != nil {
		return Plan{}, err
	}
	steps := []Step{}
	if pair.ExchangeState != domain.PairOfferPending && s.Runtime == nil {
		return Plan{}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "network pair runtime is unavailable",
			Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "required runtime", Value: "WireGuard"}},
			Hint:   "retry where the network pair runtime is available",
		}
	}
	if pair.ExchangeState != domain.PairOfferPending {
		steps = append(steps, StepRemoveRuntime)
	}
	steps = append(steps, StepRemovePrivateKey, StepRemovePair)
	return Plan{
		valid: true, operation: OperationRemove, pair: pair, before: pair,
		steps: steps, reconciliation: ReconciliationNone,
	}, nil
}

func (s PairingService) ApplyRemove(ctx context.Context, plan Plan) error {
	if err := s.validatePlan(plan, OperationRemove); err != nil {
		return err
	}
	if err := s.validateExistingSnapshot(ctx, plan); err != nil {
		return err
	}
	if plan.pair.ExchangeState != domain.PairOfferPending {
		if s.Runtime == nil {
			return invalidPlan("network pair runtime is unavailable")
		}
		if err := s.Runtime.Remove(ctx, plan.pair); err != nil {
			return err
		}
	}
	return s.remove(ctx, plan.pair)
}
