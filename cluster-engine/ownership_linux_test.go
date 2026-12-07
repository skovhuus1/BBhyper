//go:build linux

package cluster

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

type testFencer func(context.Context, Handoff) (FenceProof, error)

func (f testFencer) Fence(ctx context.Context, handoff Handoff) (FenceProof, error) {
	return f(ctx, handoff)
}

func TestNativeOwnershipQuorum(t *testing.T) {
	binary := os.Getenv("BBHYPER_TEST_ETCD_BINARY")
	if binary == "" {
		t.Skip("requires an etcd binary for three disposable local members")
	}
	store, members, relays, authority, config := newOwnershipTestCluster(t, binary)
	ctx := t.Context()
	vm := VM{ClusterID: fixtureID(1), ID: fixtureID(2)}
	original := NodeBoot{NodeID: fixtureID(3), BootID: fixtureID(4)}
	destination := NodeBoot{NodeID: fixtureID(5), BootID: fixtureID(6)}
	claim, err := store.Bootstrap(ctx, vm, original)
	if err != nil {
		t.Fatal(err)
	}
	if repeated, err := store.Bootstrap(ctx, vm, original); err != nil || repeated != claim {
		t.Fatalf("bootstrap replay = %+v, %v", repeated, err)
	}
	if _, err := store.Bootstrap(ctx, vm, destination); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a second initial writer was accepted: %v", err)
	}
	if err := store.Authorize(ctx, claim); err != nil {
		t.Fatal(err)
	}
	if authority != "" {
		if err := AuthorizeNodeClaim(ctx, authority, original, claim); err != nil {
			t.Fatalf("the host could not use its installed quorum credentials: %v", err)
		}
		otherBoot := original
		otherBoot.BootID = fixtureID(13)
		if err := AuthorizeNodeClaim(ctx, authority, otherBoot, claim); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the host reused a claim from a previous boot: %v", err)
		}
		key := filepath.Join(authority, "client-key.pem")
		if err := os.Chmod(key, 0644); err != nil {
			t.Fatal(err)
		}
		if err := AuthorizeNodeClaim(ctx, authority, original, claim); !errors.Is(err, ErrOwnershipConfiguration) {
			t.Fatalf("the host accepted a readable client key: %v", err)
		}
		if err := os.Chmod(key, 0600); err != nil {
			t.Fatal(err)
		}
	}
	move := Handoff{ID: fixtureID(7), Previous: claim, Destination: destination}
	failedFence := testFencer(func(_ context.Context, received Handoff) (FenceProof, error) {
		if received != move {
			t.Fatalf("unexpected fencing scope: %+v", received)
		}
		return FenceProof{}, errors.New("test fence controller has not confirmed isolation")
	})
	if _, err := store.Transfer(ctx, move, failedFence); !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("unknown fencing result = %v", err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
		t.Fatalf("a new source startup was allowed during handoff: %v", err)
	}
	if err := store.Authorize(ctx, move.nextClaim()); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a destination startup was allowed before fencing: %v", err)
	}
	rejectCall := testFencer(func(context.Context, Handoff) (FenceProof, error) {
		t.Fatal("an unreserved or completed handoff reached the fence controller")
		return FenceProof{}, nil
	})
	competing := Handoff{ID: fixtureID(8), Previous: claim, Destination: NodeBoot{NodeID: fixtureID(9), BootID: fixtureID(10)}}
	if _, err := store.Transfer(ctx, competing, rejectCall); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("a second pending handoff was allowed: %v", err)
	}
	wrongBoot := testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		handoff.Previous.Owner.BootID = fixtureID(11)
		return FenceProof{Handoff: handoff, Evidence: "different-boot"}, nil
	})
	if _, err := store.Transfer(ctx, move, wrongBoot); !errors.Is(err, ErrFencingUnconfirmed) {
		t.Fatalf("proof for a different source boot was accepted: %v", err)
	}

	signalTestVotes(t, members[1:], syscall.SIGSTOP)
	waitForVoteLoss(t, store, vm)
	withoutQuorum, cancel := context.WithTimeout(ctx, 3*time.Second)
	_, err = store.Transfer(withoutQuorum, move, rejectCall)
	cancel()
	if !errors.Is(err, ErrConsensusUnavailable) {
		t.Fatalf("the isolated member confirmed an ownership operation: %v", err)
	}
	signalTestVotes(t, members[1:], syscall.SIGCONT)
	waitForOwnershipQuorum(t, store, vm, &move)
	lostAfterFence := testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		for _, relay := range relays {
			relay.setConnected(false)
		}
		return FenceProof{Handoff: handoff, Evidence: "verified-test-fence"}, nil
	})
	withoutQuorum, cancel = context.WithTimeout(ctx, 3*time.Second)
	_, err = store.Transfer(withoutQuorum, move, lostAfterFence)
	cancel()
	if !errors.Is(err, ErrConsensusUnavailable) {
		t.Fatalf("fencing without a quorum was enough to establish a new writer: %v", err)
	}
	for _, relay := range relays {
		relay.setConnected(true)
	}
	store, recovered := reopenOwnershipAfterPartition(t, config, move)
	var confirmed Fencer = testFencer(func(_ context.Context, handoff Handoff) (FenceProof, error) {
		return FenceProof{Handoff: handoff, Evidence: "verified-test-fence"}, nil
	})
	if recovered.completed(move) {
		if err := store.Authorize(ctx, move.nextClaim()); err != nil {
			t.Fatalf("the recovered ownership commit did not authorize the destination: %v", err)
		}
		if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the source could still write after the recovered commit: %v", err)
		}
		confirmed = rejectCall
	} else {
		if err := store.Authorize(ctx, move.nextClaim()); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the pending cutover assigned the destination: %v", err)
		}
		if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipInHandoff) {
			t.Fatalf("the pending cutover allowed the source to start: %v", err)
		}
	}
	next, err := store.Transfer(ctx, move, confirmed)
	if err != nil || next != move.nextClaim() {
		t.Fatalf("verified cutover = %+v, %v", next, err)
	}
	if err := store.Authorize(ctx, next); err != nil {
		t.Fatal(err)
	}
	if err := store.Authorize(ctx, claim); !errors.Is(err, ErrOwnershipConflict) {
		t.Fatalf("the old source was allowed to write after cutover: %v", err)
	}
	if authority != "" {
		if err := AuthorizeNodeClaim(ctx, authority, original, claim); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("the previous host's startup check accepted its stale claim: %v", err)
		}
		if err := AuthorizeNodeClaim(ctx, authority, destination, next); err != nil {
			t.Fatalf("the destination host's startup check rejected the committed claim: %v", err)
		}
		proof, adopted, err := ReadCompletedHostHandoff(ctx, authority, vm, destination, move.ID)
		if err != nil || proof != move || adopted != next {
			t.Fatalf("the destination could not recover its fencing proof and ownership: %+v, %+v, %v", proof, adopted, err)
		}
		otherBoot := destination
		otherBoot.BootID = fixtureID(20)
		if _, _, err := ReadCompletedHostHandoff(ctx, authority, vm, otherBoot, move.ID); !errors.Is(err, ErrOwnershipConflict) {
			t.Fatalf("a new boot reused the completed operation: %v", err)
		}
	}
	if resumed, err := store.Transfer(ctx, move, rejectCall); err != nil || resumed != next {
		t.Fatalf("completed handoff replay = %+v, %v", resumed, err)
	}
}

