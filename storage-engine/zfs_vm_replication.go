package storage

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

const (
	replicationSourceProperty     = "org.bbhyper:replica-source"
	replicationCheckpointProperty = "org.bbhyper:replica-checkpoint"
)

var (
	ErrVMReplicationBase = errors.New("the local replica does not have the confirmed replication base")
	ErrVMReplicaChanged  = errors.New("the OpenZFS replica or its checkpoint has changed")
)

// VMReplicationBase identifies a previously confirmed point on both pools.
type VMReplicationBase struct {
	OperationID  string `json:"operationId"`
	VolumeGUID   string `json:"volumeGuid"`
	SnapshotGUID string `json:"snapshotGuid"`
}

type LocalVMReplication struct {
	VMID                string
	ReplicaID           string
	OperationID         string
	Source              VMVolumeRef
	DestinationPoolGUID string
	Base                *VMReplicationBase
}

type LocalVMReplicaPoint struct {
	VMReplicationBase
	ReplicaID           string    `json:"replicaId"`
	DestinationPoolGUID string    `json:"destinationPoolGuid"`
	CapturedAt          time.Time `json:"capturedAt"`
	Incremental         bool      `json:"incremental"`
	StreamBytes         uint64    `json:"streamBytes"`
	Reused              bool      `json:"reused,omitempty"`
}

// PrepareLocalVMReplication captures a crash-consistent disk checkpoint while
// the caller still holds the VM definition lock. A retry finds the same
// checkpoint even if the VM has subsequently written to the source volume.
// The caller serializes preparation and transfer for the same replica.
func PrepareLocalVMReplication(ctx context.Context, request LocalVMReplication) (string, error) {
	source, destination, err := request.targets(ctx)
	if err != nil {
		return "", err
	}
	replicaGUID, err := request.replicaBase(ctx, source, destination)
	if err != nil {
		return "", err
	}
	point, err := request.sourcePoint(ctx, source)
	if !errors.Is(err, ErrVMVolumeNotFound) {
		return point.SnapshotGUID, err
	}
	tag := request.snapshotTag(request.OperationID)
	if replicaGUID != "" {
		if _, err := replicaSnapshotGUID(ctx, destination, tag); !errors.Is(err, ErrVMVolumeNotFound) {
			return "", errors.Join(ErrVMReplicaChanged, err)
		}
	}
	_, createErr := runZFSQuery(ctx, 10*time.Second, source.tool, "snapshot", "-o",
		replicationCheckpointProperty+"="+request.checkpointIdentity(), source.name+"@"+tag)
	point, err = request.sourcePoint(ctx, source)
	if err != nil {
		return "", errors.Join(createErr, err)
	}
	return point.SnapshotGUID, nil
}

// TransferLocalVMReplication receives the exact prepared checkpoint into a
// read-only, unexposed volume. The receive never rolls back the destination.
func TransferLocalVMReplication(ctx context.Context, request LocalVMReplication, snapshotGUID string) (LocalVMReplicaPoint, error) {
	if !ValidZFSGUID(snapshotGUID) {
		return LocalVMReplicaPoint{}, ErrVMReplicaChanged
	}
	source, destination, err := request.targets(ctx)
	if err != nil {
		return LocalVMReplicaPoint{}, err
	}
	point, err := request.sourcePoint(ctx, source)
	if err != nil {
		return LocalVMReplicaPoint{}, err
	}
	if point.SnapshotGUID != snapshotGUID {
		return LocalVMReplicaPoint{}, ErrVMReplicaChanged
	}
	targetGUID, err := request.replicaBase(ctx, source, destination)
	if err != nil {
		return LocalVMReplicaPoint{}, err
	}
	wanted := request.snapshotTag(request.OperationID)
	if targetGUID != "" {
		guid, err := replicaSnapshotGUID(ctx, destination, wanted)
		switch {
		case err == nil && guid == snapshotGUID:
			point.VolumeGUID, point.Reused = targetGUID, true
			return point, nil
		case err == nil:
			return LocalVMReplicaPoint{}, ErrVMReplicaChanged
		case !errors.Is(err, ErrVMVolumeNotFound):
			return LocalVMReplicaPoint{}, err
		}
	}
	if request.Base == nil && targetGUID != "" {
		return LocalVMReplicaPoint{}, ErrVMReplicationBase
	}

	sendArgs := []string{"send", "-w"}
	receiveArgs := []string{"receive", "-u"}
	if request.Base != nil {
		sendArgs = append(sendArgs, "-i", source.name+"@"+request.snapshotTag(request.Base.OperationID))
	} else {
		receiveArgs = append(receiveArgs, "-o", "volmode=none", "-o", "readonly=on",
			"-o", replicationSourceProperty+"="+request.sourceIdentity())
	}
	send := exec.CommandContext(ctx, source.tool, append(sendArgs, source.name+"@"+wanted)...)
	receive := exec.CommandContext(ctx, destination.tool, append(receiveArgs, destination.name)...)
	streamBytes, transferErr := transferZFSStream(send, receive, true)
	observed, err := request.replicaGUID(ctx, destination)
	if err != nil {
		return LocalVMReplicaPoint{}, errors.Join(ErrZFSUnconfirmed, transferErr, err)
	}
	if targetGUID != "" && targetGUID != observed {
		return LocalVMReplicaPoint{}, ErrVMReplicaChanged
	}
	if guid, err := replicaSnapshotGUID(ctx, destination, wanted); err != nil || guid != snapshotGUID {
		return LocalVMReplicaPoint{}, errors.Join(ErrVMReplicaChanged, transferErr, err)
	}
	point.VolumeGUID, point.StreamBytes = observed, streamBytes
	if transferErr != nil {
		// Native observation can confirm a completed receive after a lost reply.
		point.StreamBytes = 0
		point.Reused = true
	}
	return point, nil
}

