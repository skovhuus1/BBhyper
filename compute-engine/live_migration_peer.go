package compute

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"time"
)

const (
	liveMigrationOfferLifetime = 2 * time.Minute
	liveMigrationAdmissionTime = 3 * time.Second
)

var ErrLiveMigrationPeer = errors.New("the peer did not authenticate the reserved migration connection")

type LiveMigrationPeerPlan struct {
	Stream      LiveMigrationStream `json:"stream"`
	Source      netip.Addr          `json:"source"`
	Destination netip.Addr          `json:"destination"`
}

func (plan LiveMigrationPeerPlan) Valid() bool {
	return plan.Stream.Valid() && ValidLiveMigrationPeerAddresses(plan.Source, plan.Destination)
}

func ValidLiveMigrationPeerAddresses(source, destination netip.Addr) bool {
	return validLiveMigrationAddress(source) && validLiveMigrationAddress(destination) &&
		source.BitLen() == destination.BitLen() && source != destination
}

func validLiveMigrationAddress(ip netip.Addr) bool {
	return ip.IsGlobalUnicast() && !ip.Is4In6() && ip.Zone() == ""
}

func (plan LiveMigrationPeerPlan) peerBinding() [sha256.Size]byte {
	// Represent the same connection in source-to-destination order on both
	// hosts, including the two certificates selected by the controller.
	if plan.Stream.Receiving {
		plan.Stream.Local, plan.Stream.Peer = plan.Stream.Peer, plan.Stream.Local
		plan.Stream.TLS.Certificate, plan.Stream.PeerCertificate = plan.Stream.PeerCertificate, plan.Stream.TLS.Certificate
		plan.Stream.Receiving = false
	}
	encoded, _ := json.Marshal(plan)
	return sha256.Sum256(encoded)
}

func (plan LiveMigrationPeerPlan) Binding() string {
	binding := plan.peerBinding()
	return hex.EncodeToString(binding[:])
}

// LiveMigrationPeerOffer is returned to the controller over its authenticated
// channel. Its random admission secret is never sent on the peer connection.
type LiveMigrationPeerOffer struct {
	Address   netip.AddrPort `json:"address"`
	Binding   string         `json:"binding"`
	Admission string         `json:"admission"`
	ExpiresAt time.Time      `json:"expiresAt"`
}

func (offer LiveMigrationPeerOffer) ValidFor(plan LiveMigrationPeerPlan) bool {
	if !plan.Valid() || offer.Address.Addr() != plan.Destination || offer.Address.Port() == 0 ||
		offer.ExpiresAt.IsZero() || len(offer.Admission) != base64.RawURLEncoding.EncodedLen(sha256.Size) {
		return false
	}
	secret, err := base64.RawURLEncoding.Strict().DecodeString(offer.Admission)
	validSecret := err == nil && len(secret) == sha256.Size
	clear(secret)
	return offer.Binding == plan.Binding() && validSecret
}

// LiveMigrationReceiver owns the temporary listener for one reserved VM. It
// accepts one authenticated connection and passes its descriptor to QEMU.
type LiveMigrationReceiver struct {
	plan     LiveMigrationPeerPlan
	offer    LiveMigrationPeerOffer
	listener *net.TCPListener
}

func newLiveMigrationReceiver(plan LiveMigrationPeerPlan) (*LiveMigrationReceiver, error) {
	if !plan.Valid() || !plan.Stream.Receiving {
		return nil, ErrLiveMigrationPeer
	}
	var secret [sha256.Size]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return nil, err
	}
	defer clear(secret[:])
	listener, err := net.ListenTCP("tcp", net.TCPAddrFromAddrPort(netip.AddrPortFrom(plan.Destination, 0)))
	if err != nil {
		return nil, err
	}
	offer := LiveMigrationPeerOffer{
		Address:   netip.AddrPortFrom(plan.Destination, uint16(listener.Addr().(*net.TCPAddr).Port)),
		Binding:   plan.Binding(),
		Admission: base64.RawURLEncoding.EncodeToString(secret[:]), ExpiresAt: time.Now().UTC().Add(liveMigrationOfferLifetime),
	}
	return &LiveMigrationReceiver{plan: plan, offer: offer, listener: listener}, nil
}

func (receiver *LiveMigrationReceiver) Offer() LiveMigrationPeerOffer { return receiver.offer }

func (receiver *LiveMigrationReceiver) Close() error { return receiver.listener.Close() }