// A transaction can commit after the original client has lost its response.
// A fresh controller must recover the same reservation or its committed proof.
func reopenOwnershipAfterPartition(t *testing.T, config OwnershipConnection, move Handoff) (*OwnershipStore, Ownership) {
	t.Helper()
	deadline, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var last error
	for deadline.Err() == nil {
		for _, endpoint := range config.Endpoints {
			one := config
			one.Endpoints = []string{endpoint}
			probe, stop := context.WithTimeout(deadline, 2*time.Second)
			store, closeStore, err := OpenOwnershipStore(probe, one)
			if err == nil {
				record, err := store.Observe(probe, move.Previous.VM)
				if err == nil {
					stop()
					pending := record.Pending != nil && *record.Pending == move && record.Claim == move.Previous
					if !pending && !record.completed(move) {
						_ = closeStore()
						t.Fatalf("quorum recovered a different handoff: %+v", record)
					}
					t.Cleanup(func() { _ = closeStore() })
					return store, record
				}
				last = err
				_ = closeStore()
			} else {
				last = err
			}
			stop()
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("none of the restored voters confirmed the handoff: %v", last)
	return nil, Ownership{}
}

func waitForVoteLoss(t *testing.T, store *OwnershipStore, vm VM) {
	t.Helper()
	deadline, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	for deadline.Err() == nil {
		probe, cancel := context.WithTimeout(deadline, time.Second)
		_, err := store.Observe(probe, vm)
		cancel()
		if errors.Is(err, ErrConsensusUnavailable) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("etcd kept confirming fresh ownership reads without a majority")
}

func signalTestVotes(t *testing.T, members []*os.Process, signal syscall.Signal) {
	t.Helper()
	for _, member := range members {
		if err := member.Signal(signal); err != nil {
			t.Fatal(err)
		}
	}
}

func waitForOwnershipQuorum(t *testing.T, store *OwnershipStore, vm VM, pending *Handoff) {
	t.Helper()
	deadline, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	for {
		probe, cancel := context.WithTimeout(deadline, time.Second)
		entry, err := store.Observe(probe, vm)
		cancel()
		if pending == nil && errors.Is(err, ErrOwnershipMissing) {
			return
		}
		if pending != nil && err == nil && entry.Pending != nil && *entry.Pending == *pending {
			return
		}
		if deadline.Err() != nil {
			t.Fatalf("etcd quorum did not restore expected state: %+v, %v", entry, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func newOwnershipTestCluster(t *testing.T, binary string) (*OwnershipStore, []*os.Process, []*testPeerRelay, string, OwnershipConnection) {
	store, members, relays, authority, config, _ := newOwnershipTestClusterWithObserver(t, binary)
	return store, members, relays, authority, config
}

func newOwnershipTestClusterWithObserver(t *testing.T, binary string) (*OwnershipStore, []*os.Process, []*testPeerRelay, string, OwnershipConnection, tls.Certificate) {
	t.Helper()
	store, members, relays, authority, config, observer, signer := newOwnershipTestClusterWithObserverSigner(t, binary)
	clear(signer)
	return store, members, relays, authority, config, observer
}

func newOwnershipTestClusterWithObserverSigner(t *testing.T, binary string) (*OwnershipStore, []*os.Process, []*testPeerRelay, string, OwnershipConnection, tls.Certificate, []byte) {
	t.Helper()
	trust, certificate, tlsOptions, ca, observer, signer := ownershipTestCertificatesWithSigner(t)
	t.Cleanup(func() { clear(signer) })
	var names, peers, clients, advertised, membership []string
	var relays []*testPeerRelay
	var reservations [][2]net.Listener
	for i := range 3 {
		name := fmt.Sprintf("member-%d", i+1)
		peer, client := reserveTestEndpoint(t), reserveTestEndpoint(t)
		reservations = append(reservations, [2]net.Listener{peer, client})
		names = append(names, name)
		peers = append(peers, "http://"+peer.Addr().String())
		clients = append(clients, "https://"+client.Addr().String())
		relay := startPeerRelay(t, peer.Addr().String())
		relays = append(relays, relay)
		advertised = append(advertised, "http://"+relay.listener.Addr().String())
		membership = append(membership, name+"="+advertised[i])
	}
	var members []*os.Process
	for i, name := range names {
		ctx, cancel := context.WithCancel(t.Context())
		data := t.TempDir()
		output, err := os.Create(filepath.Join(data, "etcd.log"))
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		args := []string{"--name", name, "--data-dir", filepath.Join(data, "data"),
			"--initial-cluster", strings.Join(membership, ","), "--initial-cluster-state", "new", "--initial-cluster-token", fixtureID(12),
			"--initial-advertise-peer-urls", advertised[i], "--listen-peer-urls", peers[i],
			"--advertise-client-urls", clients[i], "--listen-client-urls", clients[i], "--log-level", "error"}
		cmd := exec.CommandContext(ctx, binary, append(args, tlsOptions...)...)
		cmd.Stdout, cmd.Stderr = output, output
		for _, listener := range reservations[i] {
			_ = listener.Close()
		}
		if err := cmd.Start(); err != nil {
			cancel()
			output.Close()
			t.Fatal(err)
		}
		members = append(members, cmd.Process)
		t.Cleanup(func() {
			_ = cmd.Process.Signal(syscall.SIGCONT)
			cancel()
			_ = cmd.Wait()
			output.Close()
			if t.Failed() {
				if content, err := os.ReadFile(output.Name()); err == nil && len(content) != 0 {
					t.Logf("%s etcd log:\n%s", name, content)
				}
			}
		})
	}
	client, err := clientv3.New(clientv3.Config{Endpoints: clients[:1], DialTimeout: 2 * time.Second,
		TLS: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: trust, Certificates: []tls.Certificate{certificate}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	probe, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	identity, err := client.Get(probe, ownershipPrefix)
	if err != nil || identity.Header == nil || identity.Header.ClusterId == 0 {
		t.Fatalf("disposable cluster identity unavailable: %+v, %v", identity, err)
	}
	config := OwnershipConnection{Endpoints: clients[:1], ClusterID: identity.Header.ClusterId, Trust: trust, ClientCert: certificate}
	wrong := config
	wrong.ClusterID ^= 1 << 63
	if _, closeWrong, err := OpenOwnershipStore(t.Context(), wrong); !errors.Is(err, ErrConsensusIdentity) {
		if closeWrong != nil {
			_ = closeWrong()
		}
		t.Fatalf("the client accepted a different etcd cluster: %v", err)
	}
	store, closeStore, err := OpenOwnershipStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = closeStore() })
	waitForOwnershipQuorum(t, store, VM{ClusterID: fixtureID(1), ID: fixtureID(2)}, nil)
	var authority string
	if os.Geteuid() == 0 {
		authority = writeHostOwnershipFixture(t, config, ca)
	}
	config.Endpoints = clients
	return store, members, relays, authority, config, observer, signer
}

func writeHostOwnershipFixture(t *testing.T, config OwnershipConnection, ca []byte) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(hostOwnershipConfig{ClusterID: fixtureID(1), EtcdClusterID: config.ClusterID, Endpoints: config.Endpoints})
	if err != nil {
		t.Fatal(err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(config.ClientCert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range map[string][]byte{
		"quorum.json":    data,
		"ca.pem":         pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca}),
		"client.pem":     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: config.ClientCert.Certificate[0]}),
		"client-key.pem": pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}),
	} {
		if err := os.WriteFile(filepath.Join(directory, name), contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func ownershipTestCertificates(t *testing.T) (*x509.CertPool, tls.Certificate, []string, []byte, tls.Certificate) {
	trust, identity, options, ca, observer, key := ownershipTestCertificatesWithSigner(t)
	clear(key)
	return trust, identity, options, ca, observer
}

func ownershipTestCertificatesWithSigner(t *testing.T) (*x509.CertPool, tls.Certificate, []string, []byte, tls.Certificate, []byte) {
	t.Helper()
	rootPub, rootKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(rootKey)
	root := &x509.Certificate{SerialNumber: big.NewInt(1), BasicConstraintsValid: true, IsCA: true,
		KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, rootPub, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err = x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}
	issue := func(serial int64, commonName string, usages ...x509.ExtKeyUsage) tls.Certificate {
		t.Helper()
		public, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: commonName}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: usages,
			NotBefore: root.NotBefore, NotAfter: root.NotAfter}
		der, err := x509.CreateCertificate(rand.Reader, leaf, root, public, rootKey)
		if err != nil {
			t.Fatal(err)
		}
		return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: private}
	}
	files := t.TempDir()
	write := func(name, kind string, data []byte) string {
		t.Helper()
		filename := filepath.Join(files, name)
		if err := os.WriteFile(filename, pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: data}), 0600); err != nil {
			t.Fatal(err)
		}
		return filename
	}
	server := issue(2, "test quorum", x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth)
	serverKey, err := x509.MarshalPKCS8PrivateKey(server.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	trust := x509.NewCertPool()
	trust.AddCert(root)
	signingKey, err := x509.MarshalPKCS8PrivateKey(rootKey)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(signingKey)
	return trust, issue(3, fixtureID(33), x509.ExtKeyUsageClientAuth), []string{
			"--client-cert-auth", "--trusted-ca-file", write("ca.pem", "CERTIFICATE", rootDER),
			"--cert-file", write("server.pem", "CERTIFICATE", server.Certificate[0]),
			"--key-file", write("server-key.pem", "PRIVATE KEY", serverKey),
		}, rootDER, issue(4, fixtureID(37), x509.ExtKeyUsageClientAuth),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: signingKey})
}

