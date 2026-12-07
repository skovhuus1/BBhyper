//go:build linux

package compute

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtualization-platform/cluster-engine"
	"virtualization-platform/storage-engine"
)

func TestNativeLiveMigrationEncryptedDisk(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_QEMU") != "1" {
		t.Skip("run with BBHYPER_TEST_QEMU=1 on Linux with QEMU and binutils")
	}
	for _, mode := range []string{"seal-disk", "move-running-guest", "recover-seal", "cancel-source"} {
		t.Run(mode, func(t *testing.T) { testNativeLiveMigrationEncryptedDisk(t, mode) })
	}
}

func testNativeLiveMigrationEncryptedDisk(t *testing.T, mode string) {
	t.Helper()
	handoff := mode == "move-running-guest" || mode == "recover-seal"
	abort := mode == "cancel-source"
	dir, err := os.MkdirTemp("/tmp", "bbh-disk-tls-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	const diskSize = 32 << 20
	source := createMirrorDisk(t, filepath.Join(dir, "source.raw"))
	target := createMirrorDisk(t, filepath.Join(dir, "target.raw"))
	if _, err := source.WriteAt(buildDiskMirrorGuest(t), 0); err != nil {
		t.Fatal(err)
	}
	seed := bytes.Repeat([]byte{0x3c, 0x11, 0x7f, 0xf0}, 16*1024)
	if _, err := source.WriteAt(seed, 4<<20); err != nil {
		t.Fatal(err)
	}
	move := cluster.Handoff{ID: NewID(), LiveMigration: true,
		Previous: cluster.Claim{VM: cluster.VM{ClusterID: NewID(), ID: NewID()}, Generation: 1,
			Owner: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}},
		Destination: cluster.NodeBoot{NodeID: NewID(), BootID: NewID()}}
	sourceVM := LiveMigrationVMRequest{Handoff: move, DefinitionRevision: strings.Repeat("a", 64), Invocation: strings.Repeat("b", 32)}
	targetVM := sourceVM
	targetVM.Invocation = strings.Repeat("c", 32)
	targetVM.DestinationDisk = storage.VMVolumeRef{PoolGUID: "12", VolumeGUID: "52"}
	sender, receiver := newMigrationTLSFixture(t, sourceVM, targetVM)
	client, server, err := SignLiveMigrationTLS(sender.Request(), receiver.Request())
	if err != nil {
		t.Fatal(err)
	}
	untrustedClient, _, err := SignLiveMigrationTLS(sender.Request(), receiver.Request())
	if err != nil {
		t.Fatal(err)
	}
	credentials := func(path string, identity *LiveMigrationTLSIdentity, signed LiveMigrationTLSCertificate) string {
		t.Helper()
		return writeNativeMigrationDiskTLS(t, filepath.Join(dir, path), identity, signed)
	}
	clientTLS := credentials("client", sender, client)
	badClientTLS := credentials("wrong-ca", sender, untrustedClient)
	serverTLS := credentials("server", receiver, server)
	dstName := receiver.Request().DNSName()
	sourceIP, targetIP := netip.MustParseAddr("192.0.2.31"), netip.MustParseAddr("192.0.2.32")
	receivingPlan := LiveMigrationPeerPlan{
		Source: sourceIP, Destination: targetIP,
		Network: LiveMigrationNetwork{
			Source:      LiveMigrationNetworkEndpoint{Address: sourceIP, Interface: "migrate0", MTU: 1500},
			Destination: LiveMigrationNetworkEndpoint{Address: targetIP, Interface: "migrate0", MTU: 1500},
		},
		Stream: LiveMigrationStream{Local: targetVM, Peer: sourceVM, Receiving: true, TLS: server, PeerCertificate: client.Certificate},
	}
	// This credential set trusts the correct server but has a client leaf
	// issued by a different CA.
	trustedCA, err := os.ReadFile(filepath.Join(clientTLS, "ca-cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badClientTLS, "ca-cert.pem"), trustedCA, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	from, srcDisk, sourceExited := launchMigrationDiskVM(t, ctx, dir, "source", source, move.ID, "51", diskSize, false)
	to, dstDisk, _ := launchMigrationDiskVM(t, ctx, dir, "target", target, move.ID, "52", diskSize, true)
	command := func(socket, name string) {
		t.Helper()
		if err := withMonitor(ctx, socket, func(m *qmp) error { return m.call(name, nil) }); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	guest := dialMirrorGuest(t, ctx, serialSocketForMonitor(from))
	defer guest.Close()
	if err := guest.SetDeadline(time.Now().Add(40 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ack := func(connection net.Conn, expected byte) {
		t.Helper()
		var reply [1]byte
		if _, err := io.ReadFull(connection, reply[:]); err != nil || reply[0] != expected {
			t.Fatalf("guest write acknowledgement %d, want %d: %v", reply[0], expected, err)
		}
	}
	guestWrite := func(connection net.Conn, value byte) {
		t.Helper()
		if _, err := connection.Write([]byte{value}); err != nil {
			t.Fatal(err)
		}
		ack(connection, value)
	}
	command(from, "cont")
	ack(guest, 'B')
	guestWrite(guest, 1)

	bind := netip.MustParseAddr("127.0.0.1")
	binding := receivingPlan.Binding()
	wrongDisk := dstDisk
	wrongDisk.disk.Volume = "53"
	err = withMonitor(ctx, to, func(m *qmp) error {
		_, err := wrongDisk.offerExport(ctx, m, dir, bind, "", binding, func(*os.File) error {
			t.Error("attempted to open a listener for a different disk")
			return nil
		})
		return err
	})
	if !errors.Is(err, errDiskMirrorUnconfirmed) {
		t.Fatalf("export accepted another volume: %v", err)
	}

	lostReply := errors.New("export reply lost")
	err = withMonitor(ctx, to, func(m *qmp) error {
		_, err := dstDisk.offerExport(ctx, m, dir, bind, "", binding, func(listener *os.File) error {
			if err := dstDisk.startExport(m, listener, serverTLS); err != nil {
				return err
			}
			return lostReply
		})
		return err
	})
	if !errors.Is(err, lostReply) {
		t.Fatal(migrationDiskTestError(err))
	}
	var saved liveMigrationDiskOfferRecord
	var reply LiveMigrationDiskOffer
	if err := readPrivateJobRecord(dir, liveMigrationDiskOfferName(move.ID), &saved); err != nil {
		t.Fatal(err)
	}
	err = withMonitor(ctx, to, func(m *qmp) error {
		unexpectedStart := func(*os.File) error {
			t.Error("retry attempted to replace the listener")
			return errLiveMigrationDisk
		}
		if _, err := dstDisk.offerExport(ctx, m, dir, bind, "", strings.Repeat("b", 64), unexpectedStart); !errors.Is(err, errLiveMigrationDisk) {
			return fmt.Errorf("listener accepted another peer binding: %v", err)
		}
		var err error
		reply, err = dstDisk.offerExport(ctx, m, dir, bind, "", binding, unexpectedStart)
		return err
	})
	if err != nil || saved.Confirmed || reply != saved.Offer || reply.Address.Addr() != bind || reply.Address.Port() == 0 {
		t.Fatalf("retry did not return the saved listener: %+v, %v", reply, err)
	}

	start := func(monitor *qmp, keyDir, peerName string, attachOnly bool) error {
		stream, err := dialLiveMigrationDisk(ctx, reply.Address, bind, "")
		if err != nil {
			return err
		}
		defer stream.Close()
		if attachOnly {
			return srcDisk.attachMirrorTarget(monitor, stream, keyDir, peerName)
		}
		return srcDisk.startMirror(monitor, stream, keyDir, peerName)
	}
	for _, invalid := range []struct{ path, hostname string }{
		{clientTLS, "different-receiver.migration.bbhyper"},
		{badClientTLS, dstName},
	} {
		err := withMonitor(ctx, from, func(monitor *qmp) error {
			return start(monitor, invalid.path, invalid.hostname, false)
		})
		var rejection qmpRejection
		if !errors.As(err, &rejection) || rejection.command != "blockdev-add" {
			t.Fatalf("mirror did not reject invalid peer credentials during the connection: %v", migrationDiskTestError(err))
		}
		if got := readMirrorGuestValue(t, target); got != 0 {
			t.Fatalf("rejected connection wrote %d to the destination", got)
		}
	}
	lostSourceReply := errors.New("source reply lost")
	err = withMonitor(ctx, from, func(monitor *qmp) error {
		_, err := srcDisk.connectMirror(monitor, dir, sourceVM, reply, func() error {
			if err := start(monitor, clientTLS, dstName, !handoff && !abort); err != nil {
				return err
			}
			return lostSourceReply
		})
		return err
	})
	if !errors.Is(err, lostSourceReply) {
		t.Fatal(migrationDiskTestError(err))
	}
	unexpectedSourceStart := func() error {
		t.Error("attempted to create another source connection")
		return errLiveMigrationDisk
	}
	changedOffer := reply
	changedOffer.Binding = strings.Repeat("c", 64)
	err = withMonitor(ctx, from, func(monitor *qmp) error {
		_, err := srcDisk.connectMirror(monitor, dir, sourceVM, changedOffer, unexpectedSourceStart)
		return err
	})
	if !errors.Is(err, cluster.ErrOwnershipConflict) {
		t.Fatalf("source accepted a changed offer: %v", err)
	}
	if err := observeMirror(ctx, from, func(monitor *qmp) (bool, error) {
		progress, err := srcDisk.connectMirror(monitor, dir, sourceVM, reply, unexpectedSourceStart)
		if err != nil {
			return false, err
		}
		if progress.Source != sourceVM || progress.Offer != reply {
			t.Errorf("status referred to a different source or offer: %+v", progress)
		}
		return progress.State == LiveMigrationDiskSynchronized, nil
	}); err != nil {
		t.Fatal(err)
	}
	if abort {
		guestWrite(guest, 2)
		err := withMonitor(ctx, from, func(monitor *qmp) error {
			wrong := sourceVM
			wrong.Invocation = strings.Repeat("d", 32)
			if err := cancelLiveMigrationSourceMirror(ctx, monitor, dir, wrong); !errors.Is(err, cluster.ErrOwnershipConflict) {
				return fmt.Errorf("cancellation accepted a different source invocation: %v", err)
			}
			if err := cancelLiveMigrationSourceMirror(ctx, monitor, dir, sourceVM); err != nil {
				return err
			}
			if err := cancelLiveMigrationSourceMirror(ctx, monitor, dir, sourceVM); err != nil {
				return err
			}
			_, err := srcDisk.connectMirror(monitor, dir, sourceVM, reply, unexpectedSourceStart)
			if !errors.Is(err, ErrLiveMigrationTransferFailed) {
				return fmt.Errorf("cancelled mirror was available for restart: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
		if err := withMonitor(ctx, to, dstDisk.stopExport); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
		lastTargetValue := readMirrorGuestValue(t, target)
		guestWrite(guest, 3)
		verifyMirrorDisk(t, source, 3, seed, 4<<20)
		verifyMirrorDisk(t, target, lastTargetValue, seed, 4<<20)
		return
	}
	tryUnexpectedIntent := func() error {
		t.Error("recorded a disk seal without a verified pause")
		return errLiveMigrationDisk
	}
	err = withMonitor(ctx, from, func(m *qmp) error {
		return srcDisk.drainPausedMirror(ctx, m, false, tryUnexpectedIntent)
	})
	if !errors.Is(err, errLiveMigrationDisk) {
		t.Fatalf("sealed disk while the source was still running: %v", err)
	}
	guestWrite(guest, 2)
	if handoff {
		err := withMonitor(ctx, to, func(m *qmp) error {
			_, err := dstDisk.finalizeReceiver(m, dir, LiveMigrationDiskFinalization{Destination: targetVM, Binding: binding},
				func() error { t.Fatal("flushed the export before RAM arrived"); return nil }, receiver.SignDiskFinalization)
			return err
		})
		if !errors.Is(err, cluster.ErrLiveMigrationNotReady) {
			t.Fatalf("the destination finalized before receiving RAM: %v", err)
		}
		if err := withMonitor(ctx, from, func(m *qmp) error {
			return verifyLiveMigrationSourceMirrorReady(m, dir, sourceVM, nil)
		}); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
		startNativeDiskMigrationMemory(t, ctx, from, to, move.ID, clientTLS, serverTLS, dstName)
		waitNativeDiskMigrationState(t, ctx, from, "pre-switchover")
	} else {
		command(from, "stop")
	}
	pauseObserved := time.Now()
	switch {
	case mode == "recover-seal":
		testNativeLiveMigrationSealReplay(t, ctx, srcDisk, from, dir, sourceVM)
	case handoff:
		if err := withMonitor(ctx, from, func(m *qmp) error {
			return sealLiveMigrationSourceDisk(ctx, m, dir, sourceVM)
		}); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
	default:
		if err := withMonitor(ctx, from, func(m *qmp) error {
			if err := srcDisk.drainPausedMirror(ctx, m, false, func() error { return nil }); err != nil {
				return err
			}
			return srcDisk.removeCancelledMirror(m, true)
		}); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
	}
	// A confirmed NBD endpoint must never open again after it has closed.
	if !handoff {
		if err := withMonitor(ctx, to, dstDisk.stopExport); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
		err := withMonitor(ctx, to, func(m *qmp) error {
			_, err := dstDisk.offerExport(ctx, m, dir, bind, "", binding, func(*os.File) error {
				t.Error("attempted to reopen a finished export")
				return nil
			})
			return err
		})
		if !errors.Is(err, errLiveMigrationDisk) {
			t.Fatalf("reopened a finished export: %v", err)
		}
	}
	digest := func(disk *os.File) [sha256.Size]byte {
		t.Helper()
		hash := sha256.New()
		if _, err := io.Copy(hash, io.NewSectionReader(disk, 0, diskSize)); err != nil {
			t.Fatal(err)
		}
		return [sha256.Size]byte(hash.Sum(nil))
	}
	if digest(source) != digest(target) {
		t.Fatal("source and destination disks differ after the paused seal")
	}
	verifyMirrorDisk(t, target, 2, seed, 4<<20)

	if !handoff {
		command(from, "cont")
		guestWrite(guest, 3)
		verifyMirrorDisk(t, source, 3, seed, 4<<20)
		verifyMirrorDisk(t, target, 2, seed, 4<<20)
		return
	}

	if err := withMonitor(ctx, from, func(m *qmp) error {
		if err := sealLiveMigrationSourceDisk(ctx, m, dir, sourceVM); err != nil {
			return err
		}
		return advanceQEMUOutgoingCutover(ctx, m)
	}); err != nil {
		t.Fatal(migrationDiskTestError(err))
	}
	waitNativeDiskMigrationState(t, ctx, to, "completed")
	receiverState, err := State(ctx, to)
	if err != nil || receiverState.Running || (receiverState.State != "paused" && receiverState.State != "prelaunch") {
		t.Fatalf("destination ran before the source exited: %+v, %v", receiverState, err)
	}
	testNativeFinalizeMigrationReceiver(t, ctx, dstDisk, to, dir, receivingPlan, target, receiver, sender)
	command(from, "quit")
	select {
	case err := <-sourceExited:
		if err != nil {
			t.Fatalf("source did not shut down cleanly: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	command(to, "cont")
	verifyNativeMigrationDestinationWorkload(t, ctx, to, 2)
	if err := withMonitor(ctx, to, func(m *qmp) error {
		return verifyPausedLiveMigrationReceiver(m, move.ID)
	}); !errors.Is(err, ErrLiveMigrationDestination) {
		t.Fatalf("the running receiver was treated as if it were still waiting: %v", err)
	}
	t.Logf("destination acknowledged the next guest write %s after the observed source pause", time.Since(pauseObserved).Round(time.Millisecond))
	verifyMirrorDisk(t, source, 2, seed, 4<<20)
	verifyMirrorDisk(t, target, 196, seed, 4<<20)
}

func verifyNativeMigrationDestinationWorkload(t *testing.T, ctx context.Context, monitor string, lastSourceWrite byte) {
	t.Helper()
	const script = `
from pathlib import Path
import runpy
import sys

helper = runpy.run_path("../tests/fixtures/live-migration-host.py")
helper["workload"](Path(sys.argv[1]), "destination", 8)
`
	output, err := exec.CommandContext(ctx, "python3", "-I", "-B", "-c", script, filepath.Dir(monitor)).CombinedOutput()
	if err != nil {
		t.Fatalf("destination workload: %v\n%s", err, output)
	}
	dec := json.NewDecoder(bytes.NewReader(output))
	for index, want := range []byte{lastSourceWrite, 193, 194, 195, 196} {
		var event struct {
			Event string `json:"event"`
			Value byte   `json:"value"`
		}
		kind := "ack"
		if index == 0 {
			kind = "continued"
		}
		if err := dec.Decode(&event); err != nil || event.Event != kind || event.Value != want {
			t.Fatalf("destination workload event %d: %+v, want %s %d: %v", index, event, kind, want, err)
		}
	}
}

func testNativeFinalizeMigrationReceiver(t *testing.T, ctx context.Context, disk liveMigrationDisk, socket, dir string,
	plan LiveMigrationPeerPlan, target *os.File, receiver, sender *LiveMigrationTLSIdentity,
) {
	t.Helper()
	expected := LiveMigrationDiskFinalization{Destination: plan.Stream.Local, Binding: plan.Binding()}
	interrupted := errors.New("disk flush response lost")
	err := withMonitor(ctx, socket, func(m *qmp) error {
		_, err := disk.finalizeReceiver(m, dir, expected, func() error {
			if err := target.Sync(); err != nil {
				return err
			}
			return interrupted
		}, receiver.SignDiskFinalization)
		return err
	})
	if !errors.Is(err, interrupted) {
		t.Fatal(migrationDiskTestError(err))
	}
	var proof, replay LiveMigrationDiskFinalization
	err = withMonitor(ctx, socket, func(m *qmp) error {
		var err error
		proof, err = disk.finalizeReceiver(m, dir, expected, target.Sync, receiver.SignDiskFinalization)
		if err != nil {
			return err
		}
		replay, err = disk.finalizeReceiver(m, dir, expected, func() error {
			t.Error("finalization replay flushed the disk a second time")
			return nil
		}, receiver.SignDiskFinalization)
		return err
	})
	if err != nil || !proof.ValidFor(plan) || !bytes.Equal(proof.Signature, replay.Signature) {
		t.Fatalf("the destination could not recover its disk confirmation: %+v, %v", proof, migrationDiskTestError(err))
	}
	sourcePlan := plan
	sourcePlan.Stream.Local, sourcePlan.Stream.Peer = plan.Stream.Peer, plan.Stream.Local
	sourcePlan.Stream.TLS.Certificate, sourcePlan.Stream.PeerCertificate = plan.Stream.PeerCertificate, plan.Stream.TLS.Certificate
	sourcePlan.Stream.Receiving = false
	if !proof.ValidFor(sourcePlan) {
		t.Fatal("the matching source could not verify the destination confirmation")
	}
	wrong := proof
	wrong.Destination.DestinationDisk.VolumeGUID = "53"
	if wrong.ValidFor(sourcePlan) {
		t.Fatal("the disk confirmation accepted a different zvol")
	}
	if _, err := sender.SignDiskFinalization(expected); !errors.Is(err, ErrLiveMigrationTLSIdentity) {
		t.Fatalf("the source signed as the receiver: %v", err)
	}
}

func testNativeLiveMigrationSealReplay(t *testing.T, ctx context.Context, disk liveMigrationDisk, socket, dir string, source LiveMigrationVMRequest) {
	t.Helper()
	name := liveMigrationDiskSourceName(source.Handoff.ID)
	var record liveMigrationDiskSourceRecord
	if err := readPrivateJobRecord(dir, name, &record); err != nil || !record.Confirmed {
		t.Fatalf("missing source disk receipt: %+v, %v", record, err)
	}
	record.SealState = liveMigrationDiskSealing
	if err := savePrivateJobRecord(dir, name, record, true); err != nil {
		t.Fatal(err)
	}
	if err := withMonitor(ctx, socket, func(m *qmp) error {
		return m.callWith("block-job-cancel", map[string]any{"device": mirrorJobID(disk.operation), "force": false}, nil)
	}); err != nil {
		t.Fatal(migrationDiskTestError(err))
	}
	// Lose the seal reply before the controller receives or records it.
	job := systemDiskMirror{Job: disk.operation}
	if err := observeMirror(ctx, socket, func(m *qmp) (bool, error) {
		active, err := job.currentJob(m)
		return active.Status == "concluded", err
	}); err != nil {
		t.Fatal(migrationDiskTestError(err))
	}
	err := withMonitor(ctx, socket, func(m *qmp) error {
		return disk.drainPausedMirror(ctx, m, false, func() error {
			t.Error("accepted a concluded disk job without a saved seal intent")
			return nil
		})
	})
	if !errors.Is(err, errLiveMigrationDisk) {
		t.Fatalf("an unrecorded seal was accepted: %v", err)
	}
	for range 2 {
		if err := withMonitor(ctx, socket, func(m *qmp) error {
			return sealLiveMigrationSourceDisk(ctx, m, dir, source)
		}); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
	}
	if err := readPrivateJobRecord(dir, name, &record); err != nil || record.SealState != liveMigrationDiskSealed {
		t.Fatalf("source did not persist the verified seal: %+v, %v", record, err)
	}
}

func migrationDiskTestError(err error) error {
	var rejection qmpRejection
	if errors.As(err, &rejection) {
		return fmt.Errorf("%w: %s", err, rejection.description)
	}
	return err
}

func writeNativeMigrationDiskTLS(t *testing.T, path string, identity *LiveMigrationTLSIdentity, signed LiveMigrationTLSCertificate) string {
	t.Helper()
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := identity.writeCredentials(root, signed); err != nil {
		t.Fatal(err)
	}
	return path
}

func launchMigrationDiskVM(t *testing.T, ctx context.Context, dir, name string, file *os.File, operation, volume string, size uint64, incoming bool) (string, liveMigrationDisk, <-chan error) {
	t.Helper()
	runtime := filepath.Join(dir, name)
	if err := os.Mkdir(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(runtime, "qmp.sock")
	disk := liveMigrationDisk{operation: operation, size: size, disk: mirrorDisk{Node: systemDiskNode, Set: zfsSystemDiskFDSet, Volume: volume}}
	block, err := fileBlock(disk.disk.Node, "raw", disk.disk.path(), false, false)
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-machine", "q35", "-accel", "tcg", "-m", "96", "-nodefaults", "-display", "none", "-monitor", "none",
		"-serial", "unix:" + serialSocketForMonitor(socket) + ",server=on,wait=off", "-qmp", "unix:" + socket + ",server=on,wait=off",
		"-add-fd", fmt.Sprintf("fd=3,set=%d,opaque=%s", disk.disk.Set, disk.disk.Volume), "-blockdev", block,
		"-device", "virtio-blk-pci,drive=disk0,id=" + systemDiskDevice + ",bootindex=1",
	}
	if incoming {
		args = incomingQEMUArguments(args)
	} else {
		args = append(args, "-S")
	}
	work, cancel := context.WithCancel(ctx)
	cmd, err := startQEMU(work, args, file)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	ready := dialMirrorGuest(t, ctx, socket)
	_ = ready.Close()
	return socket, disk, done
}

func startNativeDiskMigrationMemory(t *testing.T, ctx context.Context, from, to, operation, clientTLS, serverTLS, peerName string) {
	t.Helper()
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.DialTCP("tcp4", nil, listener.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	start := func(socket string, connection *net.TCPConn, endpoint liveMigrationEndpoint) {
		t.Helper()
		file, err := connection.File()
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := withMonitor(ctx, socket, func(m *qmp) error { return m.startLiveMigration(file, endpoint) }); err != nil {
			t.Fatal(migrationDiskTestError(err))
		}
	}
	start(to, server, liveMigrationEndpoint{incoming: true, operationID: operation, credentials: serverTLS})
	start(from, client, liveMigrationEndpoint{operationID: operation, credentials: clientTLS, destinationName: peerName})
}

func waitNativeDiskMigrationState(t *testing.T, ctx context.Context, socket, expected string) {
	t.Helper()
	if err := observeMirror(ctx, socket, func(m *qmp) (bool, error) {
		var migration struct {
			Status string `json:"status"`
			Error  string `json:"error-desc"`
		}
		if err := m.call("query-migrate", &migration); err != nil {
			return false, err
		}
		if migration.Status == "failed" || migration.Status == "cancelled" {
			return false, fmt.Errorf("migration ended with %s: %s", migration.Status, migration.Error)
		}
		return migration.Status == expected, nil
	}); err != nil {
		t.Fatalf("waiting for migration state %s: %v", expected, migrationDiskTestError(err))
	}
}
