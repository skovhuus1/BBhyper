//go:build linux

package compute

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNativeLiveMigrationPeerTransport(t *testing.T) {
	bundle := os.Getenv("BBHYPER_TEST_MIGRATION_PEER_BUNDLE")
	if bundle == "" {
		t.Skip("run the live migration KVM probe with isolated TCP endpoints")
	}
	data, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	var plan LiveMigrationPeerPlan
	if err := json.Unmarshal(data, &plan.Stream); err != nil {
		t.Fatal(err)
	}
	plan.Source = netip.MustParseAddr("198.18.47.1")
	plan.Destination = netip.MustParseAddr("198.18.47.2")
	if os.Getenv("BBHYPER_TEST_MIGRATION_IPV6") == "1" {
		plan.Source = netip.MustParseAddr("2001:db8:47::1")
		plan.Destination = netip.MustParseAddr("2001:db8:47::2")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var file *os.File
	if plan.Stream.Receiving {
		file, err = receiveNativeMigrationPeer(t, ctx, plan, filepath.Dir(bundle))
	} else {
		file, err = dialNativeMigrationPeer(t, ctx, plan, filepath.Dir(bundle))
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	testNativeLiveMigrationStream(t, file, os.Getenv("BBHYPER_TEST_QMP_MIGRATION_MONITOR"), bundle)
}

func receiveNativeMigrationPeer(t *testing.T, ctx context.Context, plan LiveMigrationPeerPlan, directory string) (*os.File, error) {
	t.Helper()
	receiver, err := newLiveMigrationReceiver(t.Context(), plan)
	if err != nil {
		return nil, err
	}
	defer receiver.Close()
	if err := writePrivateJobRecord(directory, "peer-offer.json", receiver.Offer()); err != nil {
		return nil, err
	}
	return receiver.accept(ctx)
}

func dialNativeMigrationPeer(t *testing.T, ctx context.Context, plan LiveMigrationPeerPlan, directory string) (*os.File, error) {
	t.Helper()
	var offer LiveMigrationPeerOffer
	if err := readPrivateJobRecord(directory, "peer-offer.json", &offer); err != nil {
		return nil, err
	}
	if !offer.ValidFor(plan) {
		t.Fatal("the two endpoint plans did not form one direct connection")
	}
	wrongAddress := netip.MustParseAddr("198.18.47.3")
	if plan.Source.Is6() {
		wrongAddress = netip.MustParseAddr("2001:db8:47::3")
	}
	dialer := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(wrongAddress, 0))}
	intruder, err := dialer.DialContext(ctx, "tcp", offer.Address.String())
	if err != nil {
		t.Fatal(err)
	}
	_ = intruder.SetReadDeadline(time.Now().Add(time.Second))
	var received [1]byte
	_, err = intruder.Read(received[:])
	intruder.Close()
	if !errors.Is(err, io.EOF) {
		t.Fatalf("a TCP connection from another address was not rejected before admission: %v", err)
	}
	wrongOffer := offer
	var other [32]byte
	if _, err := rand.Read(other[:]); err != nil {
		t.Fatal(err)
	}
	wrongOffer.Admission = base64.RawURLEncoding.EncodeToString(other[:])
	if file, err := dialLiveMigrationReceiver(ctx, plan, wrongOffer); !errors.Is(err, ErrLiveMigrationPeer) {
		if file != nil {
			file.Close()
		}
		t.Fatalf("an incorrect admission secret did not fail before handing over the TCP socket: %v", err)
	}
	wrongPlan := plan
	wrongPlan.Stream.Peer = plan.Stream.Local
	if offer.ValidFor(wrongPlan) {
		t.Fatal("the offer was accepted for another peer invocation")
	}
	return dialLiveMigrationReceiver(ctx, plan, offer)
}
