package pairing

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
)

const vxlanIPv6Overhead = 70

type Store interface {
	Dir() string
	NetworkPairForNetwork(context.Context, string) (domain.NetworkPair, error)
	NetworkPair(context.Context, string) (domain.NetworkPair, error)
	ListNetworkPairs(context.Context) ([]domain.NetworkPair, error)
	AddNetworkPair(context.Context, domain.NetworkPair) error
	UpdateNetworkPair(context.Context, domain.NetworkPair) error
	RemoveNetworkPair(context.Context, string) error
}

type PairingService struct {
	Store         Store
	Keys          KeyGenerator
	EndpointCheck EndpointAvailabilityChecker
	Runtime       Runtime
	NewID         func() (string, error)
	Now           func() time.Time

	ReconcileTimeout time.Duration
	ObserveTimeout   time.Duration
}

func NewService(store Store, runtime Runtime) PairingService {
	return PairingService{
		Store: store, Runtime: runtime,
		ReconcileTimeout: defaultPairReconcileTimeout, ObserveTimeout: defaultPairObserveTimeout,
	}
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

func (s PairingService) Offer(ctx context.Context, network domain.Network, options OfferOptions) (domain.NetworkPair, Offer, error) {
	change, err := s.prepareOffer(ctx, network, options)
	if err != nil {
		return domain.NetworkPair{}, Offer{}, err
	}
	return s.executeOffer(ctx, change)
}

func (s PairingService) Accept(ctx context.Context, network domain.Network, offer Offer, options AcceptOptions) (domain.NetworkPair, Response, error) {
	change, err := s.prepareAccept(ctx, network, offer, options)
	if err != nil {
		return domain.NetworkPair{}, Response{}, err
	}
	return s.executeAccept(ctx, change)
}

func (s PairingService) materializePair(pair domain.NetworkPair) (domain.NetworkPair, error) {
	keys := s.Keys
	if keys == nil {
		keys = X25519KeyGenerator{}
	}
	keyPair, err := keys.Generate()
	if err != nil {
		return domain.NetworkPair{}, err
	}
	keyPath, err := writePrivateKey(s.Store.Dir(), pair.ID, keyPair.Private)
	if err != nil {
		return domain.NetworkPair{}, err
	}
	now := s.now()
	pair.PrivateKeyPath = keyPath
	pair.PublicKey = keyPair.Public
	pair.CreatedAt = now
	pair.UpdatedAt = now
	return pair, nil
}

func (s PairingService) cleanupUnregisteredPair(pair domain.NetworkPair, cause error) error {
	if cleanupErr := removePrivateKey(pair.PrivateKeyPath); cleanupErr != nil {
		return pairRegistrationCompensationError(pair.ID, cause, cleanupErr)
	}
	return cause
}

func (s PairingService) Complete(ctx context.Context, network domain.Network, response Response) (domain.NetworkPair, error) {
	change, err := s.prepareComplete(ctx, network, response)
	if err != nil {
		return domain.NetworkPair{}, err
	}
	return s.executeComplete(ctx, change)
}

func (s PairingService) Cancel(ctx context.Context, pair domain.NetworkPair) error {
	change, err := s.prepareCancel(ctx, pair.ID)
	if err != nil {
		return err
	}
	return s.executeCancel(ctx, change)
}

func (s PairingService) cancel(ctx context.Context, pair domain.NetworkPair) error {
	if pair.ExchangeState != domain.PairOfferPending {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "configured network pair cannot be cancelled", Fields: []diagnostic.Field{{Label: "pair", Value: pair.ID}, {Label: "exchange state", Value: string(pair.ExchangeState)}}, Hint: "use 'sudo vm network pair remove <pair>' to remove a configured pair"}
	}
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveNetworkPair(ctx, pair.ID)
}

func (s PairingService) Remove(ctx context.Context, pair domain.NetworkPair) error {
	change, err := s.prepareRemove(ctx, pair.ID)
	if err != nil {
		return err
	}
	return s.executeRemove(ctx, change)
}

func (s PairingService) remove(ctx context.Context, pair domain.NetworkPair) error {
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveNetworkPair(ctx, pair.ID)
}

func (s PairingService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s PairingService) ensureAddressesAvailable(ctx context.Context, pairID, local, remote string) error {
	pairs, err := s.Store.ListNetworkPairs(ctx)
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

func (s PairingService) ensureVNIAvailable(ctx context.Context, pairID string, vni int) error {
	pairs, err := s.Store.ListNetworkPairs(ctx)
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
		primary := fmt.Errorf("write pair private key: %w", err)
		return "", diagnostic.WithRelated(primary, removePrivateKeyFile(path))
	}
	if err := restoreArtifactOwner(pairRoot, directory, path); err != nil {
		return "", diagnostic.WithRelated(err, removePrivateKeyFile(path))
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
	if err := removePrivateKeyFile(path); err != nil {
		return err
	}
	if err := os.Remove(filepath.Dir(path)); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTEMPTY) {
		return fmt.Errorf("remove pair private key directory: %w", err)
	}
	return nil
}

func removePrivateKeyFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove pair private key: %w", err)
	}
	return nil
}
