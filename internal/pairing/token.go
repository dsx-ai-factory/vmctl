package pairing

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	OfferPrefix    = "vmp1o:"
	ResponsePrefix = "vmp1r:"
	maxPayloadSize = 16 * 1024
	maxSegments    = 64
)

type Segment struct {
	ID   string `json:"segment_id"`
	VNI  int    `json:"vni"`
	MTU  int    `json:"mtu"`
	Port int    `json:"port"`
}

type Offer struct {
	PairID       string    `json:"pair_id" yaml:"-"`
	Deployment   string    `json:"deployment_id" yaml:"-"`
	PublicKey    string    `json:"public_key" yaml:"-"`
	Endpoint     string    `json:"advertised_endpoint" yaml:"-"`
	ListenPort   int       `json:"listen_port" yaml:"-"`
	WireGuardMTU int       `json:"wireguard_mtu" yaml:"-"`
	Segments     []Segment `json:"segments,omitempty" yaml:"-"`
}

type Response struct {
	PairID     string `json:"pair_id" yaml:"-"`
	OfferHash  string `json:"offer_hash" yaml:"-"`
	Deployment string `json:"deployment_id" yaml:"-"`
	PublicKey  string `json:"public_key" yaml:"-"`
	Endpoint   string `json:"advertised_endpoint,omitempty" yaml:"-"`
}

type compactOffer struct {
	PairID       string  `yaml:"p"`
	Deployment   string  `yaml:"d"`
	PublicKey    string  `yaml:"k"`
	Endpoint     string  `yaml:"e"`
	ListenPort   int     `yaml:"l,omitempty"`
	WireGuardMTU int     `yaml:"w"`
	Segments     [][]any `yaml:"s,omitempty"`
}

type compactResponse struct {
	PairID     string `yaml:"p"`
	OfferHash  string `yaml:"h"`
	Deployment string `yaml:"d"`
	PublicKey  string `yaml:"k"`
	Endpoint   string `yaml:"e,omitempty"`
}

