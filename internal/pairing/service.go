package pairing

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

const vxlanIPv6Overhead = 70

type Store interface {
	Dir() string
	NetworkPairForNetwork(string) (domain.NetworkPair, error)
	NetworkPair(string) (domain.NetworkPair, error)
	ListNetworkPairs() ([]domain.NetworkPair, error)
	AddNetworkPair(domain.NetworkPair) error
	UpdateNetworkPair(domain.NetworkPair) error
	RemoveNetworkPair(string) error
}

type Service struct {
	Store         Store
	Keys          KeyGenerator
	EndpointCheck EndpointAvailabilityChecker
	Now           func() time.Time
}

type OfferOptions struct {
	Endpoint   string
	ListenPort int
	MTU        int
}

type AcceptOptions struct {
	Endpoint            string
	ListenPort          int
	PersistentKeepalive int
}

func (s Service) Offer(network domain.Network, options OfferOptions) (domain.NetworkPair, Offer, error) {
	if options.ListenPort == 0 {
		options.ListenPort = 51820
	}
	if options.MTU == 0 {
		options.MTU = network.MTU + vxlanIPv6Overhead
	}
	if options.MTU > 65535 || network.MTU+vxlanIPv6Overhead > options.MTU {
		return domain.NetworkPair{}, Offer{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "network MTU is too large for the pair transport",
			Fields: []diagnostic.Field{
				{Label: "network", Value: network.Name},
				{Label: "network MTU", Value: strconv.Itoa(network.MTU)},
				{Label: "required WireGuard MTU", Value: strconv.Itoa(network.MTU + vxlanIPv6Overhead)},
			},
			Hint: "lower the network MTU before pairing it",
		}
	}
	if existing, pairErr := s.Store.NetworkPairForNetwork(network.ID); pairErr == nil {
		if existing.Role != domain.PairOfferer || existing.ExchangeState != domain.PairOfferPending {
			return domain.NetworkPair{}, Offer{}, networkAlreadyPaired(network.Name, existing.ID)
		}
		offer, err := offerFromPair(existing)
		if err != nil {
			return domain.NetworkPair{}, Offer{}, err
		}
		if options.Endpoint != "" && options.Endpoint != offer.Endpoint {
			return domain.NetworkPair{}, Offer{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "pending network pair offer uses a different endpoint", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "saved endpoint", Value: offer.Endpoint}, {Label: "requested endpoint", Value: options.Endpoint}}, Hint: fmt.Sprintf("cancel pair %s before changing endpoints", existing.ID)}
		}
		if options.ListenPort != offer.ListenPort || options.MTU != offer.WireGuardMTU {
			return domain.NetworkPair{}, Offer{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "pending network pair offer uses different transport settings", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}}, Hint: fmt.Sprintf("cancel pair %s before changing its listen port or MTU", existing.ID)}
		}
		return existing, offer, nil
	} else if !errors.Is(pairErr, identifier.ErrNotFound) {
		return domain.NetworkPair{}, Offer{}, pairErr
	}
	if s.EndpointCheck != nil {
		endpoint, err := netip.ParseAddrPort(options.Endpoint)
		if err != nil {
			return domain.NetworkPair{}, Offer{}, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "advertised endpoint is invalid",
				Fields: []diagnostic.Field{{Label: "received endpoint", Value: options.Endpoint}, {Label: "expected format", Value: "<numeric-IP>:<port>"}},
				Cause:  err,
			}
		}
		if err := s.EndpointCheck.Check(endpoint); err != nil {
			return domain.NetworkPair{}, Offer{}, endpointAvailabilityError(endpoint, err)
		}
	}
	pairID, err := identifier.New()
	if err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	vni := pairVNI(pairID)
	if err := s.ensureVNIAvailable(pairID, vni); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	keys := s.Keys
	if keys == nil {
		keys = X25519KeyGenerator{}
	}
	keyPair, err := keys.Generate()
	if err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	local, remote := pairAddresses(pairID, domain.PairOfferer)
	if err := s.ensureAddressesAvailable(pairID, local, remote); err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	keyPath, err := writePrivateKey(s.Store.Dir(), pairID, keyPair.Private)
	if err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	now := s.now()
	pair := domain.NetworkPair{
		ID: pairID, ProtocolVersion: 2, LocalNetworkID: network.ID, Role: domain.PairOfferer,
		PrivateKeyPath: keyPath, PublicKey: keyPair.Public, LocalAddress: local,
		RemoteAddress: remote, ListenPort: options.ListenPort, AdvertisedEndpoint: options.Endpoint,
		WireGuardMTU: options.MTU, InterfaceName: interfaceName(pairID),
		ExchangeState: domain.PairOfferPending, ApplyState: domain.PairNotApplied,
		Segments: []domain.PairSegment{{PairID: pairID, NetworkID: network.ID, NetworkName: network.Name,
			SegmentID: pairID, VNI: vni, Port: 4789, MTU: network.MTU}},
		CreatedAt: now, UpdatedAt: now,
	}
	offer, err := offerFromPair(pair)
	if err == nil {
		pair.OfferDigest, err = OfferHash(offer)
	}
	if err == nil {
		err = s.Store.AddNetworkPair(pair)
	}
	if err != nil {
		_ = removePrivateKey(keyPath)
		return domain.NetworkPair{}, Offer{}, err
	}
	return pair, offer, nil
}

