package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

func (s *Store) StackDeploymentBySource(source string) (domain.StackDeployment, error) {
	db, err := s.database()
	if err != nil {
		return domain.StackDeployment{}, err
	}
	return scanDeployment(db.QueryRowContext(context.Background(), `SELECT id, stack_name, source_identity, created_at
FROM stack_deployments WHERE source_identity = ?`, source))
}

func (s *Store) AddStackDeployment(deployment domain.StackDeployment) error {
	return s.write(func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO stack_deployments
(id, stack_name, source_identity, created_at) VALUES (?, ?, ?, ?)`, deployment.ID,
			deployment.StackName, deployment.SourceIdentity, formatTime(deployment.CreatedAt))
		if err != nil {
			return fmt.Errorf("add stack deployment: %w", err)
		}
		return nil
	})
}

func (s *Store) ListStackPairs() ([]domain.StackPair, error) {
	db, err := s.database()
	if err != nil {
		return nil, err
	}
	return queryStackPairs(db, `SELECT `+stackPairColumns+` FROM stack_pairs ORDER BY created_at, id`)
}

func (s *Store) StackPair(target string) (domain.StackPair, error) {
	pairs, err := s.ListStackPairs()
	if err != nil {
		return domain.StackPair{}, err
	}
	candidates := make([]identifier.Candidate, 0, len(pairs))
	for _, pair := range pairs {
		candidates = append(candidates, identifier.Candidate{ID: pair.ID})
	}
	candidate, err := identifier.Resolve(target, candidates)
	if err != nil {
		return domain.StackPair{}, err
	}
	for _, pair := range pairs {
		if pair.ID == candidate.ID {
			return pair, nil
		}
	}
	return domain.StackPair{}, identifier.ErrNotFound
}

func (s *Store) StackPairForDeployment(deploymentID string) (domain.StackPair, error) {
	db, err := s.database()
	if err != nil {
		return domain.StackPair{}, err
	}
	pairs, err := queryStackPairs(db, `SELECT `+stackPairColumns+` FROM stack_pairs WHERE local_deployment_id = ?`, deploymentID)
	if err != nil {
		return domain.StackPair{}, err
	}
	if len(pairs) == 0 {
		return domain.StackPair{}, identifier.ErrNotFound
	}
	return pairs[0], nil
}

func (s *Store) AddStackPair(pair domain.StackPair) error {
	return s.write(func(conn *sql.Conn) error {
		_, err := conn.ExecContext(context.Background(), `INSERT INTO stack_pairs
(id, local_deployment_id, remote_deployment_id, role, private_key_path, public_key,
 remote_public_key, local_address, remote_address, listen_port, advertised_endpoint,
 remote_endpoint, persistent_keepalive, wireguard_mtu, interface_name, namespace_pid, state,
 operation_state, offer_digest, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, pair.ID,
			pair.LocalDeploymentID, nullable(pair.RemoteDeploymentID), string(pair.Role), pair.PrivateKeyPath,
			pair.PublicKey, nullable(pair.RemotePublicKey), pair.LocalAddress, pair.RemoteAddress,
			pair.ListenPort, nullable(pair.AdvertisedEndpoint), nullable(pair.RemoteEndpoint),
			pair.PersistentKeepalive, pair.WireGuardMTU, pair.InterfaceName, pair.NamespacePID, string(pair.State),
			string(pair.OperationState), pair.OfferDigest, formatTime(pair.CreatedAt), formatTime(pair.UpdatedAt))
		if err != nil {
			return fmt.Errorf("add stack pair: %w", err)
		}
		return replacePairSegments(conn, pair.ID, pair.Segments)
	})
}

