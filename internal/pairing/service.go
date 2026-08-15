package pairing

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmstack "github.com/awrenn/vm/internal/stack"
)

type Store interface {
	Dir() string
	StackDeploymentBySource(string) (domain.StackDeployment, error)
	AddStackDeployment(domain.StackDeployment) error
	StackPairForDeployment(string) (domain.StackPair, error)
	StackPair(string) (domain.StackPair, error)
	ListStackPairs() ([]domain.StackPair, error)
	AddStackPair(domain.StackPair) error
	UpdateStackPair(domain.StackPair) error
	RemoveStackPair(string) error
}

type Service struct {
	Store Store
	Keys  KeyGenerator
	Now   func() time.Time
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

func (s Service) Offer(config vmstack.Config, options OfferOptions) (domain.StackPair, Offer, error) {
	if options.ListenPort == 0 {
		options.ListenPort = 51820
	}
	if options.MTU == 0 {
		options.MTU = 1380
	}
	deployment, err := s.deployment(config)
	if err != nil {
		return domain.StackPair{}, Offer{}, err
	}
	if existing, pairErr := s.Store.StackPairForDeployment(deployment.ID); pairErr == nil {
		if existing.Role != domain.PairOfferer || existing.State != domain.PairPending {
			return domain.StackPair{}, Offer{}, errors.New("stack deployment already belongs to a pair")
		}
		offer := offerFromPair(existing)
		if options.Endpoint != "" && options.Endpoint != offer.Endpoint {
			return domain.StackPair{}, Offer{}, errors.New("pending offer uses a different advertised endpoint; cancel it before changing endpoints")
		}
		if options.ListenPort != offer.ListenPort || options.MTU != offer.WireGuardMTU {
			return domain.StackPair{}, Offer{}, errors.New("pending offer uses different listen-port or MTU settings; cancel it before changing them")
		}
		return existing, offer, nil
	} else if !errors.Is(pairErr, identifier.ErrNotFound) {
		return domain.StackPair{}, Offer{}, pairErr
	}
	pairID, err := identifier.New()
	if err != nil {
		return domain.StackPair{}, Offer{}, err
	}
	keys := s.Keys
	if keys == nil {
		keys = X25519KeyGenerator{}
	}
	keyPair, err := keys.Generate()
	if err != nil {
		return domain.StackPair{}, Offer{}, err
	}
	local, remote := pairAddresses(pairID, domain.PairOfferer)
	if err := s.ensureAddressesAvailable(pairID, local, remote); err != nil {
		return domain.StackPair{}, Offer{}, err
	}
	keyPath, err := writePrivateKey(s.Store.Dir(), pairID, keyPair.Private)
	if err != nil {
		return domain.StackPair{}, Offer{}, err
	}
	now := s.now()
	pair := domain.StackPair{
		ID: pairID, LocalDeploymentID: deployment.ID, Role: domain.PairOfferer,
		PrivateKeyPath: keyPath, PublicKey: keyPair.Public, LocalAddress: local,
		RemoteAddress: remote, ListenPort: options.ListenPort, AdvertisedEndpoint: options.Endpoint,
		WireGuardMTU: options.MTU, InterfaceName: interfaceName(pairID), State: domain.PairPending,
		OperationState: domain.PairReady, Segments: segmentsFromConfig(config), CreatedAt: now, UpdatedAt: now,
	}
	offer := offerFromPair(pair)
	pair.OfferDigest, err = OfferHash(offer)
	if err == nil {
		err = s.Store.AddStackPair(pair)
	}
	if err != nil {
		_ = removePrivateKey(keyPath)
		return domain.StackPair{}, Offer{}, err
	}
	return pair, offer, nil
}

func (s Service) Accept(config vmstack.Config, offer Offer, options AcceptOptions) (domain.StackPair, Response, error) {
	if err := matchSegments(config, offer.Segments); err != nil {
		return domain.StackPair{}, Response{}, err
	}
	deployment, err := s.deployment(config)
	if err != nil {
		return domain.StackPair{}, Response{}, err
	}
	if deployment.ID == offer.Deployment {
		return domain.StackPair{}, Response{}, errors.New("cannot pair a stack deployment with itself")
	}
	digest, err := OfferHash(offer)
	if err != nil {
		return domain.StackPair{}, Response{}, err
	}
	if existing, pairErr := s.Store.StackPairForDeployment(deployment.ID); pairErr == nil {
		if existing.Role == domain.PairResponder && existing.ID == offer.PairID &&
			existing.RemoteDeploymentID == offer.Deployment && existing.RemotePublicKey == offer.PublicKey &&
			existing.OfferDigest == digest {
			return existing, Response{PairID: existing.ID, OfferHash: digest, Deployment: deployment.ID,
				PublicKey: existing.PublicKey, Endpoint: existing.AdvertisedEndpoint}, nil
		}
		return domain.StackPair{}, Response{}, errors.New("stack deployment already belongs to a different pair")
	} else if !errors.Is(pairErr, identifier.ErrNotFound) {
		return domain.StackPair{}, Response{}, pairErr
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
		return domain.StackPair{}, Response{}, err
	}
	local, remote := pairAddresses(offer.PairID, domain.PairResponder)
	if err := s.ensureAddressesAvailable(offer.PairID, local, remote); err != nil {
		return domain.StackPair{}, Response{}, err
	}
	keyPath, err := writePrivateKey(s.Store.Dir(), offer.PairID, keyPair.Private)
	if err != nil {
		return domain.StackPair{}, Response{}, err
	}
	now := s.now()
	pair := domain.StackPair{
		ID: offer.PairID, LocalDeploymentID: deployment.ID, RemoteDeploymentID: offer.Deployment,
		Role: domain.PairResponder, PrivateKeyPath: keyPath, PublicKey: keyPair.Public,
		RemotePublicKey: offer.PublicKey, LocalAddress: local, RemoteAddress: remote,
		ListenPort: options.ListenPort, AdvertisedEndpoint: options.Endpoint, RemoteEndpoint: offer.Endpoint,
		PersistentKeepalive: options.PersistentKeepalive, WireGuardMTU: offer.WireGuardMTU,
		InterfaceName: interfaceName(offer.PairID), State: domain.PairPaired, OperationState: domain.PairReady,
		OfferDigest: digest, Segments: localSegments(config, offer.Segments), CreatedAt: now, UpdatedAt: now,
	}
	if err := s.Store.AddStackPair(pair); err != nil {
		_ = removePrivateKey(keyPath)
		return domain.StackPair{}, Response{}, err
	}
	response := Response{PairID: pair.ID, OfferHash: digest, Deployment: deployment.ID,
		PublicKey: keyPair.Public, Endpoint: options.Endpoint}
	return pair, response, nil
}

func (s Service) Complete(config vmstack.Config, response Response) (domain.StackPair, error) {
	pair, err := s.Store.StackPair(response.PairID)
	if err != nil {
		return domain.StackPair{}, err
	}
	if pair.Role != domain.PairOfferer {
		return domain.StackPair{}, errors.New("response belongs to a pair created by the responder")
	}
	deployment, err := s.Store.StackDeploymentBySource(config.Source)
	if err != nil {
		return domain.StackPair{}, fmt.Errorf("stack deployment has no pending offer: %w", err)
	}
	if deployment.ID != pair.LocalDeploymentID {
		return domain.StackPair{}, errors.New("response does not belong to this stack deployment")
	}
	if pair.OfferDigest != response.OfferHash {
		return domain.StackPair{}, errors.New("response does not bind the pending offer")
	}
	if pair.State == domain.PairPaired {
		if pair.RemoteDeploymentID == response.Deployment && pair.RemotePublicKey == response.PublicKey {
			return pair, nil
		}
		return domain.StackPair{}, errors.New("pair is already complete with a different peer")
	}
	pair.RemoteDeploymentID = response.Deployment
	pair.RemotePublicKey = response.PublicKey
	pair.RemoteEndpoint = response.Endpoint
	pair.State = domain.PairPaired
	pair.UpdatedAt = s.now()
	if err := s.Store.UpdateStackPair(pair); err != nil {
		return domain.StackPair{}, err
	}
	return pair, nil
}

func (s Service) Cancel(pair domain.StackPair) error {
	if pair.State != domain.PairPending {
		return errors.New("only a pending pair offer can be cancelled")
	}
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveStackPair(pair.ID)
}

func (s Service) Remove(pair domain.StackPair) error {
	if err := removePrivateKey(pair.PrivateKeyPath); err != nil {
		return err
	}
	return s.Store.RemoveStackPair(pair.ID)
}

func (s Service) deployment(config vmstack.Config) (domain.StackDeployment, error) {
	deployment, err := s.Store.StackDeploymentBySource(config.Source)
	if err == nil {
		return deployment, nil
	}
	if !errors.Is(err, identifier.ErrNotFound) {
		return domain.StackDeployment{}, err
	}
	id, err := identifier.New()
	if err != nil {
		return domain.StackDeployment{}, err
	}
	deployment = domain.StackDeployment{ID: id, StackName: config.Name, SourceIdentity: config.Source, CreatedAt: s.now()}
	if err := s.Store.AddStackDeployment(deployment); err != nil {
		return domain.StackDeployment{}, err
	}
	return deployment, nil
}

func (s Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s Service) ensureAddressesAvailable(pairID, local, remote string) error {
	pairs, err := s.Store.ListStackPairs()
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

func offerFromPair(pair domain.StackPair) Offer {
	segments := make([]Segment, 0, len(pair.Segments))
	for _, segment := range pair.Segments {
		segments = append(segments, Segment{ID: segment.SegmentID, VNI: segment.VNI, MTU: segment.MTU, Port: segment.Port})
	}
	return Offer{PairID: pair.ID, Deployment: pair.LocalDeploymentID, PublicKey: pair.PublicKey,
		Endpoint: pair.AdvertisedEndpoint, ListenPort: pair.ListenPort, WireGuardMTU: pair.WireGuardMTU, Segments: segments}
}

func segmentsFromConfig(config vmstack.Config) []domain.PairSegment {
	var segments []domain.PairSegment
	for name, network := range config.Networks {
		if network.CrossNode != nil {
			networkName := name
			if network.Name != "" {
				networkName = network.Name
			}
			segments = append(segments, domain.PairSegment{NetworkName: networkName, SegmentID: network.CrossNode.Segment,
				VNI: network.CrossNode.VNI, Port: network.CrossNode.Port, MTU: network.MTU})
		}
	}
	sort.Slice(segments, func(i, j int) bool { return segments[i].SegmentID < segments[j].SegmentID })
	return segments
}

func localSegments(config vmstack.Config, offered []Segment) []domain.PairSegment {
	byID := map[string]string{}
	for name, network := range config.Networks {
		if network.CrossNode != nil {
			networkName := name
			if network.Name != "" {
				networkName = network.Name
			}
			byID[network.CrossNode.Segment] = networkName
		}
	}
	segments := make([]domain.PairSegment, 0, len(offered))
	for _, segment := range offered {
		segments = append(segments, domain.PairSegment{NetworkName: byID[segment.ID], SegmentID: segment.ID,
			VNI: segment.VNI, Port: segment.Port, MTU: segment.MTU})
	}
	return segments
}

func matchSegments(config vmstack.Config, offered []Segment) error {
	local := map[string]Segment{}
	for _, segment := range segmentsFromConfig(config) {
		local[segment.SegmentID] = Segment{ID: segment.SegmentID, VNI: segment.VNI, MTU: segment.MTU, Port: segment.Port}
	}
	for _, segment := range offered {
		candidate, ok := local[segment.ID]
		if !ok {
			return fmt.Errorf("offer segment %s is not declared by the local stack", segment.ID)
		}
		if candidate != segment {
			return fmt.Errorf("offer segment %s disagrees with the local VNI, port, or MTU", segment.ID)
		}
	}
	return nil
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
