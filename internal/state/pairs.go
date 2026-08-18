package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

func (s *Store) ListNetworkPairs() ([]domain.NetworkPair, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return withRead(db, func(r sqlRunner) ([]domain.NetworkPair, error) {
		return queryNetworkPairs(r, `SELECT `+networkPairColumns+` FROM network_pairs ORDER BY created_at, id`)
	})
}

func (s *Store) NetworkPair(target string) (domain.NetworkPair, error) {
	pairs, err := s.ListNetworkPairs()
	if err != nil {
		return domain.NetworkPair{}, err
	}
	candidates := make([]identifier.Candidate, 0, len(pairs))
	for _, pair := range pairs {
		candidates = append(candidates, identifier.Candidate{ID: pair.ID, Name: pair.LocalNetworkName()})
	}
	candidate, err := identifier.Resolve(target, candidates)
	if err != nil {
		return domain.NetworkPair{}, resourceLookupError("network pair", target, "ID", "network pair list", err)
	}
	for _, pair := range pairs {
		if pair.ID == candidate.ID {
			return pair, nil
		}
	}
	return domain.NetworkPair{}, resourceLookupError("network pair", target, "ID", "network pair list", identifier.ErrNotFound)
}

func (s *Store) NetworkPairForNetwork(networkID string) (domain.NetworkPair, error) {
	db, err := s.database()
	if err != nil {
		return domain.NetworkPair{}, err
	}
	pairs, err := queryNetworkPairs(db, `SELECT `+networkPairColumns+` FROM network_pairs WHERE local_network_id = ?`, networkID)
	if err != nil {
		return domain.NetworkPair{}, err
	}
	if len(pairs) == 0 {
		return domain.NetworkPair{}, identifier.ErrNotFound
	}
	return pairs[0], nil
}

func (s *Store) AddNetworkPair(pair domain.NetworkPair) error {
	return s.write(func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO network_pairs
(id, protocol_version, local_network_id, remote_network_id, remote_network_name, role, private_key_path,
 public_key, remote_public_key, local_address, remote_address, listen_port,
 advertised_endpoint, remote_endpoint, persistent_keepalive, wireguard_mtu,
 interface_name, namespace_pid, exchange_state, apply_state, offer_digest,
 created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			pair.ID, pair.ProtocolVersion, nullable(pair.LocalNetworkID), nullable(pair.RemoteNetworkID), pair.RemoteNetworkName,
			string(pair.Role), pair.PrivateKeyPath, pair.PublicKey, nullable(pair.RemotePublicKey),
			pair.LocalAddress, pair.RemoteAddress, pair.ListenPort, nullable(pair.AdvertisedEndpoint),
			nullable(pair.RemoteEndpoint), pair.PersistentKeepalive, pair.WireGuardMTU,
			pair.InterfaceName, pair.NamespacePID, string(pair.ExchangeState), string(pair.ApplyState),
			pair.OfferDigest, formatTime(pair.CreatedAt), formatTime(pair.UpdatedAt))
		if err != nil {
			return fmt.Errorf("add network pair: %w", err)
		}
		return replacePairSegments(conn, pair.ID, pair.Segments)
	})
}

