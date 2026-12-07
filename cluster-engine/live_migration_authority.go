package cluster

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"time"

	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"
)

var ErrLiveMigrationAuthority = errors.New("the live migration quorum identity or scope is invalid")

const MaxLiveMigrationCSR = 8 << 10

type LiveMigrationQuorumScope struct {
	ClusterID string `json:"clusterId"`
}

func (scope LiveMigrationQuorumScope) Valid() bool { return uuidPattern.MatchString(scope.ClusterID) }

func (scope LiveMigrationQuorumScope) Principal() string {
	return "bbh-live-migration-" + scope.ClusterID
}

func (scope LiveMigrationQuorumScope) ValidConnection(config OwnershipConnection) bool {
	if !scope.Valid() || config.ClusterID == 0 || config.Trust == nil || len(config.Endpoints) == 0 ||
		len(config.ClientCert.Certificate) == 0 || config.ClientCert.PrivateKey == nil {
		return false
	}
	leaf, err := x509.ParseCertificate(config.ClientCert.Certificate[0])
	return err == nil && !leaf.IsCA && leaf.Subject.CommonName == scope.Principal() &&
		slices.Equal(leaf.ExtKeyUsage, []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth})
}

func NewLiveMigrationQuorumRequest(scope LiveMigrationQuorumScope) (csr, key []byte, err error) {
	if !scope.Valid() {
		return nil, nil, ErrLiveMigrationAuthority
	}
	return newQuorumCSR(scope.Principal(), "")
}

func SignLiveMigrationQuorumRequest(scope LiveMigrationQuorumScope, csr, ca, key []byte) ([]byte, error) {
	if !scope.Valid() || len(csr) == 0 || len(csr) > MaxLiveMigrationCSR {
		return nil, ErrLiveMigrationAuthority
	}
	block, tail := pem.Decode(csr)
	if block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(tail)) != 0 {
		return nil, ErrLiveMigrationAuthority
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || request.CheckSignature() != nil || request.Subject.CommonName != scope.Principal() || !matchQuorumCSRHost(request, "") {
		return nil, ErrLiveMigrationAuthority
	}
	if _, ok := request.PublicKey.(ed25519.PublicKey); !ok {
		return nil, ErrLiveMigrationAuthority
	}
	now := time.Now().UTC()
	signer, err := quorumSigner(ca, key, now)
	if err != nil {
		return nil, err
	}
	return signer.issue(request, now, x509.ExtKeyUsageClientAuth)
}

// LiveMigrationAuthority exposes the live handoff operations for a single
// cluster. It has no access to etcd membership administration.
type LiveMigrationAuthority struct {
	scope LiveMigrationQuorumScope
	store *OwnershipStore
}

