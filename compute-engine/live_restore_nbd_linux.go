package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"syscall"
)

// Serve only the default read-only export on a private Unix socket.
// Decline optional negotiation so QEMU falls back to simple replies.
func serveRestoreDisk(ctx context.Context, conn net.Conn, disk io.ReaderAt, size uint64) error {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	send := func(fields ...any) error {
		for _, v := range fields {
			if err := binary.Write(conn, binary.BigEndian, v); err != nil {
				return err
			}
		}
		return nil
	}
	if err := send(uint64(nbdGreetingMagic), uint64(nbdOptionsMagic), uint16(nbdFixedNewstyle|nbdNoZeroes)); err != nil {
		return err
	}
	var flags uint32
	if err := binary.Read(conn, binary.BigEndian, &flags); err != nil {
		return err
	}
	if flags&nbdFixedNewstyle == 0 || flags&^uint32(3) != 0 {
		return errors.New("invalid NBD flags")
	}
	for {
		var opt struct {
			Magic        uint64
			Code, Length uint32
		}
		if err := binary.Read(conn, binary.BigEndian, &opt); err != nil {
			return err
		}
		if opt.Magic != nbdOptionsMagic || opt.Length > 65536 {
			return errors.New("invalid NBD option")
		}
		if _, err := io.CopyN(io.Discard, conn, int64(opt.Length)); err != nil {
			return err
		}
		if opt.Code == 2 {
			return nil
		}
		if opt.Code == nbdExportName && opt.Length == 0 {
			break
		}
		if err := send(uint64(0x3e889045565a9), opt.Code, uint32(0x80000001), uint32(0)); err != nil {
			return err
		}
	}
	if err := send(size, uint16(1|nbdReadOnly)); err != nil {
		return err
	}
	if flags&nbdNoZeroes == 0 {
		if err := writeNBD(conn, make([]byte, 124)); err != nil {
			return err
		}
	}
	var buf []byte
	for {
		var request struct {
			Magic          uint32
			Flags, Command uint16
			Handle, Offset uint64
			Length         uint32
		}
		if err := binary.Read(conn, binary.BigEndian, &request); err != nil {
			return err
		}
		if request.Magic != nbdRequestMagic {
			return errors.New("unexpected NBD request")
		}
		if request.Command == 2 {
			return nil
		}
		if request.Command != 0 || request.Flags != 0 || request.Offset > size || uint64(request.Length) > size-request.Offset || request.Length > 32<<20 {
			return errors.New("invalid read from restore source")
		}
		if cap(buf) < int(request.Length) {
			buf = make([]byte, request.Length)
		}
		data := buf[:request.Length]
		if _, err := disk.ReadAt(data, int64(request.Offset)); err != nil {
			_ = send(uint32(nbdReplyMagic), uint32(syscall.EIO), request.Handle)
			return err
		}
		if err := send(uint32(nbdReplyMagic), uint32(0), request.Handle); err != nil {
			return err
		}
		if err := writeNBD(conn, data); err != nil {
			return err
		}
	}
}
