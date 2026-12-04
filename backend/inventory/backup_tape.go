package inventory

import (
	"context"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backup-engine"
)

func (s *Service) BackupTapeInventory(ctx context.Context, organization, host string, query agent.BackupTapeQuery) (agent.BackupTapeInventory, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return agent.BackupTapeInventory{}, err
	}
	defer client.Close()
	return client.BackupTapeInventory(ctx, expected, query)
}

func (s *Service) RegisterTapeRepository(ctx context.Context, organization, host string, input backup.TapeRepositoryRegistration) error {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return err
	}
	defer client.Close()
	return client.RegisterTapeRepository(ctx, expected, input)
}

func (s *Service) RunBackupTape(ctx context.Context, organization, host, job string, input backup.TapeVolumeCommand) (backup.TapeVolumeStatus, error) {
	client, expected, err := s.connectAgent(ctx, s.db, organization, host)
	if err != nil {
		return backup.TapeVolumeStatus{}, err
	}
	defer client.Close()
	return client.RunBackupTape(ctx, expected, job, input)
}
