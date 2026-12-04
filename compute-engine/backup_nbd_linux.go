package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"sync"
	"time"
)

const (
	nbdGreetingMagic = 0x4e42444d41474943
	nbdOptionsMagic  = 0x49484156454f5054
	nbdRequestMagic  = 0x25609513
	nbdReplyMagic    = 0x67446698
	nbdFixedNewstyle = 1
	nbdNoZeroes      = 1 << 1
	nbdReadOnly      = 1 << 1
	nbdExportName    = 1
	nbdMaxRead       = 16 << 20
)

// backupNBDReader only implements ordinary read requests for a private,
// read-only QEMU export over a Unix socket. nbdinfo reads bitmap metadata on a
// separate connection.
type backupNBDReader struct {
	ctx    context.Context
	conn   net.Conn
	size   uint64
	cancel func() bool
	mu     sync.Mutex
	handle uint64
}

func openBackupNBD(ctx context.Context, socket string, capacity uint64) (_ *backupNBDReader, err error) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	reader := &backupNBDReader{ctx: ctx, conn: conn, size: capacity}
	reader.cancel = context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer func() {
		if err != nil {
			reader.Close()
		}
	}()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	var greeting [18]byte
	order := binary.BigEndian
	if _, err := io.ReadFull(conn, greeting[:]); err != nil {
		return nil, err
	}
	flags := order.Uint16(greeting[16:])
	if order.Uint64(greeting[:8]) != nbdGreetingMagic || order.Uint64(greeting[8:16]) != nbdOptionsMagic ||
		flags&(nbdFixedNewstyle|nbdNoZeroes) != nbdFixedNewstyle|nbdNoZeroes {
		return nil, errors.New("invalid fixed-newstyle backup NBD greeting")
	}
	var option [20]byte
	order.PutUint32(option[:4], nbdFixedNewstyle|nbdNoZeroes)
	order.PutUint64(option[4:12], nbdOptionsMagic)
	order.PutUint32(option[12:16], nbdExportName)
	if err := writeNBD(conn, option[:]); err != nil {
		return nil, err
	}
	var export [10]byte
	if _, err := io.ReadFull(conn, export[:]); err != nil {
		return nil, err
	}
	if capacity == 0 || capacity > math.MaxInt64 || order.Uint64(export[:8]) != capacity ||
		order.Uint16(export[8:])&nbdReadOnly == 0 {
		return nil, errors.New("backup NBD export is writable or has unexpected capacity")
	}
	return reader, nil
}

func writeNBD(conn net.Conn, data []byte) error {
	n, err := conn.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}

func (r *backupNBDReader) ReadAt(buf []byte, offset int64) (n int, err error) {
	if offset < 0 || len(buf) > nbdMaxRead {
		return 0, errors.New("invalid NBD read range")
	}
	if len(buf) == 0 {
		return 0, nil
	}
	if uint64(offset) >= r.size {
		return 0, io.EOF
	}
	count := int(min(uint64(len(buf)), r.size-uint64(offset)))
	r.mu.Lock()
	defer r.mu.Unlock()
	defer func() {
		if err != nil && err != io.EOF {
			r.Close()
			if cause := r.ctx.Err(); cause != nil {
				err = cause
			}
		}
	}()
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if err := r.conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
		return 0, err
	}
	r.handle++
	order := binary.BigEndian
	var request [28]byte
	order.PutUint32(request[:4], nbdRequestMagic)
	order.PutUint64(request[8:16], r.handle)
	order.PutUint64(request[16:24], uint64(offset))
	order.PutUint32(request[24:], uint32(count))
	if err := writeNBD(r.conn, request[:]); err != nil {
		return 0, err
	}
	var reply [16]byte
	if _, err := io.ReadFull(r.conn, reply[:]); err != nil {
		return 0, err
	}
	if order.Uint32(reply[:4]) != nbdReplyMagic || order.Uint64(reply[8:]) != r.handle {
		return 0, errors.New("invalid backup NBD read reply")
	}
	if status := order.Uint32(reply[4:8]); status != 0 {
		return 0, fmt.Errorf("backup NBD read at %d: server error %d", offset, status)
	}
	n, err = io.ReadFull(r.conn, buf[:count])
	if err == nil && count != len(buf) {
		err = io.EOF
	}
	if err == io.EOF && n != count {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (r *backupNBDReader) Close() {
	r.cancel()
	_ = r.conn.Close()
}