type testPeerRelay struct {
	listener  net.Listener
	backend   string
	mu        sync.Mutex
	connected bool
	streams   map[net.Conn]net.Conn
}

func startPeerRelay(t *testing.T, backend string) *testPeerRelay {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	relay := &testPeerRelay{listener: listener, backend: backend, connected: true, streams: make(map[net.Conn]net.Conn)}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go relay.forward(connection)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		relay.setConnected(false)
	})
	return relay
}

func (relay *testPeerRelay) forward(client net.Conn) {
	defer client.Close()
	backend, err := net.DialTimeout("tcp4", relay.backend, time.Second)
	if err != nil {
		return
	}
	defer backend.Close()
	relay.mu.Lock()
	if !relay.connected {
		relay.mu.Unlock()
		return
	}
	relay.streams[client] = backend
	relay.mu.Unlock()
	defer func() {
		relay.mu.Lock()
		delete(relay.streams, client)
		relay.mu.Unlock()
	}()
	go func() {
		_, _ = io.Copy(backend, client)
		_ = backend.Close()
	}()
	_, _ = io.Copy(client, backend)
}

func (relay *testPeerRelay) setConnected(connected bool) {
	relay.mu.Lock()
	defer relay.mu.Unlock()
	relay.connected = connected
	if !connected {
		for client, backend := range relay.streams {
			_ = client.Close()
			_ = backend.Close()
		}
	}
}

func reserveTestEndpoint(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func fixtureID(sequence int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", sequence) }
