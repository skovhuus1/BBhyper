package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type ZFSPoolPerformance struct {
	ReadIOPS       int64 `json:"readIOPS"`
	WriteIOPS      int64 `json:"writeIOPS"`
	ReadBytesPS    int64 `json:"readBytesPS"`
	WriteBytesPS   int64 `json:"writeBytesPS"`
	ReadLatencyNS  int64 `json:"readLatencyNS,omitempty"`
	WriteLatencyNS int64 `json:"writeLatencyNS,omitempty"`
	PendingIO      int64 `json:"pendingIO"`
	ActiveIO       int64 `json:"activeIO"`
}

func (p ZFSPoolPerformance) Valid() bool {
	return p.ReadIOPS >= 0 && p.WriteIOPS >= 0 && p.ReadBytesPS >= 0 && p.WriteBytesPS >= 0 &&
		p.ReadLatencyNS >= 0 && p.WriteLatencyNS >= 0 && p.PendingIO >= 0 && p.ActiveIO >= 0
}

const MaxZFSPoolSamples = 256

// ReadZFSPoolPerformance measures one interval for all imported pools at once.
// The open kstat files distinguish a pool instance from a new import with the
// same name and GUID, which could otherwise look like a counter wrap in iostat.
func ReadZFSPoolPerformance(ctx context.Context, interval time.Duration) (map[string]ZFSPoolPerformance, error) {
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	if interval <= 0 {
		return nil, errZFSOutput
	}
	const root = "/proc/spl/kstat/zfs"
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type poolInstance struct {
		guid string
		file *os.File
	}
	instances := make(map[string]poolInstance)
	for _, entry := range entries {
		if !entry.IsDir() || !zfsPoolName.MatchString(entry.Name()) || len(instances) == MaxZFSPoolSamples {
			continue
		}
		file, err := os.Open(filepath.Join(root, entry.Name(), "guid"))
		if err != nil {
			continue
		}
		guid := readZFSGUID(file)
		if guid == "" {
			file.Close()
			continue
		}
		instances[entry.Name()] = poolInstance{guid, file}
	}
	for _, instance := range instances {
		defer instance.file.Close()
	}
	if len(instances) == 0 {
		return nil, nil
	}
	tool, err := exec.LookPath("zpool")
	if err != nil {
		return nil, err
	}
	output, err := runZFSQuery(ctx, interval+5*time.Second, tool, "iostat", "-Hplyq",
		strconv.FormatFloat(interval.Seconds(), 'f', -1, 64), "1")
	if err != nil {
		return nil, err
	}
	measurements, err := parseZFSPoolPerformance(string(output))
	if err != nil {
		return nil, err
	}
	result := make(map[string]ZFSPoolPerformance, len(instances))
	for name, instance := range instances {
		sample, ok := measurements[name]
		if !ok {
			continue
		}
		current, err := os.Open(filepath.Join(root, name, "guid"))
		if err != nil {
			continue
		}
		first, firstErr := instance.file.Stat()
		last, lastErr := current.Stat()
		if firstErr == nil && lastErr == nil && os.SameFile(first, last) && readZFSGUID(current) == instance.guid {
			result[instance.guid] = sample
		}
		current.Close()
	}
	return result, nil
}

func readZFSGUID(file *os.File) string {
	data, err := io.ReadAll(io.LimitReader(file, 64))
	value := strings.TrimSpace(string(data))
	if err != nil || !ValidZFSGUID(value) {
		return ""
	}
	return value
}

func parseZFSPoolPerformance(output string) (map[string]ZFSPoolPerformance, error) {
	result := make(map[string]ZFSPoolPerformance)
	if output == "" {
		return result, nil
	}
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		// zpool iostat -Hplyq prints six capacity/rate columns, eleven
		// latency columns in ns, and seven pending/active queue pairs.
		fields := strings.Split(line, "\t")
		if len(fields) != 32 || !zfsPoolName.MatchString(fields[0]) {
			return nil, fmt.Errorf("%w: invalid iostat pool row with %d columns", errZFSOutput, len(fields))
		}
		var values [31]int64
		for i, field := range fields[1:] {
			// A latency histogram with no completed operations is printed
			// as "-" even in the machine-readable output.
			if i >= 6 && i < 17 && field == "-" {
				continue
			}
			value, err := strconv.ParseInt(field, 10, 64)
			if err != nil || value < 0 {
				return nil, fmt.Errorf("%w: invalid numeric iostat column %d", errZFSOutput, i+2)
			}
			values[i] = value
		}
		sample := ZFSPoolPerformance{
			ReadIOPS: values[2], WriteIOPS: values[3], ReadBytesPS: values[4], WriteBytesPS: values[5],
			ReadLatencyNS: values[6], WriteLatencyNS: values[7],
		}
		for i := 17; i < len(values); i += 2 {
			if sample.PendingIO > math.MaxInt64-values[i] || sample.ActiveIO > math.MaxInt64-values[i+1] {
				return nil, errZFSOutput
			}
			sample.PendingIO += values[i]
			sample.ActiveIO += values[i+1]
		}
		if _, exists := result[fields[0]]; exists {
			return nil, errZFSOutput
		}
		result[fields[0]] = sample
	}
	return result, nil
}
