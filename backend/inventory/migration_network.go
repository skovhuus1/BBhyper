package inventory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/auth"
	"virtualization-platform/cluster-engine"
	"virtualization-platform/compute-engine"
)

var (
	ErrMigrationNetworkChanged       = errors.New("the migration network setting has changed")
	ErrMigrationEndpointChanged      = errors.New("the host no longer reports the selected migration endpoint")
	ErrMigrationEndpointsUnavailable = errors.New("the host did not report its migration endpoints")
)

type MigrationNetworkState struct {
	Endpoint         *compute.LiveMigrationNetworkEndpoint  `json:"endpoint"`
	Revision         string                                 `json:"revision"`
	Options          []compute.LiveMigrationNetworkEndpoint `json:"options"`
	OptionsAvailable bool                                   `json:"optionsAvailable"`
}

type migrationNetworkSetting struct {
	AgentID  string
	Endpoint *compute.LiveMigrationNetworkEndpoint
	Override bool
}

func (setting migrationNetworkSetting) revision() string {
	data, _ := json.Marshal(setting)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func (s *Service) migrationNetworkSetting(row pgx.Row) (migrationNetworkSetting, error) {
	var setting migrationNetworkSetting
	var saved []byte
	err := row.Scan(&setting.AgentID, &saved)
	if errors.Is(err, pgx.ErrNoRows) {
		return setting, ErrNotFound
	}
	if err != nil {
		return setting, err
	}
	if saved != nil {
		setting.Override = true
		err = json.Unmarshal(saved, &setting.Endpoint)
		if err == nil && setting.Endpoint != nil && !setting.Endpoint.Valid() {
			err = ErrInput
		}
	} else if s.liveMigrationQuorum != nil {
		if endpoint, exists := s.liveMigrationQuorum.network[setting.AgentID]; exists {
			setting.Endpoint = &endpoint
		}
	}
	return setting, err
}

const migrationNetworkSettingQuery = `SELECT agent_id::text,migration_network_endpoint FROM host_connections
	WHERE organization_id=$1 AND id=$2`

func (s *Service) migrationEndpointOptions(ctx context.Context, organization, host, agentID string) ([]compute.LiveMigrationNetworkEndpoint, error) {
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client, connected, err := s.connectAgent(probe, s.db, organization, host)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	if connected != agentID {
		return nil, ErrIdentity
	}
	return client.LiveMigrationNetworkEndpoints(probe, connected)
}

func (s *Service) MigrationNetwork(ctx context.Context, organization, host string) (MigrationNetworkState, error) {
	setting, err := s.migrationNetworkSetting(s.db.QueryRow(ctx, migrationNetworkSettingQuery, organization, host))
	if err != nil {
		return MigrationNetworkState{}, err
	}
	options, err := s.migrationEndpointOptions(ctx, organization, host, setting.AgentID)
	if err != nil {
		options = []compute.LiveMigrationNetworkEndpoint{}
	}
	return MigrationNetworkState{Endpoint: setting.Endpoint, Revision: setting.revision(), Options: options, OptionsAvailable: err == nil}, nil
}

func (s *Service) SetMigrationNetwork(ctx context.Context, actor auth.User, host, revision string,
	endpoint *compute.LiveMigrationNetworkEndpoint,
) (string, error) {
	setting, err := s.migrationNetworkSetting(s.db.QueryRow(ctx, migrationNetworkSettingQuery, actor.OrganizationID, host))
	if err != nil {
		return "", err
	}
	if setting.Override && sameMigrationEndpoint(setting.Endpoint, endpoint) {
		return setting.revision(), nil
	}
	if setting.revision() != revision {
		return "", ErrMigrationNetworkChanged
	}
	if endpoint != nil {
		if !endpoint.Valid() {
			return "", ErrInput
		}
		options, err := s.migrationEndpointOptions(ctx, actor.OrganizationID, host, setting.AgentID)
		if err != nil {
			return "", errors.Join(ErrMigrationEndpointsUnavailable, err)
		}
		if !slices.Contains(options, *endpoint) {
			return "", ErrMigrationEndpointChanged
		}
	}
	target := migrationNetworkSetting{AgentID: setting.AgentID, Endpoint: endpoint, Override: true}
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		current, err := s.migrationNetworkSetting(tx.QueryRow(ctx, migrationNetworkSettingQuery+" FOR UPDATE", actor.OrganizationID, host))
		if err != nil {
			return err
		}
		if current.AgentID == target.AgentID && current.Override && sameMigrationEndpoint(current.Endpoint, endpoint) {
			return nil
		}
		if current.revision() != revision {
			return ErrMigrationNetworkChanged
		}
		saved, err := json.Marshal(endpoint)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE host_connections SET migration_network_endpoint=$3::jsonb WHERE organization_id=$1 AND id=$2",
			actor.OrganizationID, host, string(saved)); err != nil {
			return err
		}
		return audit(ctx, tx, actor, host, "network.migration.configure", "success")
	})
	return target.revision(), err
}

func sameMigrationEndpoint(left, right *compute.LiveMigrationNetworkEndpoint) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func (s *Service) liveMigrationNetwork(ctx context.Context, organization, source, destination string,
	move cluster.Handoff,
) (compute.LiveMigrationNetwork, error) {
	var network compute.LiveMigrationNetwork
	err := pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		from, err := s.migrationNetworkSetting(tx.QueryRow(ctx, migrationNetworkSettingQuery, organization, source))
		if err != nil {
			return err
		}
		to, err := s.migrationNetworkSetting(tx.QueryRow(ctx, migrationNetworkSettingQuery, organization, destination))
		if err != nil {
			return err
		}
		if from.AgentID != move.Previous.Owner.NodeID || to.AgentID != move.Destination.NodeID {
			return cluster.ErrOwnershipConflict
		}
		if from.Endpoint != nil {
			network.Source = *from.Endpoint
		}
		if to.Endpoint != nil {
			network.Destination = *to.Endpoint
		}
		return nil
	})
	return network, err
}