func EncodeOffer(offer Offer) (string, error) {
	payload, err := offerPayload(offer)
	if err != nil {
		return "", err
	}
	return OfferPrefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

func offerPayload(offer Offer) ([]byte, error) {
	if err := ValidateOffer(offer); err != nil {
		return nil, err
	}
	pairID, err := compactUUID(offer.PairID)
	if err != nil {
		return nil, fmt.Errorf("pair ID: %w", err)
	}
	deployment, err := compactUUID(offer.Deployment)
	if err != nil {
		return nil, fmt.Errorf("deployment ID: %w", err)
	}
	segments := make([][]any, 0, len(offer.Segments))
	for _, segment := range offer.Segments {
		id, compactErr := compactUUID(segment.ID)
		if compactErr != nil {
			return nil, fmt.Errorf("segment ID: %w", compactErr)
		}
		row := []any{id, segment.VNI, segment.MTU}
		if segment.Port != 0 && segment.Port != 4789 {
			row = append(row, segment.Port)
		}
		segments = append(segments, row)
	}
	listenPort := offer.ListenPort
	if endpoint, parseErr := netip.ParseAddrPort(offer.Endpoint); parseErr == nil && listenPort == int(endpoint.Port()) {
		listenPort = 0
	}
	payload, err := yaml.Marshal(compactOffer{
		PairID: pairID, Deployment: deployment, PublicKey: offer.PublicKey,
		Endpoint: offer.Endpoint, ListenPort: listenPort,
		WireGuardMTU: offer.WireGuardMTU, Segments: segments,
	})
	if err != nil {
		return nil, fmt.Errorf("encode offer: %w", err)
	}
	return payload, nil
}

func EncodeResponse(response Response) (string, error) {
	if err := ValidateResponse(response); err != nil {
		return "", err
	}
	pairID, err := compactUUID(response.PairID)
	if err != nil {
		return "", fmt.Errorf("pair ID: %w", err)
	}
	deployment, err := compactUUID(response.Deployment)
	if err != nil {
		return "", fmt.Errorf("deployment ID: %w", err)
	}
	payload, err := yaml.Marshal(compactResponse{
		PairID: pairID, OfferHash: response.OfferHash, Deployment: deployment,
		PublicKey: response.PublicKey, Endpoint: response.Endpoint,
	})
	if err != nil {
		return "", fmt.Errorf("encode response: %w", err)
	}
	return ResponsePrefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

func Decode(token string) (any, error) {
	switch {
	case strings.HasPrefix(token, OfferPrefix):
		return DecodeOffer(token)
	case strings.HasPrefix(token, ResponsePrefix):
		return DecodeResponse(token)
	default:
		return nil, errors.New("pair token must start with vmp1o: or vmp1r:")
	}
}

func DecodeOffer(token string) (Offer, error) {
	payload, err := decodePayload(token, OfferPrefix)
	if err != nil {
		return Offer{}, err
	}
	var compact compactOffer
	if err := strictYAML(payload, &compact); err != nil {
		return Offer{}, fmt.Errorf("decode offer: %w", err)
	}
	pairID, err := expandUUID(compact.PairID)
	if err != nil {
		return Offer{}, fmt.Errorf("pair ID: %w", err)
	}
	deployment, err := expandUUID(compact.Deployment)
	if err != nil {
		return Offer{}, fmt.Errorf("deployment ID: %w", err)
	}
	offer := Offer{PairID: pairID, Deployment: deployment, PublicKey: compact.PublicKey,
		Endpoint: compact.Endpoint, ListenPort: compact.ListenPort, WireGuardMTU: compact.WireGuardMTU}
	if offer.ListenPort == 0 {
		if endpoint, parseErr := netip.ParseAddrPort(offer.Endpoint); parseErr == nil {
			offer.ListenPort = int(endpoint.Port())
		}
	}
	for index, row := range compact.Segments {
		if len(row) < 3 || len(row) > 4 {
			return Offer{}, fmt.Errorf("segment %d must contain ID, VNI, MTU, and optional port", index+1)
		}
		idValue, ok := row[0].(string)
		if !ok {
			return Offer{}, fmt.Errorf("segment %d ID must be a string", index+1)
		}
		id, expandErr := expandUUID(idValue)
		if expandErr != nil {
			return Offer{}, fmt.Errorf("segment %d ID: %w", index+1, expandErr)
		}
		vni, ok := yamlInt(row[1])
		if !ok {
			return Offer{}, fmt.Errorf("segment %d VNI must be an integer", index+1)
		}
		mtu, ok := yamlInt(row[2])
		if !ok {
			return Offer{}, fmt.Errorf("segment %d MTU must be an integer", index+1)
		}
		port := 4789
		if len(row) == 4 {
			port, ok = yamlInt(row[3])
			if !ok {
				return Offer{}, fmt.Errorf("segment %d port must be an integer", index+1)
			}
		}
		offer.Segments = append(offer.Segments, Segment{ID: id, VNI: vni, MTU: mtu, Port: port})
	}
	if err := ValidateOffer(offer); err != nil {
		return Offer{}, err
	}
	return offer, nil
}

func DecodeResponse(token string) (Response, error) {
	payload, err := decodePayload(token, ResponsePrefix)
	if err != nil {
		return Response{}, err
	}
	var compact compactResponse
	if err := strictYAML(payload, &compact); err != nil {
		return Response{}, fmt.Errorf("decode response: %w", err)
	}
	pairID, err := expandUUID(compact.PairID)
	if err != nil {
		return Response{}, fmt.Errorf("pair ID: %w", err)
	}
	deployment, err := expandUUID(compact.Deployment)
	if err != nil {
		return Response{}, fmt.Errorf("deployment ID: %w", err)
	}
	response := Response{PairID: pairID, OfferHash: compact.OfferHash,
		Deployment: deployment, PublicKey: compact.PublicKey, Endpoint: compact.Endpoint}
	if err := ValidateResponse(response); err != nil {
		return Response{}, err
	}
	return response, nil
}

func OfferHash(offer Offer) (string, error) {
	payload, err := offerPayload(offer)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return base64.RawURLEncoding.EncodeToString(digest[:]), nil
}

func Fingerprint(value any) (string, error) {
	var payload []byte
	var err error
	switch typed := value.(type) {
	case Offer:
		payload, err = offerPayload(typed)
	case Response:
		token, encodeErr := EncodeResponse(typed)
		if encodeErr != nil {
			err = encodeErr
		} else {
			payload = []byte(token)
		}
	default:
		err = errors.New("unsupported pair fingerprint value")
	}
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	encoded := strings.ToUpper(hex.EncodeToString(digest[:8]))
	return strings.Join([]string{encoded[0:4], encoded[4:8], encoded[8:12], encoded[12:16]}, "-"), nil
}

func ValidateOffer(offer Offer) error {
	if _, err := compactUUID(offer.PairID); err != nil {
		return fmt.Errorf("pair ID: %w", err)
	}
	if _, err := compactUUID(offer.Deployment); err != nil {
		return fmt.Errorf("deployment ID: %w", err)
	}
	if err := validatePublicKey(offer.PublicKey); err != nil {
		return err
	}
	endpoint, err := netip.ParseAddrPort(offer.Endpoint)
	if err != nil || !endpoint.Addr().IsValid() {
		return fmt.Errorf("endpoint %q must be a numeric IP and port", offer.Endpoint)
	}
	if offer.ListenPort == 0 {
		offer.ListenPort = int(endpoint.Port())
	}
	if offer.ListenPort < 1 || offer.ListenPort > 65535 {
		return errors.New("listen port must be between 1 and 65535")
	}
	if offer.WireGuardMTU < 576 || offer.WireGuardMTU > 65535 {
		return errors.New("WireGuard MTU must be between 576 and 65535")
	}
	if len(offer.Segments) > maxSegments {
		return fmt.Errorf("offer has more than %d segments", maxSegments)
	}
	seenIDs := map[string]bool{}
	seenVNIs := map[int]bool{}
	for _, segment := range offer.Segments {
		if _, err := compactUUID(segment.ID); err != nil {
			return fmt.Errorf("segment ID: %w", err)
		}
		if seenIDs[segment.ID] || seenVNIs[segment.VNI] {
			return errors.New("offer contains duplicate segment IDs or VNIs")
		}
		seenIDs[segment.ID], seenVNIs[segment.VNI] = true, true
		if segment.VNI < 1 || segment.VNI > 0xffffff || segment.MTU < 576 || segment.MTU > 65535 ||
			segment.Port < 1 || segment.Port > 65535 {
			return fmt.Errorf("segment %s has an invalid VNI, MTU, or port", segment.ID)
		}
	}
	return nil
}

func ValidateResponse(response Response) error {
	if _, err := compactUUID(response.PairID); err != nil {
		return fmt.Errorf("pair ID: %w", err)
	}
	if _, err := compactUUID(response.Deployment); err != nil {
		return fmt.Errorf("deployment ID: %w", err)
	}
	if err := validatePublicKey(response.PublicKey); err != nil {
		return err
	}
	digest, err := base64.RawURLEncoding.DecodeString(response.OfferHash)
	if err != nil || len(digest) != sha256.Size {
		return errors.New("offer hash must be an unpadded base64url SHA-256 digest")
	}
	if response.Endpoint != "" {
		if _, err := netip.ParseAddrPort(response.Endpoint); err != nil {
			return fmt.Errorf("endpoint %q must be a numeric IP and port", response.Endpoint)
		}
	}
	return nil
}

func decodePayload(token, prefix string) ([]byte, error) {
	if !strings.HasPrefix(token, prefix) {
		return nil, fmt.Errorf("token must start with %s", prefix)
	}
	encoded := strings.TrimPrefix(token, prefix)
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxPayloadSize) {
		return nil, fmt.Errorf("pair token payload exceeds %d bytes", maxPayloadSize)
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode pair token base64url: %w", err)
	}
	if len(payload) == 0 || len(payload) > maxPayloadSize {
		return nil, fmt.Errorf("pair token payload must be between 1 and %d bytes", maxPayloadSize)
	}
	return payload, nil
}

func strictYAML(payload []byte, target any) error {
	var document yaml.Node
	if err := yaml.Unmarshal(payload, &document); err != nil {
		return err
	}
	if err := validateYAMLNode(&document); err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(payload))
	decoder.KnownFields(true)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple YAML documents are not allowed")
		}
		return err
	}
	return nil
}

