package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"os"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"github.com/jlaffaye/ftp"
)

const ftpsProfileSuffix = ".ftps.json"
const ftpsRepositoryMarker = ".bbhyper-ftps-v1"
const ftpsStagingPrefix = ".bbhyper-ftps-"

type ftpsRepositoryProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	FTPSLocation
	CredentialsFile string `json:"credentialsFile"`
	IdentityFile    string `json:"identityFile"`
	CAFile          string `json:"caFile,omitempty"`
}

type ftpsCredentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type ftpsRepository struct {
	ctx         context.Context
	profile     ftpsRepositoryProfile
	credentials ftpsCredentials
	tlsConfig   *tls.Config
	connection  *ftp.ServerConn
	identity    *age.X25519Identity
}

func loadFTPSProfile(root *os.Root, id string) (ftpsRepositoryProfile, error) {
	var profile ftpsRepositoryProfile
	if !ValidID(id) {
		return profile, ErrFTPSRepository
	}
	raw, err := readMetadata(root, id+ftpsProfileSuffix, 24<<10)
	if err != nil {
		return profile, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&profile) != nil || decoder.Decode(new(any)) != io.EOF || profile.ID != id ||
		!validRepositoryName(profile.Name) || !profile.FTPSLocation.valid() ||
		!validConfigPath(profile.CredentialsFile) || !validConfigPath(profile.IdentityFile) ||
		(profile.CAFile != "" && !validConfigPath(profile.CAFile)) {
		return ftpsRepositoryProfile{}, ErrFTPSRepository
	}
	return profile, nil
}

func connectFTPSRepository(ctx context.Context, profile ftpsRepositoryProfile) (*ftpsRepository, error) {
	identity, err := readOffsiteIdentity(profile.IdentityFile)
	if err != nil {
		return nil, err
	}
	raw, err := readPrivateConfig(profile.CredentialsFile, 24<<10)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	var credentials ftpsCredentials
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credentials) != nil || decoder.Decode(new(any)) != io.EOF {
		return nil, ErrFTPSRepository
	}
	var pem []byte
	if profile.CAFile != "" {
		pem, err = readPrivateConfig(profile.CAFile, 64<<10)
		if err != nil || len(pem) == 0 {
			return nil, errors.Join(ErrFTPSRepository, err)
		}
	}
	remote, err := newFTPSRepository(ctx, profile, credentials, pem)
	if err != nil {
		return nil, err
	}
	remote.identity = identity
	return remote, nil
}

func newFTPSRepository(ctx context.Context, profile ftpsRepositoryProfile, credentials ftpsCredentials, pem []byte) (*ftpsRepository, error) {
	if !profile.FTPSLocation.valid() || !validFTPSCredentials(credentials.Username, credentials.Password) {
		return nil, ErrFTPSRepository
	}
	tlsConfig := &tls.Config{ServerName: profile.Host, MinVersion: tls.VersionTLS12}
	if len(pem) > 0 {
		tlsConfig.RootCAs = x509.NewCertPool()
		if !tlsConfig.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%w: invalid private certificate authority", ErrFTPSRepository)
		}
	}
	remote := &ftpsRepository{ctx: ctx, profile: profile, credentials: credentials, tlsConfig: tlsConfig}
	connection, err := remote.dial(ctx)
	if err != nil {
		return nil, err
	}
	remote.connection = connection
	return remote, nil
}

func (r *ftpsRepository) dial(ctx context.Context) (*ftp.ServerConn, error) {
	dialer := net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}
	tlsConfig := r.tlsConfig.Clone()
	tlsConfig.ClientSessionCache = tls.NewLRUClientSessionCache(4)
	control := true
	explicit := r.profile.Mode == "explicit"
	dial := func(network, address string) (net.Conn, error) {
		raw, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		conn := &ftpsTimedConn{Conn: raw, stop: context.AfterFunc(ctx, func() { _ = raw.Close() })}
		needsTLS := !control || !explicit
		control = false
		if needsTLS {
			// The server starts the data handshake after the transfer command.
			return tls.Client(conn, tlsConfig), nil
		}
		return conn, nil
	}
	tlsOption := ftp.DialWithTLS(tlsConfig)
	if explicit {
		tlsOption = ftp.DialWithExplicitTLS(tlsConfig)
	}
	address := net.JoinHostPort(r.profile.Host, strconv.Itoa(int(r.profile.Port)))
	connection, err := ftp.Dial(address, tlsOption, ftp.DialWithTrustPasvIP(false), ftp.DialWithForceListHidden(true), ftp.DialWithDialFunc(dial))
	if err != nil {
		return nil, errors.Join(ErrFTPSRepository, err)
	}
	if err := connection.Login(r.credentials.Username, r.credentials.Password); err != nil {
		_ = connection.Quit()
		return nil, errors.Join(ErrFTPSRepository, err)
	}
	if err := connection.ChangeDir(r.profile.Directory); err != nil {
		_ = connection.Quit()
		return nil, errors.Join(ErrFTPSRepository, err)
	}
	return connection, nil
}