func OpenLiveMigrationAuthority(ctx context.Context, scope LiveMigrationQuorumScope, config OwnershipConnection) (*LiveMigrationAuthority, func() error, error) {
	if !scope.ValidConnection(config) {
		return nil, nil, ErrLiveMigrationAuthority
	}
	client, err := openPinnedLiveMigrationClient(ctx, config, func(probe context.Context, client *clientv3.Client) error {
		read, err := client.Get(probe, ownershipPrefix+scope.ClusterID+"/", clientv3.WithPrefix(), clientv3.WithCountOnly())
		if err != nil {
			return err
		}
		if read.Header == nil || read.Header.ClusterId != config.ClusterID {
			return ErrConsensusIdentity
		}
		// AuthStatus is administrative when etcd authentication is enabled.
		// A successful call means this identity is not a restricted writer.
		if _, err := client.AuthStatus(probe); !errors.Is(err, rpctypes.ErrPermissionDenied) {
			if err != nil {
				return err
			}
			return ErrLiveMigrationAuthority
		}
		presence, err := client.Get(probe, hostPresencePrefix+scope.ClusterID+"/", clientv3.WithPrefix(), clientv3.WithCountOnly())
		if err != nil {
			return err
		}
		if presence.Header == nil || presence.Header.ClusterId != config.ClusterID {
			return ErrConsensusIdentity
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return &LiveMigrationAuthority{scope: scope, store: newOwnershipStore(client.KV, config.ClusterID)}, client.Close, nil
}

func openPinnedLiveMigrationClient(ctx context.Context, config OwnershipConnection,
	verify func(context.Context, *clientv3.Client) error,
) (*clientv3.Client, error) {
	var last error
	for _, endpoint := range config.Endpoints {
		candidate := config
		candidate.Endpoints = []string{endpoint}
		client, err := newQuorumClient(candidate)
		if err != nil {
			return nil, err
		}
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = verify(probe, client)
		cancel()
		if err == nil {
			// Use this verified member for all writes in the current job
			// attempt. A later attempt may choose another verified member.
			return client, nil
		}
		_ = client.Close()
		if errors.Is(err, ErrConsensusIdentity) || errors.Is(err, ErrLiveMigrationAuthority) {
			return nil, err
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	if last == nil {
		return nil, ErrLiveMigrationAuthority
	}
	return nil, fmt.Errorf("%w: %w", ErrConsensusUnavailable, last)
}

func (authority *LiveMigrationAuthority) scopes(move Handoff) bool {
	return move.ValidForLiveMigration() && move.Previous.VM.ClusterID == authority.scope.ClusterID
}

// VMOwner reads the committed or pending ownership of an enrolled VM.
func (authority *LiveMigrationAuthority) VMOwner(ctx context.Context, vmID string) (Ownership, error) {
	return authority.store.Observe(ctx, VM{ClusterID: authority.scope.ClusterID, ID: vmID})
}

func (authority *LiveMigrationAuthority) VMRegistrationBoot(ctx context.Context, vmID, nodeID string) (NodeBoot, error) {
	vm := VM{ClusterID: authority.scope.ClusterID, ID: vmID}
	if !vm.valid() || !uuidPattern.MatchString(nodeID) {
		return NodeBoot{}, ErrOwnershipConflict
	}
	boot, _, err := authority.store.registrationBoot(ctx, vm, nodeID)
	return boot, err
}

// RegisterInitialVMOwner commits ownership only after the selected enrolled
// host has confirmed its protected VM definition through the controller.
func (authority *LiveMigrationAuthority) RegisterInitialVMOwner(ctx context.Context, vmID, nodeID string,
	registration InitialOwnershipRegistration, protect func(Claim) error,
) (Claim, error) {
	vm := VM{ClusterID: authority.scope.ClusterID, ID: vmID}
	if !vm.valid() || !uuidPattern.MatchString(nodeID) || !registration.valid() || protect == nil {
		return Claim{}, ErrOwnershipConflict
	}
	receipt, err := authority.store.initialRegistrationReceipt(ctx, vm, nodeID, registration)
	if err != nil || receipt.Valid() {
		return receipt, err
	}
	boot, err := authority.VMRegistrationBoot(ctx, vmID, nodeID)
	if err != nil {
		return Claim{}, err
	}
	claim := Claim{VM: vm, Owner: boot, Generation: 1}
	if err := authority.store.registerInitialOwner(ctx, claim, &registration, func() error { return protect(claim) }); err != nil {
		// If another attempt succeeded during this one, recover only the
		// exact receipt. A different registration can never be substituted.
		if receipt, check := authority.store.initialRegistrationReceipt(ctx, vm, nodeID, registration); check == nil && receipt.Valid() {
			return receipt, nil
		}
		return Claim{}, err
	}
	return claim, nil
}

func (authority *LiveMigrationAuthority) ReserveLiveMigration(ctx context.Context, move Handoff) error {
	if !authority.scopes(move) {
		return ErrOwnershipConflict
	}
	return authority.store.ReserveLiveMigration(ctx, move)
}

func (authority *LiveMigrationAuthority) SealLiveMigrationCutover(ctx context.Context, move Handoff, ready func(context.Context, Handoff) error) error {
	if !authority.scopes(move) {
		return ErrOwnershipConflict
	}
	return authority.store.SealLiveMigrationCutover(ctx, move, ready)
}

func (authority *LiveMigrationAuthority) BeginLiveMigrationCancellation(ctx context.Context, move Handoff) error {
	if !authority.scopes(move) {
		return ErrOwnershipConflict
	}
	return authority.store.BeginLiveMigrationCancellation(ctx, move)
}

func (authority *LiveMigrationAuthority) CancelLiveMigration(ctx context.Context, move Handoff, cancelSource, discardDestination func(context.Context, Handoff) error) error {
	if !authority.scopes(move) {
		return ErrOwnershipConflict
	}
	return authority.store.CancelLiveMigration(ctx, move, cancelSource, discardDestination)
}

func (authority *LiveMigrationAuthority) CommitLiveMigration(ctx context.Context, move Handoff, fencer Fencer) (Claim, error) {
	if !authority.scopes(move) {
		return Claim{}, ErrOwnershipConflict
	}
	return authority.store.CommitLiveMigration(ctx, move, fencer)
}

// GrantLiveMigrationQuorum configures a passwordless identity scoped to one
// cluster. Only ownership and live migration records are writable.
func GrantLiveMigrationQuorum(ctx context.Context, scope LiveMigrationQuorumScope, administrator OwnershipConnection) error {
	if !scope.Valid() {
		return ErrLiveMigrationAuthority
	}
	client, err := openPinnedLiveMigrationClient(ctx, administrator, func(probe context.Context, client *clientv3.Client) error {
		status, err := client.AuthStatus(probe)
		if err != nil {
			return err
		}
		if status.Header == nil || status.Header.ClusterId != administrator.ClusterID {
			return ErrConsensusIdentity
		}
		if !status.Enabled {
			return ErrLiveMigrationAuthority
		}
		return nil
	})
	if err != nil {
		return err
	}
	defer client.Close()
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return grantLiveMigrationQuorumRole(probe, client, scope)
}

func grantLiveMigrationQuorumRole(ctx context.Context, client *clientv3.Client, scope LiveMigrationQuorumScope) error {
	name := scope.Principal()
	user, err := client.UserGet(ctx, name)
	if err != nil && !errors.Is(err, rpctypes.ErrUserNotFound) {
		return err
	}
	if user != nil && len(user.Roles) != 0 && !slices.Equal(user.Roles, []string{name}) {
		return ErrLiveMigrationAuthority
	}
	role, err := client.RoleGet(ctx, name)
	if errors.Is(err, rpctypes.ErrRoleNotFound) {
		if _, err := client.RoleAdd(ctx, name); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	type permissionRange struct {
		end  string
		kind clientv3.PermissionType
	}
	missing := map[string]permissionRange{}
	for prefix, kind := range map[string]clientv3.PermissionType{
		ownershipPrefix:     clientv3.PermissionType(clientv3.PermReadWrite),
		liveMigrationPrefix: clientv3.PermissionType(clientv3.PermReadWrite),
		hostPresencePrefix:  clientv3.PermissionType(clientv3.PermRead),
		haProtectionPrefix:  clientv3.PermissionType(clientv3.PermRead),
	} {
		key := prefix + scope.ClusterID + "/"
		missing[key] = permissionRange{clientv3.GetPrefixRangeEnd(key), kind}
	}
	placement := hostPlacementPrefix(scope.ClusterID)
	missing[placement] = permissionRange{clientv3.GetPrefixRangeEnd(placement), clientv3.PermissionType(clientv3.PermReadWrite)}
	if role != nil {
		for _, permission := range role.Perm {
			key := string(permission.Key)
			required, expected := missing[key]
			if !expected || string(permission.RangeEnd) != required.end || clientv3.PermissionType(permission.PermType) != required.kind {
				return ErrLiveMigrationAuthority
			}
			delete(missing, key)
		}
	}
	for key, required := range missing {
		if _, err := client.RoleGrantPermission(ctx, name, key, required.end, required.kind); err != nil {
			return err
		}
	}
	if user == nil {
		if _, err := client.UserAddWithOptions(ctx, name, "", &clientv3.UserAddOptions{NoPassword: true}); err != nil {
			return err
		}
	} else if len(user.Roles) == 1 {
		return nil
	}
	_, err = client.UserGrantRole(ctx, name, name)
	return err
}