func (s Service) Accept(network domain.Network, offer Offer, options AcceptOptions) (domain.NetworkPair, Response, error) {
	if network.ID == offer.Network.ID {
		return domain.NetworkPair{}, Response{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "a network cannot be paired with itself", Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "network ID", Value: network.ID}}, Hint: "use independently created networks on the two hosts"}
	}
	if network.MTU != offer.Network.MTU {
		return domain.NetworkPair{}, Response{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "network MTUs do not match",
			Fields: []diagnostic.Field{
				{Label: "local network", Value: network.Name}, {Label: "local MTU", Value: strconv.Itoa(network.MTU)},
				{Label: "offered network", Value: offer.Network.Name}, {Label: "offered MTU", Value: strconv.Itoa(offer.Network.MTU)},
			}, Hint: "configure both networks with the same MTU and create a new offer",
		}
	}
	if err := s.ensureVNIAvailable(offer.PairID, offer.Segment.VNI); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	digest, err := OfferHash(offer)
	if err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	if existing, pairErr := s.Store.NetworkPairForNetwork(network.ID); pairErr == nil {
		if existing.Role == domain.PairResponder && existing.ID == offer.PairID &&
			existing.RemoteNetworkID == offer.Network.ID && existing.RemotePublicKey == offer.PublicKey &&
			existing.OfferDigest == digest {
			return existing, Response{PairID: existing.ID, OfferHash: digest,
				Network: networkIdentity(network), PublicKey: existing.PublicKey,
				Endpoint: existing.AdvertisedEndpoint}, nil
		}
		return domain.NetworkPair{}, Response{}, networkAlreadyPaired(network.Name, existing.ID)
	} else if !errors.Is(pairErr, identifier.ErrNotFound) {
		return domain.NetworkPair{}, Response{}, pairErr
	}
	if options.ListenPort == 0 {
		if endpoint, parseErr := netip.ParseAddrPort(options.Endpoint); parseErr == nil {
			options.ListenPort = int(endpoint.Port())
		}
	}
	keys := s.Keys
	if keys == nil {
		keys = X25519KeyGenerator{}
	}
	keyPair, err := keys.Generate()
	if err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	local, remote := pairAddresses(offer.PairID, domain.PairResponder)
	if err := s.ensureAddressesAvailable(offer.PairID, local, remote); err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	keyPath, err := writePrivateKey(s.Store.Dir(), offer.PairID, keyPair.Private)
	if err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	now := s.now()
	pair := domain.NetworkPair{
		ID: offer.PairID, ProtocolVersion: 2, LocalNetworkID: network.ID, RemoteNetworkID: offer.Network.ID,
		RemoteNetworkName: offer.Network.Name, Role: domain.PairResponder,
		PrivateKeyPath: keyPath, PublicKey: keyPair.Public, RemotePublicKey: offer.PublicKey,
		LocalAddress: local, RemoteAddress: remote, ListenPort: options.ListenPort,
		AdvertisedEndpoint: options.Endpoint, RemoteEndpoint: offer.Endpoint,
		PersistentKeepalive: options.PersistentKeepalive, WireGuardMTU: offer.WireGuardMTU,
		InterfaceName: interfaceName(offer.PairID), ExchangeState: domain.PairConfigured,
		ApplyState: domain.PairNotApplied, OfferDigest: digest,
		Segments: []domain.PairSegment{{PairID: offer.PairID, NetworkID: network.ID,
			NetworkName: network.Name, SegmentID: offer.Segment.ID, VNI: offer.Segment.VNI,
			Port: offer.Segment.Port, MTU: offer.Segment.MTU}}, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.Store.AddNetworkPair(pair); err != nil {
		_ = removePrivateKey(keyPath)
		return domain.NetworkPair{}, Response{}, err
	}
	response := Response{PairID: pair.ID, OfferHash: digest, Network: networkIdentity(network),
		PublicKey: keyPair.Public, Endpoint: options.Endpoint}
	return pair, response, nil
}