func validateYAMLNode(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode || node.Anchor != "" {
		return errors.New("YAML aliases and anchors are not allowed")
	}
	if node.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for index := 0; index+1 < len(node.Content); index += 2 {
			key := node.Content[index]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" {
				return errors.New("YAML keys must be strings")
			}
			if seen[key.Value] {
				return fmt.Errorf("duplicate YAML key %q", key.Value)
			}
			seen[key.Value] = true
		}
	}
	for _, child := range node.Content {
		if err := validateYAMLNode(child); err != nil {
			return err
		}
	}
	return nil
}

func validatePublicKey(value string) error {
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return errors.New("WireGuard public key must be 32 bytes of padded base64")
	}
	return nil
}

func compactUUID(value string) (string, error) {
	text := strings.ReplaceAll(strings.ToLower(value), "-", "")
	if len(text) != 32 {
		return "", fmt.Errorf("%q is not a UUID", value)
	}
	decoded, err := hex.DecodeString(text)
	if err != nil {
		return "", fmt.Errorf("%q is not a UUID", value)
	}
	return base64.RawURLEncoding.EncodeToString(decoded), nil
}

func expandUUID(value string) (string, error) {
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(decoded) != 16 {
		return "", fmt.Errorf("%q is not a compact UUID", value)
	}
	text := hex.EncodeToString(decoded)
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:], nil
}

func yamlInt(value any) (int, bool) {
	switch typed := value.(type) {
	case int:
		return typed, true
	case uint64:
		return int(typed), uint64(int(typed)) == typed
	default:
		return 0, false
	}
}
