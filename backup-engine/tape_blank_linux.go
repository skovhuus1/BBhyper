package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	scsiGenericIO      = 0x2285
	scsiFromDevice     = -3
	scsiCheckCondition = 0x02
	scsiDriverSense    = 0x08
	scsiBlankCheck     = 0x08
)

// Matches Linux's sg_io_hdr_t ABI. The probe only issues a variable-block READ(6).
type tapeSCSIRequest struct {
	interfaceID    int32
	direction      int32
	commandLength  uint8
	senseCapacity  uint8
	iovecCount     uint16
	transferLength uint32
	data           unsafe.Pointer
	command        unsafe.Pointer
	sense          unsafe.Pointer
	timeoutMS      uint32
	flags          uint32
	packetID       int32
	userPointer    unsafe.Pointer
	status         uint8
	maskedStatus   uint8
	messageStatus  uint8
	senseLength    uint8
	hostStatus     uint16
	driverStatus   uint16
	residual       int32
	durationMS     uint32
	info           uint32
}

// Native tape reads can hide the SCSI sense code on a blank cartridge.
// Require the drive's blank-check response at BOT. The caller also verifies
// end-of-data position before labelling.
func (t *linuxTape) confirmBlank(ctx context.Context) (bool, error) {
	if err := t.position(ctx, 0); err != nil {
		return false, err
	}
	timeout := 10 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if timeout <= 0 {
		return false, context.DeadlineExceeded
	}
	original := make([]byte, tapeBlockSize)
	if _, err := rand.Read(original); err != nil {
		return false, err
	}
	block := bytes.Clone(original)
	sense := make([]byte, 64)
	length := uint32(len(block))
	command := [6]byte{0x08, 0, byte(length >> 16), byte(length >> 8), byte(length), 0}
	request := tapeSCSIRequest{
		interfaceID: 'S', direction: scsiFromDevice, commandLength: uint8(len(command)), senseCapacity: uint8(len(sense)),
		transferLength: length, data: unsafe.Pointer(&block[0]), command: unsafe.Pointer(&command[0]),
		sense: unsafe.Pointer(&sense[0]), timeoutMS: uint32(max(1, timeout.Milliseconds())),
	}
	_, _, errno := unix.Syscall(unix.SYS_IOCTL, t.Fd(), scsiGenericIO, uintptr(unsafe.Pointer(&request)))
	runtime.KeepAlive(t.File)
	if errno != 0 {
		return false, errno
	}
	if request.status != scsiCheckCondition || request.hostStatus != 0 ||
		(request.driverStatus != 0 && request.driverStatus != scsiDriverSense) ||
		int(request.senseLength) > len(sense) || !isTapeBlankSense(sense[:request.senseLength]) {
		return false, nil
	}
	// Some transports omit a residual on CHECK CONDITION. In that case the
	// original random buffer confirms that the read transferred no data.
	if request.residual != int32(length) && !bytes.Equal(block, original) {
		return false, nil
	}
	return true, t.position(ctx, 0)
}

func isTapeBlankSense(sense []byte) bool {
	if len(sense) < 4 {
		return false
	}
	var key, asc, qualifier byte
	switch sense[0] & 0x7f {
	case 0x70: // Fixed-format current sense data.
		if len(sense) < 14 || int(sense[7])+8 < 14 {
			return false
		}
		key, asc, qualifier = sense[2]&0x0f, sense[12], sense[13]
	case 0x72: // Descriptor-format current sense data.
		key, asc, qualifier = sense[1]&0x0f, sense[2], sense[3]
	default:
		return false
	}
	return key == scsiBlankCheck && asc == 0 && (qualifier == 0 || qualifier == 5)
}