func (s Service) Complete(network domain.Network, response Response) (domain.NetworkPair, error) {
	pair, err := s.Store.NetworkPair(response.PairID)
	if err != nil {
		return domain.NetworkPair{}, err
	}
	if pair.ProtocolVersion != 2 {
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "legacy stack pair cannot accept a network-pair response", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}}, Hint: "remove the legacy pair on both hosts, then create a new network pair"}
	}
	if pair.Role != domain.PairOfferer {
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair response cannot be completed on this host", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "local role", Value: string(pair.Role)}}, Hint: "complete the response on the host that created the offer"}
	}
	if pair.LocalNetworkID != network.ID {
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "pair response belongs to a different local network", Fields: []diagnostic.Field{{Label: "requested network", Value: network.Name}, {Label: "pair network", Value: pair.LocalNetworkName()}}, Hint: fmt.Sprintf("retry with network %q", pair.LocalNetworkName())}
	}
	if pair.OfferDigest != response.OfferHash {
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair response does not match the pending offer", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}}, Hint: "use the response produced from this pair's latest offer"}
	}
	if response.Network.MTU != network.MTU {
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network MTUs do not match", Fields: []diagnostic.Field{{Label: "local network", Value: network.Name}, {Label: "local MTU", Value: strconv.Itoa(network.MTU)}, {Label: "remote network", Value: response.Network.Name}, {Label: "remote MTU", Value: strconv.Itoa(response.Network.MTU)}}, Hint: "configure both networks with the same MTU and create a new offer"}
	}
	if pair.ExchangeState == domain.PairConfigured {
		if pair.RemoteNetworkID == response.Network.ID && pair.RemotePublicKey == response.PublicKey {
			return pair, nil
		}
		return domain.NetworkPair{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network pair is already configured with a different peer", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "local network", Value: network.Name}}, Hint: "remove the existing pair on both hosts before creating another one"}
	}
	pair.RemoteNetworkID = response.Network.ID
	pair.RemoteNetworkName = response.Network.Name
	pair.RemotePublicKey = response.PublicKey
	pair.RemoteEndpoint = response.Endpoint
	pair.ExchangeState = domain.PairConfigured
	pair.ApplyState = domain.PairNotApplied
	pair.UpdatedAt = s.now()
	if err := s.Store.UpdateNetworkPair(pair); err != nil {
		return domain.NetworkPair{}, err
	}
	return pair, nil
}

func (s Service) Cancel(pair domain.NetworkPair) error {
	if pair.ExchangeState != domain.PairOfferPending {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "configured network pair cannot be cancelled", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "exchange state", Value: string(pair.ExchangeState)}}, Hint: "use 'sudo vm network pair remove <pair>' to remove a configured pair"}
	}
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveNetworkPair(pair.ID)
}

func (s Service) Remove(pair domain.NetworkPair) error {
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveNetworkPair(pair.ID)
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Service) ensureAddressesAvailable(pairID, local, remote string) error {
	pairs, err := s.Store.ListNetworkPairs()
	if err != nil {
		return err
	}
	for _, pair := range pairs {
		if pair.ID == pairID {
			continue
		}
		if pair.LocalAddress == local || pair.LocalAddress == remote || pair.RemoteAddress == local || pair.RemoteAddress == remote {
			return fmt.Errorf("pair-private address collision with pair %s", pair.ID)
		}
	}
	return nil
}