func (s *Store) UpdateStackPair(pair domain.StackPair) error {
	return s.write(func(conn *sql.Conn) error {
		result, err := conn.ExecContext(context.Background(), `UPDATE stack_pairs SET
remote_deployment_id = ?, remote_public_key = ?, advertised_endpoint = ?, remote_endpoint = ?,
persistent_keepalive = ?, listen_port = ?, namespace_pid = ?, state = ?, operation_state = ?, updated_at = ? WHERE id = ?`,
			nullable(pair.RemoteDeploymentID), nullable(pair.RemotePublicKey), nullable(pair.AdvertisedEndpoint),
			nullable(pair.RemoteEndpoint), pair.PersistentKeepalive, pair.ListenPort, pair.NamespacePID, string(pair.State),
			string(pair.OperationState), formatTime(pair.UpdatedAt), pair.ID)
		if err != nil {
			return fmt.Errorf("update stack pair: %w", err)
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

func (s *Store) RemoveStackPair(id string) error {
	return s.write(func(conn *sql.Conn) error {
		result, err := conn.ExecContext(context.Background(), `DELETE FROM stack_pairs WHERE id = ?`, id)
		if err != nil {
			return fmt.Errorf("remove stack pair: %w", err)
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

const stackPairColumns = `id, local_deployment_id, remote_deployment_id, role, private_key_path,
public_key, remote_public_key, local_address, remote_address, listen_port, advertised_endpoint,
remote_endpoint, persistent_keepalive, wireguard_mtu, interface_name, namespace_pid, state, operation_state,
offer_digest, created_at, updated_at`

func queryStackPairs(r sqlRunner, query string, args ...any) ([]domain.StackPair, error) {
	rows, err := r.QueryContext(context.Background(), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query stack pairs: %w", err)
	}
	var pairs []domain.StackPair
	for rows.Next() {
		pair, scanErr := scanStackPair(rows)
		if scanErr != nil {
			rows.Close()
			return nil, scanErr
		}
		pairs = append(pairs, pair)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close stack pairs: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read stack pairs: %w", err)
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

func scanStackPair(row scanner) (domain.StackPair, error) {
	var pair domain.StackPair
	var remoteDeployment, remoteKey, advertised, remoteEndpoint sql.NullString
	var role, stateValue, operation, created, updated string
	err := row.Scan(&pair.ID, &pair.LocalDeploymentID, &remoteDeployment, &role, &pair.PrivateKeyPath,
		&pair.PublicKey, &remoteKey, &pair.LocalAddress, &pair.RemoteAddress, &pair.ListenPort,
		&advertised, &remoteEndpoint, &pair.PersistentKeepalive, &pair.WireGuardMTU,
		&pair.InterfaceName, &pair.NamespacePID, &stateValue, &operation, &pair.OfferDigest, &created, &updated)
	if err != nil {
		return pair, fmt.Errorf("decode stack pair: %w", err)
	}
	pair.RemoteDeploymentID, pair.RemotePublicKey = remoteDeployment.String, remoteKey.String
	pair.AdvertisedEndpoint, pair.RemoteEndpoint = advertised.String, remoteEndpoint.String
	pair.Role, pair.State, pair.OperationState = domain.PairRole(role), domain.PairState(stateValue), domain.PairOperationState(operation)
	pair.CreatedAt, err = parseTime(created)
	if err == nil {
		pair.UpdatedAt, err = parseTime(updated)
	}
	if err != nil {
		return pair, fmt.Errorf("decode stack pair time: %w", err)
	}
	return pair, nil
}

func queryPairSegments(r sqlRunner, pairID string) ([]domain.PairSegment, error) {
	rows, err := r.QueryContext(context.Background(), `SELECT pair_id, network_name, segment_id, vni, udp_port, mtu
FROM stack_pair_segments WHERE pair_id = ? ORDER BY segment_id`, pairID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var segments []domain.PairSegment
	for rows.Next() {
		var segment domain.PairSegment
		if err := rows.Scan(&segment.PairID, &segment.NetworkName, &segment.SegmentID, &segment.VNI, &segment.Port, &segment.MTU); err != nil {
			return nil, err
		}
		segments = append(segments, segment)
	}
	return segments, rows.Err()
}

func replacePairSegments(r sqlRunner, pairID string, segments []domain.PairSegment) error {
	if _, err := r.ExecContext(context.Background(), `DELETE FROM stack_pair_segments WHERE pair_id = ?`, pairID); err != nil {
		return err
	}
	for _, segment := range segments {
		_, err := r.ExecContext(context.Background(), `INSERT INTO stack_pair_segments
(pair_id, network_name, segment_id, vni, udp_port, mtu) VALUES (?, ?, ?, ?, ?, ?)`, pairID,
			segment.NetworkName, segment.SegmentID, segment.VNI, segment.Port, segment.MTU)
		if err != nil {
			return err
		}
	}
	return nil
}

func scanDeployment(row scanner) (domain.StackDeployment, error) {
	var deployment domain.StackDeployment
	var created string
	if err := row.Scan(&deployment.ID, &deployment.StackName, &deployment.SourceIdentity, &created); err != nil {
		if err == sql.ErrNoRows {
			return deployment, identifier.ErrNotFound
		}
		return deployment, err
	}
	var err error
	deployment.CreatedAt, err = parseTime(created)
	return deployment, err
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}