func (request LocalVMReplication) targets(ctx context.Context) (vmVolumeTarget, vmVolumeTarget, error) {
	var zero vmVolumeTarget
	if !operationID.MatchString(request.VMID) || !operationID.MatchString(request.ReplicaID) ||
		!operationID.MatchString(request.OperationID) || !request.Source.Valid() ||
		!ValidZFSGUID(request.DestinationPoolGUID) || request.Source.PoolGUID == request.DestinationPoolGUID {
		return zero, zero, ErrZFSChangeBlocked
	}
	if base := request.Base; base != nil && (!operationID.MatchString(base.OperationID) ||
		base.OperationID == request.OperationID || !ValidZFSGUID(base.VolumeGUID) || !ValidZFSGUID(base.SnapshotGUID)) {
		return zero, zero, ErrVMReplicationBase
	}
	source, err := findVMVolumeTarget(ctx, request.Source.PoolGUID, request.VMID)
	if err != nil {
		return zero, zero, err
	}
	volume, err := source.read(ctx, request.Source.VolumeGUID)
	if err != nil {
		return zero, zero, err
	}
	destination, err := findVMVolumeTarget(ctx, request.DestinationPoolGUID, request.VMID)
	if err != nil {
		return zero, zero, err
	}
	destination.name = destination.pool.Name + "/bbhyper-replica-" + request.ReplicaID
	if volume.ReadOnly || destination.pool.Health != "ONLINE" || len(zfsWritableOptions(ctx, destination.pool.Name)) == 0 {
		return zero, zero, ErrZFSChangeBlocked
	}
	return source, destination, nil
}

func (request LocalVMReplication) snapshotTag(id string) string {
	return "bbhyper-replica-" + request.ReplicaID + "-" + id
}

func (request LocalVMReplication) sourceIdentity() string {
	return request.VMID + ":" + request.Source.PoolGUID + ":" + request.Source.VolumeGUID
}