func (s Service) ensureVNIAvailable(pairID string, vni int) error {
	pairs, err := s.Store.ListNetworkPairs()
	if err != nil {
		return err
	}
	for _, pair := range pairs {
		if pair.ID == pairID {
			continue
		}
		for _, segment := range pair.Segments {
			if segment.VNI == vni {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "derived VXLAN identifier is already in use", Fields: []diagnostic.Field{{Label: "conflicting pair", Value: pair.ID}, {Label: "VNI", Value: strconv.Itoa(vni)}}, Hint: "cancel this offer and create another one to derive a different VNI"}
			}
		}
	}
	return nil
}

func offerFromPair(pair domain.NetworkPair) (Offer, error) {
	if pair.ProtocolVersion != 2 || len(pair.Segments) != 1 || pair.LocalNetworkID == "" {
		return Offer{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "legacy stack pair cannot be resumed as a network pair", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}}, Hint: "remove the legacy pair on both hosts, then create a new network pair"}
	}
	segment := pair.Segments[0]
	return Offer{PairID: pair.ID,
		Network:   NetworkIdentity{ID: pair.LocalNetworkID, Name: segment.NetworkName, MTU: segment.MTU},
		PublicKey: pair.PublicKey, Endpoint: pair.AdvertisedEndpoint, ListenPort: pair.ListenPort,
		WireGuardMTU: pair.WireGuardMTU,
		Segment:      Segment{ID: segment.SegmentID, VNI: segment.VNI, MTU: segment.MTU, Port: segment.Port}}, nil
}

func networkIdentity(network domain.Network) NetworkIdentity {
	return NetworkIdentity{ID: network.ID, Name: network.Name, MTU: network.MTU}
}

func networkAlreadyPaired(network, pairID string) error {
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "network already belongs to a pair", Fields: []diagnostic.Field{{Label: "network", Value: network}, {Label: "network pair", Value: pairID}}, Hint: "remove the existing pair before pairing this network again"}
}

func pairVNI(pairID string) int {
	digest := sha256.Sum256([]byte("vni:" + pairID))
	vni := int(digest[0])<<16 | int(digest[1])<<8 | int(digest[2])
	if vni == 0 {
		return 1
	}
	return vni
}

func pairAddresses(pairID string, role domain.PairRole) (string, string) {
	digest := sha256.Sum256([]byte(pairID))
	bytes := digest[:14]
	bytes[13] &= 0xfe
	address := fmt.Sprintf("fd6d:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x",
		bytes[0], bytes[1], bytes[2], bytes[3], bytes[4], bytes[5], bytes[6], bytes[7],
		bytes[8], bytes[9], bytes[10], bytes[11], bytes[12], bytes[13])
	base := netip.MustParseAddr(address)
	offerer, responder := base.String()+"/127", base.Next().String()+"/127"
	if role == domain.PairResponder {
		return responder, offerer
	}
	return offerer, responder
}

func interfaceName(pairID string) string {
	return "vmp" + strings.ReplaceAll(pairID, "-", "")[:8]
}

func writePrivateKey(stateDir, pairID, key string) (string, error) {
	if stateDir == "" {
		return "", errors.New("state directory is empty")
	}
	pairRoot := filepath.Join(stateDir, "pairs")
	if err := secureDirectory(pairRoot); err != nil {
		return "", fmt.Errorf("create pair key directory: %w", err)
	}
	directory := filepath.Join(pairRoot, pairID)
	if err := secureDirectory(directory); err != nil {
		return "", fmt.Errorf("create pair key directory: %w", err)
	}
	path := filepath.Join(directory, "private.key")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create pair private key: %w", err)
	}
	if _, err = file.WriteString(key + "\n"); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("write pair private key: %w", err)
	}
	if err := restoreArtifactOwner(pairRoot, directory, path); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func secureDirectory(path string) error {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refuse non-directory pair state path %s", path)
	}
	return os.Chmod(path, 0o700)
}

func restoreArtifactOwner(paths ...string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	uid, uidErr := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, gidErr := strconv.Atoi(os.Getenv("SUDO_GID"))
	if uidErr != nil || gidErr != nil || uid <= 0 || gid < 0 {
		return nil
	}
	for _, path := range paths {
		if err := os.Chown(path, uid, gid); err != nil {
			return fmt.Errorf("restore pair key ownership: %w", err)
		}
	}
	return nil
}

func removePrivateKey(path string) error {
	if path == "" {
		return nil
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove pair private key: %w", err)
	}
	_ = os.Remove(filepath.Dir(path))
	return nil
}
