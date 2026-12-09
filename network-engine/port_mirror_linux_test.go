package network

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestNativeGuestPortMirror(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_MIRROR") != "1" {
		t.Skip("requires a disposable Linux Open vSwitch runner")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exists, err := switchExists(ctx)
	must(err)
	if exists {
		t.Fatal("mirror test requires an empty disposable switch")
	}
	must(os.MkdirAll(GroupsDir, 0755))
	must(ensureSwitch(ctx))
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 6*time.Second)
		defer stop()
		_, _ = ovs(cleanup, "--if-exists", "del-br", Switch)
	})

	const (
		source        = "824599bf-136d-4c1d-8a66-d27d48bb2d81"
		peer          = "824599bf-136d-4c1d-8a66-d27d48bb2d82"
		analyzer      = "824599bf-136d-4c1d-8a66-d27d48bb2d83"
		unrelated     = "824599bf-136d-4c1d-8a66-d27d48bb2d84"
		unrelatedPeer = "824599bf-136d-4c1d-8a66-d27d48bb2d85"
		analyzerPeer  = "824599bf-136d-4c1d-8a66-d27d48bb2d86"
	)
	create := func(id string, vlan uint16) (int, func()) {
		t.Helper()
		must(createPort(ctx, id, os.Getuid(), vlan, 0, GuestPolicy{}))
		t.Cleanup(func() {
			cleanup, stop := context.WithTimeout(context.Background(), 6*time.Second)
			defer stop()
			_ = ReleasePort(cleanup, id, false)
		})
		tap, err := unix.NewIfreq(TapName(id))
		must(err)
		tap.SetUint16(unix.IFF_TAP | unix.IFF_NO_PI)
		fd, err := unix.Open(tunDevice, unix.O_RDWR|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		must(err)
		closeTap := sync.OnceFunc(func() { _ = unix.Close(fd) })
		t.Cleanup(closeTap)
		must(unix.IoctlIfreq(fd, unix.TUNSETIFF, tap))
		return fd, closeTap
	}

	originFD, closeOriginTap := create(source, 301)
	peerFD, _ := create(peer, 301)
	analyzerFD, _ := create(VMPortID(analyzer, 2), 302)
	unrelatedFD, _ := create(unrelated, 303)
	unrelatedPeerFD, _ := create(unrelatedPeer, 303)
	analyzerPeerFD, _ := create(analyzerPeer, 302)
	frame := func(sender, marker byte) []byte {
		pkt := make([]byte, 60)
		copy(pkt, []byte{255, 255, 255, 255, 255, 255, 2, 0, 0, 0, 0, sender, 0x88, 0xb5, marker})
		return pkt
	}
	send := func(fd int, pkt []byte) {
		t.Helper()
		size, err := unix.Write(fd, pkt)
		must(err)
		if size != len(pkt) {
			t.Fatalf("short guest send: %d bytes", size)
		}
	}
	receive := func(fd int, want []byte, expected bool) {
		t.Helper()
		limit := time.Now().Add(700 * time.Millisecond)
		var data [2048]byte
		matched := false
		for time.Now().Before(limit) {
			n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 40)
			if err == unix.EINTR {
				continue
			}
			must(err)
			if n == 0 {
				continue
			}
			n, err = unix.Read(fd, data[:])
			if err == unix.EAGAIN || err == unix.EINTR {
				continue
			}
			must(err)
			if bytes.Equal(data[:n], want) {
				matched = true
				break
			}
		}
		if matched != expected {
			t.Fatalf("port %d received frame marker 0x%02x = %t, want %t", fd, want[14], matched, expected)
		}
	}

	request := PortMirror{ID: "a5804c62-c511-422a-a65b-1f54f53daef4", SourceVM: source, AnalyzerVM: analyzer, AnalyzerSlot: 2}
	if _, err := os.Stat(mirrorStopPath(request.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("mirror test requires an unused fixture identifier")
	}
	t.Cleanup(func() { _ = os.Remove(mirrorStopPath(request.ID)) })
	plan, err := PreviewPortMirror(ctx, request)
	must(err)
	if plan.SourceVLAN != 301 || plan.AnalyzerVLAN != 302 {
		t.Fatalf("unexpected source and analyzer VLANs: %d, %d", plan.SourceVLAN, plan.AnalyzerVLAN)
	}
	forged := plan
	forged.SourceVLAN = 303
	if ApplyPortMirror(ctx, forged) == nil {
		t.Fatal("a changed preview was approved")
	}
	must(ApplyPortMirror(ctx, plan))
	must(ApplyPortMirror(ctx, plan))
	listed, err := ListPortMirrors(ctx)
	must(err)
	if len(listed) != 1 || listed[0] != plan {
		t.Fatalf("the switch lost the approved session identity: %+v", listed)
	}
	conflict := request
	conflict.ID = "a5804c62-c511-422a-a65b-1f54f53daef9"
	conflict.SourceVM = unrelated
	if _, err := PreviewPortMirror(ctx, conflict); err == nil {
		t.Fatal("a second session reused the dedicated analyzer port")
	}

	outbound := frame(1, 0x11)
	send(originFD, outbound)
	receive(peerFD, outbound, true)
	receive(analyzerFD, outbound, true)
	inbound := frame(2, 0x12)
	send(peerFD, inbound)
	receive(originFD, inbound, true)
	receive(analyzerFD, inbound, true)
	other := frame(4, 0x13)
	send(unrelatedFD, other)
	receive(unrelatedPeerFD, other, true)
	receive(analyzerFD, other, false)
	fromAnalyzer := frame(3, 0x14)
	send(analyzerFD, fromAnalyzer)
	receive(analyzerPeerFD, fromAnalyzer, false)

	must(StopPortMirror(ctx, request.ID))
	must(StopPortMirror(ctx, request.ID))
	if err := ApplyPortMirror(ctx, plan); !errors.Is(err, ErrPortMirrorStopped) {
		t.Fatalf("a delayed start must not restore a stopped session: %v", err)
	}
	stoppedMirrors, err := guestSwitchMirrors(ctx)
	must(err)
	if len(stoppedMirrors) != 0 {
		t.Fatalf("stop left mirror sessions: %+v", stoppedMirrors)
	}
	afterStop := frame(1, 0x15)
	send(originFD, afterStop)
	receive(peerFD, afterStop, true)
	receive(analyzerFD, afterStop, false)
	afterRestore := frame(3, 0x16)
	send(analyzerFD, afterRestore)
	receive(analyzerPeerFD, afterRestore, true)
	next := request
	next.ID = "a5804c62-c511-422a-a65b-1f54f53daef8"
	nextPlan, err := PreviewPortMirror(ctx, next)
	must(err)
	must(ApplyPortMirror(ctx, nextPlan))
	closeOriginTap()
	must(ReleasePort(ctx, source, false))
	mirrors, err := guestSwitchMirrors(ctx)
	must(err)
	if len(mirrors) != 0 {
		t.Fatalf("source detach left mirror sessions: %+v", mirrors)
	}
}