func (request LocalVMReplication) checkpointIdentity() string {
	// The operation can only be replayed with the source, destination and
	// expected base originally used when capturing this snapshot.
	data, _ := json.Marshal(request)
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func (request LocalVMReplication) sourcePoint(ctx context.Context, source vmVolumeTarget) (LocalVMReplicaPoint, error) {
	name := source.name + "@" + request.snapshotTag(request.OperationID)
	properties, err := replicationProperties(ctx, source, name, "guid", "creation", replicationCheckpointProperty)
	if err != nil {
		return LocalVMReplicaPoint{}, err
	}
	guid := properties["guid"].value
	creation, err := strconv.ParseInt(properties["creation"].value, 10, 64)
	if !ValidZFSGUID(guid) || err != nil || creation <= 0 ||
		properties[replicationCheckpointProperty] != (replicationProperty{request.checkpointIdentity(), "local"}) {
		return LocalVMReplicaPoint{}, ErrVMReplicaChanged
	}
	if _, err := source.read(ctx, request.Source.VolumeGUID); err != nil {
		return LocalVMReplicaPoint{}, err
	}
	return LocalVMReplicaPoint{
		VMReplicationBase: VMReplicationBase{OperationID: request.OperationID, SnapshotGUID: guid},
		ReplicaID:         request.ReplicaID, DestinationPoolGUID: request.DestinationPoolGUID,
		CapturedAt: time.Unix(creation, 0).UTC(), Incremental: request.Base != nil,
	}, nil
}

func (request LocalVMReplication) replicaBase(ctx context.Context, source, destination vmVolumeTarget) (string, error) {
	guid, err := request.replicaGUID(ctx, destination)
	if request.Base == nil {
		if errors.Is(err, ErrVMVolumeNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if _, err := replicaSnapshotGUID(ctx, destination, request.snapshotTag(request.OperationID)); err != nil {
			return "", errors.Join(ErrVMReplicationBase, err)
		}
		return guid, nil
	}
	if err != nil || guid != request.Base.VolumeGUID {
		return "", errors.Join(ErrVMReplicationBase, err)
	}
	tag := request.snapshotTag(request.Base.OperationID)
	for _, target := range []vmVolumeTarget{source, destination} {
		if snapshot, err := replicaSnapshotGUID(ctx, target, tag); err != nil || snapshot != request.Base.SnapshotGUID {
			return "", errors.Join(ErrVMReplicationBase, err)
		}
	}
	wanted := request.snapshotTag(request.OperationID)
	if _, err := replicaSnapshotGUID(ctx, destination, wanted); err == nil {
		return guid, nil
	} else if !errors.Is(err, ErrVMVolumeNotFound) {
		return "", err
	}
	list, err := runZFSQuery(ctx, 5*time.Second, destination.tool, "list", "-Hp", "-d", "1",
		"-t", "snapshot", "-s", "createtxg", "-o", "name,guid", destination.name)
	if err != nil {
		return "", errors.Join(ErrVMReplicationBase, err)
	}
	lines := strings.Split(strings.TrimSpace(string(list)), "\n")
	if lines[len(lines)-1] != destination.name+"@"+tag+"\t"+request.Base.SnapshotGUID {
		return "", ErrVMReplicationBase
	}
	if err := destination.checkPool(ctx); err != nil {
		return "", err
	}
	return guid, nil
}

func (request LocalVMReplication) replicaGUID(ctx context.Context, target vmVolumeTarget) (string, error) {
	props, err := replicationProperties(ctx, target, target.name, "guid", "type", "readonly", "volmode", replicationSourceProperty)
	if err != nil {
		return "", err
	}
	guid := props["guid"].value
	if !ValidZFSGUID(guid) || props["type"].value != "volume" || props["readonly"].value != "on" ||
		props["volmode"].value != "none" || props[replicationSourceProperty] != (replicationProperty{request.sourceIdentity(), "local"}) {
		return "", ErrVMReplicaChanged
	}
	return guid, nil
}

func replicaSnapshotGUID(ctx context.Context, target vmVolumeTarget, tag string) (string, error) {
	props, err := replicationProperties(ctx, target, target.name+"@"+tag, "guid")
	if err != nil {
		return "", err
	}
	guid := props["guid"].value
	if !ValidZFSGUID(guid) {
		return "", ErrVMReplicaChanged
	}
	return guid, nil
}

type replicationProperty struct{ value, source string }

func replicationProperties(ctx context.Context, target vmVolumeTarget, dataset string, names ...string) (map[string]replicationProperty, error) {
	output, err := runZFSQuery(ctx, 3*time.Second, target.tool, "get", "-Hp", "-o", "property,value,source", strings.Join(names, ","), dataset)
	if poolErr := target.checkPool(ctx); poolErr != nil {
		return nil, poolErr
	}
	if err != nil {
		if zfsMissing(err) {
			return nil, ErrVMVolumeNotFound
		}
		return nil, errors.Join(ErrZFSUnavailable, err)
	}
	props := make(map[string]replicationProperty, len(names))
	for line := range strings.SplitSeq(strings.TrimSpace(string(output)), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return nil, ErrZFSUnavailable
		}
		if _, exists := props[fields[0]]; exists {
			return nil, ErrZFSUnavailable
		}
		props[fields[0]] = replicationProperty{fields[1], fields[2]}
	}
	for _, name := range names {
		if _, ok := props[name]; !ok {
			return nil, ErrZFSUnavailable
		}
	}
	return props, nil
}