func (s *Store) UpdateNetworkPair(pair domain.NetworkPair) error {
	return s.write(func(conn *sql.Conn) error {
		result, err := conn.ExecContext(context.Background(), `UPDATE network_pairs SET
local_network_id = ?, remote_network_id = ?, remote_network_name = ?, remote_public_key = ?,
advertised_endpoint = ?, remote_endpoint = ?, persistent_keepalive = ?, listen_port = ?,
namespace_pid = ?, exchange_state = ?, apply_state = ?, updated_at = ? WHERE id = ?`,
			nullable(pair.LocalNetworkID), nullable(pair.RemoteNetworkID), pair.RemoteNetworkName,
			nullable(pair.RemotePublicKey), nullable(pair.AdvertisedEndpoint), nullable(pair.RemoteEndpoint),
			pair.PersistentKeepalive, pair.ListenPort, pair.NamespacePID, string(pair.ExchangeState),
			string(pair.ApplyState), formatTime(pair.UpdatedAt), pair.ID)
		if err != nil {
			return fmt.Errorf("update network pair: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return replacePairSegments(conn, pair.ID, pair.Segments)
	})
}

func (s *Store) RemoveNetworkPair(id string) error {
	return s.write(func(conn *sql.Conn) error {
		result, err := conn.ExecContext(context.Background(), `DELETE FROM network_pairs WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove network pair: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return nil
	})
}

const networkPairColumns = `id, protocol_version, local_network_id, remote_network_id, remote_network_name,
role, private_key_path, public_key, remote_public_key, local_address, remote_address,
listen_port, advertised_endpoint, remote_endpoint, persistent_keepalive, wireguard_mtu,
interface_name, namespace_pid, exchange_state, apply_state, offer_digest, created_at, updated_at`

func queryNetworkPairs(r sqlRunner, query string, args ...any) ([]domain.NetworkPair, error) {
	rows, err := r.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query network pairs: %w", err)
	}
	var pairs []domain.NetworkPair
	for rows.Next() {
		pair, scanErr := scanNetworkPair(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		pairs = append(pairs, pair)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close network pairs: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read network pairs: %w", err)
	}
	for index := range pairs {
		segments, segmentErr := queryPairSegments(r, pairs[index].ID)
		if segmentErr != nil {
			return nil, segmentErr
		}
		pairs[index].Segments = segments
	}
	return pairs, nil
}

func scanNetworkPair(row scanner) (domain.NetworkPair, error) {
	var pair domain.NetworkPair
	var localNetwork, remoteNetwork, remoteKey, advertised, remoteEndpoint sql.NullString
	var role, exchangeState, applyState, created, updated string
	err := row.Scan(&pair.ID, &pair.ProtocolVersion, &localNetwork, &remoteNetwork, &pair.RemoteNetworkName,
		&role, &pair.PrivateKeyPath, &pair.PublicKey, &remoteKey, &pair.LocalAddress,
		&pair.RemoteAddress, &pair.ListenPort, &advertised, &remoteEndpoint,
		&pair.PersistentKeepalive, &pair.WireGuardMTU, &pair.InterfaceName,
		&pair.NamespacePID, &exchangeState, &applyState, &pair.OfferDigest, &created, &updated)
	if err != nil {
		return pair, fmt.Errorf("decode network pair: %w", err)
	}
	pair.LocalNetworkID, pair.RemoteNetworkID = localNetwork.String, remoteNetwork.String
	pair.RemotePublicKey = remoteKey.String
	pair.AdvertisedEndpoint, pair.RemoteEndpoint = advertised.String, remoteEndpoint.String
	pair.Role = domain.PairRole(role)
	pair.ExchangeState = domain.PairExchangeState(exchangeState)
	pair.ApplyState = domain.PairApplyState(applyState)
	pair.CreatedAt, err = parseTime(created)
	if err == nil {
		pair.UpdatedAt, err = parseTime(updated)
	}
	if err != nil {
		return pair, fmt.Errorf("decode network pair time: %w", err)
	}
	return pair, nil
}

func queryPairSegments(r sqlRunner, pairID string) ([]domain.PairSegment, error) {
	rows, err := r.QueryContext(context.Background(), `SELECT pair_id, network_id, network_name,
segment_id, vni, udp_port, mtu FROM network_pair_segments WHERE pair_id = ? ORDER BY segment_id`, pairID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var segments []domain.PairSegment
	for rows.Next() {
		var segment domain.PairSegment
		var networkID sql.NullString
		if err := rows.Scan(&segment.PairID, &networkID, &segment.NetworkName, &segment.SegmentID,
			&segment.VNI, &segment.Port, &segment.MTU); err != nil {
			return nil, err
		}
		segment.NetworkID = networkID.String
		segments = append(segments, segment)
	}
	return segments, rows.Err()
}

func replacePairSegments(r sqlRunner, pairID string, segments []domain.PairSegment) error {
	if _, err := r.ExecContext(context.Background(), `DELETE FROM network_pair_segments WHERE pair_id = ?`, pairID); err != nil {
		return err
	}
	for _, segment := range segments {
		_, err := r.ExecContext(context.Background(), `INSERT INTO network_pair_segments
(pair_id, network_id, network_name, segment_id, vni, udp_port, mtu) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			pairID, nullable(segment.NetworkID), segment.NetworkName, segment.SegmentID,
			segment.VNI, segment.Port, segment.MTU)
		if err != nil {
			return err
		}
	}
	return nil
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