func (receiver *LiveMigrationReceiver) accept(ctx context.Context) (*os.File, error) {
	until, cancel := context.WithDeadline(ctx, receiver.offer.ExpiresAt)
	defer cancel()
	defer receiver.Close()
	stop := context.AfterFunc(until, func() { _ = receiver.Close() })
	defer stop()
	key, err := base64.RawURLEncoding.Strict().DecodeString(receiver.offer.Admission)
	if err != nil {
		return nil, ErrLiveMigrationPeer
	}
	defer clear(key)
	binding := receiver.plan.peerBinding()
	for {
		connection, err := receiver.listener.AcceptTCP()
		if err != nil {
			if until.Err() != nil {
				return nil, until.Err()
			}
			return nil, err
		}
		if connection.RemoteAddr().(*net.TCPAddr).AddrPort().Addr().Unmap() != receiver.plan.Source {
			_ = connection.Close()
			continue
		}
		file, err := passMigrationConnection(until, connection, true, key, binding)
		if err == nil {
			return file, nil
		}
		if !errors.Is(err, ErrLiveMigrationPeer) {
			return nil, err
		}
	}
}

func dialLiveMigrationReceiver(ctx context.Context, plan LiveMigrationPeerPlan, offer LiveMigrationPeerOffer) (*os.File, error) {
	if plan.Stream.Receiving || !offer.ValidFor(plan) {
		return nil, ErrLiveMigrationPeer
	}
	ctx, cancel := context.WithDeadline(ctx, offer.ExpiresAt)
	defer cancel()
	dialer := net.Dialer{Timeout: liveMigrationAdmissionTime, LocalAddr: net.TCPAddrFromAddrPort(netip.AddrPortFrom(plan.Source, 0))}
	connection, err := dialer.DialContext(ctx, "tcp", offer.Address.String())
	if err != nil {
		return nil, err
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(offer.Admission)
	if err != nil {
		_ = connection.Close()
		return nil, ErrLiveMigrationPeer
	}
	defer clear(key)
	return passMigrationConnection(ctx, connection.(*net.TCPConn), false, key, plan.peerBinding())
}

func passMigrationConnection(ctx context.Context, connection *net.TCPConn, receiving bool, key []byte, binding [sha256.Size]byte) (*os.File, error) {
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	if err := connection.SetDeadline(time.Now().Add(liveMigrationAdmissionTime)); err != nil {
		return nil, err
	}
	if err := authenticateMigrationPeer(connection, receiving, key, binding); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrLiveMigrationPeer
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return connection.File()
}

// The role-specific HMACs prove possession of the controller's short-lived
// admission secret without exposing it. After admission the peer immediately
// speaks the existing QEMU mutual TLS protocol on the same connection.
func authenticateMigrationPeer(stream io.ReadWriter, receiving bool, key []byte, binding [sha256.Size]byte) error {
	var source, target [sha256.Size]byte
	if receiving {
		if _, err := rand.Read(target[:]); err != nil {
			return err
		}
		if _, err := stream.Write(target[:]); err != nil {
			return err
		}
		if _, err := io.ReadFull(stream, source[:]); err != nil {
			return err
		}
		if err := checkMigrationPeerMAC(stream, key, 'S', binding, source, target); err != nil {
			return err
		}
		_, err := stream.Write(migrationPeerMAC(key, 'D', binding, source, target))
		return err
	}
	if _, err := io.ReadFull(stream, target[:]); err != nil {
		return err
	}
	if _, err := rand.Read(source[:]); err != nil {
		return err
	}
	var response [2 * sha256.Size]byte
	copy(response[:sha256.Size], source[:])
	copy(response[sha256.Size:], migrationPeerMAC(key, 'S', binding, source, target))
	if _, err := stream.Write(response[:]); err != nil {
		return err
	}
	return checkMigrationPeerMAC(stream, key, 'D', binding, source, target)
}

func migrationPeerMAC(key []byte, role byte, binding, source, target [sha256.Size]byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("BBHyper migration stream v1"))
	_, _ = mac.Write([]byte{role})
	_, _ = mac.Write(binding[:])
	_, _ = mac.Write(source[:])
	_, _ = mac.Write(target[:])
	return mac.Sum(nil)
}

func checkMigrationPeerMAC(stream io.Reader, key []byte, role byte, binding, source, target [sha256.Size]byte) error {
	var received [sha256.Size]byte
	if _, err := io.ReadFull(stream, received[:]); err != nil {
		return err
	}
	want := migrationPeerMAC(key, role, binding, source, target)
	if !hmac.Equal(received[:], want) {
		return ErrLiveMigrationPeer
	}
	return nil
}
