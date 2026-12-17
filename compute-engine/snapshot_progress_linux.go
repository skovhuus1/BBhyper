package compute

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// qemu-img -p writes carriage-return separated "(xx.xx/100%)" records.
// Never buffer the whole stream or let optional reporting abort the operation.
type snapshotMeter struct {
	stage  string
	report func(SnapshotRestoreProgress)
	record []byte
	last   int
	saved  time.Time
}

func (m *snapshotMeter) Write(data []byte) (int, error) {
	for _, b := range data {
		if b == '\r' || b == '\n' {
			text := strings.TrimSpace(string(m.record))
			m.record = m.record[:0]
			if !strings.HasPrefix(text, "(") || !strings.HasSuffix(text, "/100%)") {
				continue
			}
			value, err := strconv.ParseFloat(strings.TrimSuffix(text[1:], "/100%)"), 64)
			if err != nil || !(value >= 0 && value <= 100) {
				continue
			}
			n := int(value)
			if n <= m.last || (n < 100 && time.Since(m.saved) < time.Second) {
				continue
			}
			m.report(SnapshotRestoreProgress{Stage: m.stage, Percent: &n})
			m.last = n
			m.saved = time.Now()
		} else if len(m.record) < 64 {
			m.record = append(m.record, b)
		}
	}
	return len(data), nil
}

func (source openDiskImport) runImageOperation(ctx context.Context, files []*os.File, stage, operation string, args ...string) error {
	if source.snapshotProgress == nil {
		_, err := source.sandbox.image(ctx, files, append([]string{operation}, args...)...)
		return err
	}
	source.snapshotProgress(SnapshotRestoreProgress{Stage: stage})
	command := source.sandbox.command(ctx, files, imageTool, append([]string{operation, "-p"}, args...)...)
	command.Stdout = &snapshotMeter{stage: stage, report: source.snapshotProgress, last: -1}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("isolated qemu-img %s: %w: %s", operation, err, stderr.Bytes())
	}
	return nil
}
