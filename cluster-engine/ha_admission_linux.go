//go:build linux

package cluster

import "context"

func ChangeHostHAAdmission(ctx context.Context, nodeID string, request HAAdmissionChange) (HAAdmission, error) {
	if !request.Valid() {
		return HAAdmission{}, ErrHAAdmissionInvalid
	}
	store, client, err := openHAAdministrator(ctx, nodeID, request.ClusterID)
	if err != nil {
		return HAAdmission{}, err
	}
	defer client.Close()
	return store.changeHAAdmission(ctx, request)
}

func ObserveHostHAAdmission(ctx context.Context, nodeID, clusterID string) (HAAdmissionStatus, error) {
	if !uuidPattern.MatchString(clusterID) {
		return HAAdmissionStatus{}, ErrHAAdmissionInvalid
	}
	store, client, err := openHAAdministrator(ctx, nodeID, clusterID)
	if err != nil {
		return HAAdmissionStatus{}, err
	}
	defer client.Close()
	return store.observeHAAdmission(ctx, clusterID)
}