type ftpsTimedConn struct {
	net.Conn
	stop func() bool
}

func (c *ftpsTimedConn) Read(buffer []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(25 * time.Second)); err != nil {
		return 0, err
	}
	return c.Conn.Read(buffer)
}

func (c *ftpsTimedConn) Write(data []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(25 * time.Second)); err != nil {
		return 0, err
	}
	return c.Conn.Write(data)
}

func (c *ftpsTimedConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func (r *ftpsRepository) close() {
	_ = r.connection.Quit()
	r.credentials = ftpsCredentials{}
}

func (r *ftpsRepository) recipient() age.Recipient { return r.identity.Recipient() }

func (r *ftpsRepository) checkDestination() error {
	if _, err := r.connection.CurrentDir(); err != nil {
		return errors.Join(ErrFTPSRepository, err)
	}
	return nil
}

func ftpsUnavailable(err error) bool {
	var reply *textproto.Error
	return errors.As(err, &reply) && reply.Code == ftp.StatusFileUnavailable
}

func (r *ftpsRepository) openFile(name string) (*ftp.Response, error) {
	file, err := r.connection.Retr(name)
	if ftpsUnavailable(err) {
		return nil, os.ErrNotExist
	}
	if err != nil {
		return nil, errors.Join(ErrFTPSRepository, err)
	}
	return file, nil
}

func (r *ftpsRepository) verifyBytes(name string, want []byte) error {
	file, err := r.openFile(name)
	if err != nil {
		return err
	}
	actual, err := io.ReadAll(io.LimitReader(file, int64(len(want))+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return errors.Join(ErrFTPSRepository, err)
	}
	if !bytes.Equal(want, actual) {
		return ErrIntegrity
	}
	return nil
}

func (r *ftpsRepository) rename(source, destination string) error {
	err := r.connection.Rename(source, destination)
	if err == nil {
		return nil
	}
	if _, sizeErr := r.connection.FileSize(destination); sizeErr == nil {
		return os.ErrExist
	}
	return errors.Join(ErrFTPSPublication, err)
}

func (r *ftpsRepository) cleanup(names ...string) error {
	if r.ctx.Err() == nil {
		if err := deleteFTPSStaging(r.connection, names); err == nil {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.ctx), 5*time.Second)
	defer cancel()
	connection, err := r.dial(ctx)
	if err != nil {
		return err
	}
	defer connection.Quit()
	return deleteFTPSStaging(connection, names)
}

func deleteFTPSStaging(connection *ftp.ServerConn, names []string) error {
	var failures []error
	for _, name := range names {
		deleteErr := connection.Delete(name)
		_, sizeErr := connection.FileSize(name)
		if !ftpsUnavailable(sizeErr) || (deleteErr != nil && !ftpsUnavailable(deleteErr)) {
			failures = append(failures, errors.Join(ErrFTPSPublication, deleteErr, sizeErr))
		}
	}
	return errors.Join(failures...)
}

func (r *ftpsRepository) ensureUnclaimed() error {
	entries, err := r.connection.List("")
	if err != nil {
		return errors.Join(ErrFTPSRepository, err)
	}
	for _, entry := range entries {
		if entry.Name == "." || entry.Name == ".." {
			continue
		}
		nonce, staging := strings.CutPrefix(entry.Name, ftpsStagingPrefix)
		decoded, decodeErr := hex.DecodeString(nonce)
		if !staging || entry.Type != ftp.EntryTypeFile || decodeErr != nil || len(decoded) != 16 {
			return ErrFTPSRepository
		}
	}
	return nil
}

func (r *ftpsRepository) checkMarker(create bool) error {
	want := []byte(r.profile.ID + "\n")
	err := r.verifyBytes(ftpsRepositoryMarker, want)
	if !create || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := r.ensureUnclaimed(); err != nil {
		return err
	}
	staging := ftpsStagingName()
	defer func() { _ = r.cleanup(staging) }()
	if err := r.connection.Stor(staging, bytes.NewReader(want)); err != nil {
		return errors.Join(ErrFTPSPublication, err)
	}
	if err := r.verifyBytes(staging, want); err != nil {
		return err
	}
	if err := r.rename(staging, ftpsRepositoryMarker); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return r.verifyBytes(ftpsRepositoryMarker, want)
}

func ftpsStagingName() string {
	var nonce [16]byte
	rand.Read(nonce[:])
	return fmt.Sprintf("%s%x", ftpsStagingPrefix, nonce)
}

func (r *ftpsRepository) readPoint(name string, input VerificationRequest, stage *Stage) (Manifest, error) {
	file, err := r.openFile(name)
	if err != nil {
		return Manifest{}, err
	}
	manifest, err := readOffsiteArchive(r.ctx, file, r.identity, input.PointID, input.ManifestSHA256, stage)
	return manifest, errors.Join(err, file.Close())
}
