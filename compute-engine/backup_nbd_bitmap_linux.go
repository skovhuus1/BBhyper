package compute

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"

	"virtualization-platform/backup-engine"
)

const (
	nbdOptionReplyMagic     = 0x3e889045565a9
	nbdStructuredReplyMagic = 0x668e33ef
	nbdStructuredReplies    = 8
	nbdSetMetaContext       = 10
	nbdOptionAck            = 1
	nbdMetaContextReply     = 4
	nbdBlockStatusCommand   = 7
	nbdBlockStatusReply     = 5
	nbdReplyDone            = 1
	backupBitmapWindow      = 1 << 30
	maxBackupBitmapExtents  = 1 << 20
)

func readBackupNBDMap(ctx context.Context, socket, bitmap string, capacity uint64) ([]backup.DiskRange, error) {
	if !managedBackupBitmap(bitmap) && bitmap != liveReplicaTransferBitmap {
		return nil, errors.New("invalid QEMU backup bitmap name")
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return nil, err
	}
	if err := greetBackupNBD(conn); err != nil {
		return nil, err
	}
	contextID, err := selectBackupNBDContext(conn, "qemu:dirty-bitmap:"+bitmap)
	if err != nil {
		return nil, err
	}
	if err := startBackupNBDExport(conn, capacity); err != nil {
		return nil, err
	}
	var dirty []backup.DiskRange
	var covered, handle uint64
	remainingExtents := maxBackupBitmapExtents
	for covered < capacity {
		if err := conn.SetDeadline(time.Now().Add(45 * time.Second)); err != nil {
			return nil, err
		}
		handle++
		length := min(capacity-covered, uint64(backupBitmapWindow))
		if err := sendBackupNBDCommand(conn, nbdBlockStatusCommand, handle, covered, uint32(length)); err != nil {
			return nil, err
		}
		descriptors, err := readBackupNBDStatus(conn, handle, contextID, remainingExtents)
		if err != nil {
			return nil, err
		}
		remainingExtents -= len(descriptors) / 8
		dirty, covered, err = appendBackupBitmapRanges(dirty, descriptors, covered, covered+length, capacity)
		if err != nil {
			return nil, err
		}
	}
	return dirty, nil
}

func selectBackupNBDContext(conn net.Conn, name string) (uint32, error) {
	if err := sendBackupNBDOption(conn, nbdStructuredReplies, nil); err != nil {
		return 0, err
	}
	if reply, payload, err := readBackupNBDOption(conn, nbdStructuredReplies); err != nil || reply != nbdOptionAck || len(payload) != 0 {
		return 0, errors.Join(err, errors.New("QEMU rejected structured NBD replies"))
	}
	// Select one exact context on the unnamed export used by qemu-nbd.
	query := make([]byte, 12, 12+len(name))
	binary.BigEndian.PutUint32(query[4:8], 1)
	binary.BigEndian.PutUint32(query[8:], uint32(len(name)))
	query = append(query, name...)
	if err := sendBackupNBDOption(conn, nbdSetMetaContext, query); err != nil {
		return 0, err
	}
	reply, payload, err := readBackupNBDOption(conn, nbdSetMetaContext)
	if err != nil {
		return 0, err
	}
	if reply != nbdMetaContextReply || len(payload) < 4 || string(payload[4:]) != name {
		return 0, errors.New("QEMU did not select the expected NBD bitmap context")
	}
	id := binary.BigEndian.Uint32(payload[:4])
	reply, payload, err = readBackupNBDOption(conn, nbdSetMetaContext)
	if err != nil || reply != nbdOptionAck || len(payload) != 0 {
		return 0, errors.Join(err, errors.New("QEMU did not confirm the NBD bitmap context"))
	}
	return id, nil
}

func readBackupNBDOption(conn net.Conn, option uint32) (uint32, []byte, error) {
	var header [20]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil {
		return 0, nil, err
	}
	order := binary.BigEndian
	length := order.Uint32(header[16:])
	if order.Uint64(header[:8]) != nbdOptionReplyMagic || order.Uint32(header[8:12]) != option || length > 4096 {
		return 0, nil, errors.New("invalid QEMU NBD option reply")
	}
	payload := make([]byte, int(length))
	_, err := io.ReadFull(conn, payload)
	return order.Uint32(header[12:16]), payload, err
}

func readBackupNBDStatus(source io.Reader, handle uint64, contextID uint32, remainingExtents int) ([]byte, error) {
	var header [20]byte
	if _, err := io.ReadFull(source, header[:]); err != nil {
		return nil, err
	}
	order := binary.BigEndian
	flags, kind, length := order.Uint16(header[4:6]), order.Uint16(header[6:8]), order.Uint32(header[16:])
	if order.Uint32(header[:4]) != nbdStructuredReplyMagic || order.Uint64(header[8:16]) != handle ||
		kind != nbdBlockStatusReply || flags&^nbdReplyDone != 0 || length < 12 || (length-4)%8 != 0 ||
		int((length-4)/8) > remainingExtents {
		return nil, errors.New("invalid QEMU NBD block status reply")
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(source, payload); err != nil {
		return nil, err
	}
	if order.Uint32(payload[:4]) != contextID {
		return nil, errors.New("unexpected QEMU NBD bitmap context")
	}
	if flags == 0 {
		if _, err := io.ReadFull(source, header[:]); err != nil {
			return nil, err
		}
		if order.Uint32(header[:4]) != nbdStructuredReplyMagic || order.Uint64(header[8:16]) != handle ||
			order.Uint16(header[4:6]) != nbdReplyDone || order.Uint16(header[6:8]) != 0 || order.Uint32(header[16:]) != 0 {
			return nil, errors.New("QEMU did not finish the NBD block status reply")
		}
	}
	return payload[4:], nil
}

func appendBackupBitmapRanges(dirty []backup.DiskRange, descriptors []byte, covered, requestedEnd, capacity uint64) ([]backup.DiskRange, uint64, error) {
	if len(descriptors) == 0 || len(descriptors)%8 != 0 || covered >= requestedEnd || requestedEnd > capacity {
		return nil, 0, errors.New("invalid QEMU backup bitmap coverage")
	}
	for len(descriptors) != 0 {
		length := uint64(binary.BigEndian.Uint32(descriptors[:4]))
		flags := binary.BigEndian.Uint32(descriptors[4:8])
		descriptors = descriptors[8:]
		if covered >= requestedEnd || length == 0 || length > capacity-covered || flags > 1 {
			return nil, 0, errors.New("invalid QEMU backup bitmap extent")
		}
		start := covered
		covered += length
		if covered != capacity && covered%backupBitmapGranularity != 0 {
			return nil, 0, errors.New("unaligned QEMU backup bitmap extent")
		}
		if flags != 0 {
			if last := len(dirty) - 1; last >= 0 && dirty[last].Offset+dirty[last].Length == start {
				dirty[last].Length += length
			} else {
				dirty = append(dirty, backup.DiskRange{Offset: start, Length: length})
			}
		}
	}
	return dirty, covered, nil
}
