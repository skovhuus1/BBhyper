package backup

import (
	"context"
	"errors"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

func probeBackupSSHHostKey(ctx context.Context, input SFTPConnectionRequest) (SFTPRepositoryCheck, error) {
	if !input.ProbeHostKey || !input.ValidTest() {
		return SFTPRepositoryCheck{}, ErrSFTPRepository
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	address := net.JoinHostPort(input.Host, strconv.Itoa(int(input.Port)))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return SFTPRepositoryCheck{}, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	var result SFTPRepositoryCheck
	probed := errors.New("stop SSH handshake before authentication")
	config := &ssh.ClientConfig{User: "bbhyper", HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		result.HostFingerprint = ssh.FingerprintSHA256(key)
		result.HostKeyAlgorithm = key.Type()
		return probed
	}}
	session, _, _, err := ssh.NewClientConn(conn, address, config)
	if errors.Is(err, probed) {
		return result, nil
	}
	if session != nil {
		_ = session.Close()
	}
	return SFTPRepositoryCheck{}, errors.Join(errors.New("could not read backup server SSH host key"), err)
}
