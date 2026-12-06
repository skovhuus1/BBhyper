//go:build linux

package compute

import (
	"context"
	"encoding/base64"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
)

func TestNativeLiveMigrationNetwork(t *testing.T) {
	directory := os.Getenv("BBHYPER_TEST_MIGRATION_NETWORK")
	if directory == "" {
		t.Skip("requires two VLAN interfaces in disposable network namespaces")
	}
	source := LiveMigrationNetworkEndpoint{Address: netip.MustParseAddr("198.18.96.1"), Interface: "bbh-mig.72", VLAN: 72, MTU: 1450}
	destination := source
	destination.Address = netip.MustParseAddr("198.18.96.2")
	if os.Getenv("BBHYPER_TEST_MIGRATION_NETWORK_IPV6") == "1" {
		source.Address = netip.MustParseAddr("2001:db8:96::1")
		destination.Address = netip.MustParseAddr("2001:db8:96::2")
	}
	move := cluster.Handoff{ID: "4428afa3-4bed-4e49-9816-7dc5e2e8ff37", LiveMigration: true,
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: "6f313030-f529-473e-a118-007a45fcdf86", ID: "ed76f3ed-17be-464c-97be-5c0cae7329e1"},
			Owner: cluster.NodeBoot{NodeID: "26020a2e-bccd-4a05-8e61-023b79554f15", BootID: "434a572c-766a-4c28-b569-49915e4ea4b7"}, Generation: 1},
		Destination: cluster.NodeBoot{NodeID: "02465c40-10c7-4ae3-96b5-fb481ae28060", BootID: "bbcca6c9-21fe-49e3-8db7-0c12ffe77614"}}
	check := LiveMigrationNetworkCheck{Preparation: LiveMigrationPreparation{Handoff: move, DefinitionRevision: strings.Repeat("d", 64)},
		Network: LiveMigrationNetwork{Source: source, Destination: destination}}
	if !check.Valid() {
		t.Fatal("invalid native test plan")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	onDestination := os.Getenv("BBHYPER_TEST_MIGRATION_NETWORK_ROLE") == "destination"
	local, remote := source, destination
	if onDestination {
		local, remote = destination, source
	}
	options, err := LiveMigrationNetworkEndpoints(ctx)
	if err != nil || !slices.Contains(options, local) || slices.Contains(options, remote) {
		t.Fatalf("endpoint discovery should report only the local addresses: %+v, %v", options, err)
	}
	const receipt = "migration-network-offer.json"
	if onDestination {
		probe, err := listenLiveMigrationNetwork(ctx, check)
		if err != nil {
			t.Fatal(err)
		}
		defer probe.listener.Close()
		if err := writePrivateJobRecord(directory, receipt, probe.Offer()); err != nil {
			t.Fatal(err)
		}
		if err := probe.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		return
	}
	var offer LiveMigrationPeerOffer
	if err := readPrivateJobRecord(directory, receipt, &offer); err != nil || !check.ValidOffer(offer) {
		t.Fatalf("destination offer invalid: %v", err)
	}
	if os.Getenv("BBHYPER_TEST_MIGRATION_NETWORK_ROLE") == "closed" {
		if err := checkLiveMigrationNetwork(ctx, check, offer); !errors.Is(err, ErrLiveMigrationNetworkDown) {
			t.Fatalf("used offer still accepted connections: %v", err)
		}
		return
	}
	wrong := source
	wrong.VLAN++
	if err := checkMigrationLink(ctx, wrong); !errors.Is(err, ErrLiveMigrationNetworkVLAN) {
		t.Fatalf("wrong local VLAN was accepted: %v", err)
	}
	wrong = source
	wrong.MTU++
	if err := checkMigrationLink(ctx, wrong); !errors.Is(err, ErrLiveMigrationNetworkMTU) {
		t.Fatalf("wrong local MTU was accepted: %v", err)
	}
	wrong = source
	wrong.Address = destination.Address
	if err := checkMigrationLink(ctx, wrong); !errors.Is(err, ErrLiveMigrationNetworkAddress) {
		t.Fatalf("an address missing from the interface was accepted: %v", err)
	}
	wrongCheck := check
	wrongCheck.Preparation.Handoff.ID = NewID()
	if wrongCheck.ValidOffer(offer) {
		t.Fatal("an offer could be replayed for another operation")
	}
	wrongOffer := offer
	wrongOffer.Admission = base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if err := checkLiveMigrationNetwork(ctx, check, wrongOffer); !errors.Is(err, ErrLiveMigrationNetworkDown) {
		t.Fatalf("a TCP connection without the correct admission secret proved connectivity: %v", err)
	}
	if err := checkLiveMigrationNetwork(ctx, check, offer); err != nil {
		t.Fatalf("the selected interfaces could not confirm their migration connection: %v", err)
	}
}
