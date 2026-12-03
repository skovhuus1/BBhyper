package storage

import (
	"context"
	"errors"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	ErrZFSScrubBlocked = errors.New("the ZFS pool cannot start a scrub")
	ErrZFSScrubUnknown = errors.New("the ZFS scrub could not be confirmed")
	scrubFinished      = regexp.MustCompile(`^scrub repaired ([0-9.]+[BKMGTPEZ]?) in (.+) with ([0-9]+) errors on (.+)$`)
	scrubProgress      = regexp.MustCompile(`^([0-9.]+[BKMGTPEZ]?) repaired, ([0-9.]+)% done(?:, (.+) to go)?`)
	zfsDuration        = regexp.MustCompile(`^(?:([0-9]{1,6}) days )?([0-9]{2}):([0-9]{2}):([0-9]{2})$`)
	scrubRepairSize    = regexp.MustCompile(`^[0-9]{1,6}(?:\.[0-9]{1,3})?[BKMGTPEZ]?$`)
)

type ZFSScrubStatus struct {
	PoolGUID   string     `json:"poolGuid"`
	Pool       string     `json:"pool"`
	State      string     `json:"state"`
	StartedAt  *time.Time `json:"startedAt,omitempty"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
	RepairSize string     `json:"repairSize,omitempty"`
	ScanErrors *uint64    `json:"scanErrors,omitempty"`
	DataErrors *uint64    `json:"dataErrors,omitempty"`
	Progress   *float64   `json:"progress,omitempty"`
	ETASeconds *int64     `json:"etaSeconds,omitempty"`
	CanStart   bool       `json:"canStart"`
}

func (s ZFSScrubStatus) Valid(guid string) bool {
	if !ValidZFSGUID(guid) || s.PoolGUID != guid || !zfsPoolName.MatchString(s.Pool) ||
		(s.RepairSize != "" && !scrubRepairSize.MatchString(s.RepairSize)) ||
		(s.Progress != nil && (math.IsNaN(*s.Progress) || *s.Progress < 0 || *s.Progress > 100)) ||
		(s.ETASeconds != nil && *s.ETASeconds < 0) {
		return false
	}
	switch s.State {
	case "idle":
		return s.StartedAt == nil && s.FinishedAt == nil
	case "running", "paused":
		return s.StartedAt != nil && s.FinishedAt == nil && !s.CanStart
	case "completed":
		return s.StartedAt != nil && s.FinishedAt != nil && !s.FinishedAt.Before(*s.StartedAt) &&
			s.RepairSize != "" && s.ScanErrors != nil
	case "canceled":
		return s.StartedAt == nil && s.FinishedAt != nil
	case "busy":
		return !s.CanStart
	default:
		return false
	}
}

func ReadZFSScrubStatus(ctx context.Context, guid string) (ZFSScrubStatus, error) {
	if !ValidZFSGUID(guid) {
		return ZFSScrubStatus{}, ErrZFSPoolNotFound
	}
	pool, err := zfsPool(ctx, guid)
	if err != nil {
		return ZFSScrubStatus{}, err
	}
	result, err := readZFSScrub(ctx, pool)
	if err != nil {
		return ZFSScrubStatus{}, err
	}
	current, err := zfsPool(ctx, guid)
	if err != nil || current.Name != pool.Name {
		return ZFSScrubStatus{}, ErrZFSUnavailable
	}
	return result, nil
}

func readZFSScrub(ctx context.Context, pool ZFSPool) (ZFSScrubStatus, error) {
	tool, err := exec.LookPath("zpool")
	if err != nil {
		return ZFSScrubStatus{}, ErrZFSUnavailable
	}
	output, err := runZFSQuery(ctx, 4*time.Second, tool, "status", "-p", pool.Name)
	if err != nil {
		return ZFSScrubStatus{}, ErrZFSUnavailable
	}
	status, err := parseZFSScrubStatus(string(output), pool)
	if err != nil {
		return ZFSScrubStatus{}, err
	}
	if status.State == "idle" || status.State == "completed" || status.State == "canceled" {
		readonly, err := runZFSQuery(ctx, 2*time.Second, tool, "get", "-H", "-o", "value", "readonly", pool.Name)
		status.CanStart = err == nil && strings.TrimSpace(string(readonly)) == "off" &&
			(pool.Health == "ONLINE" || pool.Health == "DEGRADED")
	}
	return status, nil
}

func StartZFSScrub(ctx context.Context, guid string) error {
	pool, err := zfsPool(ctx, guid)
	if err != nil {
		return err
	}
	status, err := readZFSScrub(ctx, pool)
	if err != nil {
		return err
	}
	if !status.CanStart {
		return ErrZFSScrubBlocked
	}
	current, err := zfsPool(ctx, guid)
	if err != nil || current.Name != pool.Name {
		return ErrZFSUnavailable
	}
	tool, err := exec.LookPath("zpool")
	if err != nil {
		return ErrZFSUnavailable
	}
	if _, err := runZFSQuery(ctx, 8*time.Second, tool, "scrub", pool.Name); err != nil {
		return ErrZFSScrubUnknown
	}
	return nil
}

func parseZFSScrubStatus(output string, pool ZFSPool) (ZFSScrubStatus, error) {
	status := ZFSScrubStatus{PoolGUID: pool.GUID, Pool: pool.Name, State: "idle"}
	var correctPool, health, otherActive bool
	for line := range strings.SplitSeq(output, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "pool: "):
			correctPool = line == "pool: "+pool.Name
		case strings.HasPrefix(line, "state: "):
			health = zfsPoolHealth.MatchString(strings.TrimPrefix(line, "state: "))
		case strings.HasPrefix(line, "scan: "):
			scan := strings.TrimPrefix(line, "scan: ")
			switch {
			case strings.HasPrefix(scan, "scrub in progress since "):
				status.State = "running"
				status.StartedAt = zfsScanTime(strings.TrimPrefix(scan, "scrub in progress since "))
			case strings.HasPrefix(scan, "scrub paused since "):
				status.State = "paused"
			case strings.HasPrefix(scan, "scrub canceled on "):
				status.State = "canceled"
				status.FinishedAt = zfsScanTime(strings.TrimPrefix(scan, "scrub canceled on "))
			case strings.HasPrefix(scan, "scrub repaired "):
				if !completedZFSScan(&status, scan) {
					return ZFSScrubStatus{}, ErrZFSUnavailable
				}
			case scan == "none requested" || strings.HasPrefix(scan, "resilvered ") ||
				strings.Contains(scan, " canceled on ") || strings.HasPrefix(scan, "scrubbed "):
			default:
				otherActive = true
			}
		case status.State == "paused" && strings.HasPrefix(line, "scrub started on "):
			status.StartedAt = zfsScanTime(strings.TrimPrefix(line, "scrub started on "))
		case status.State == "running" || status.State == "paused":
			if match := scrubProgress.FindStringSubmatch(line); match != nil {
				status.RepairSize = match[1]
				if progress, err := strconv.ParseFloat(match[2], 64); err == nil && progress >= 0 {
					progress = min(progress, 100)
					status.Progress = &progress
				}
				status.ETASeconds = zfsScanDuration(match[3])
			}
		}
		if line == "errors: No known data errors" {
			zero := uint64(0)
			status.DataErrors = &zero
		} else if count, found := strings.CutPrefix(line, "errors: "); found {
			first, _, _ := strings.Cut(count, " ")
			if n, err := strconv.ParseUint(first, 10, 64); err == nil {
				status.DataErrors = &n
			}
		}
	}
	if otherActive && status.State != "running" && status.State != "paused" {
		status.State = "busy"
	}
	if !correctPool || !health || !status.Valid(pool.GUID) {
		return ZFSScrubStatus{}, ErrZFSUnavailable
	}
	return status, nil
}

func completedZFSScan(status *ZFSScrubStatus, scan string) bool {
	match := scrubFinished.FindStringSubmatch(scan)
	if match == nil {
		return false
	}
	duration, finished := zfsScanDuration(match[2]), zfsScanTime(match[4])
	errors, err := strconv.ParseUint(match[3], 10, 64)
	if duration == nil || finished == nil || err != nil {
		return false
	}
	started := finished.Add(-time.Duration(*duration) * time.Second)
	status.State, status.RepairSize, status.ScanErrors = "completed", match[1], &errors
	status.StartedAt, status.FinishedAt = &started, finished
	return true
}

func zfsScanTime(input string) *time.Time {
	at, err := time.Parse(time.ANSIC, input)
	if err != nil {
		return nil
	}
	return &at
}

func zfsScanDuration(input string) *int64 {
	match := zfsDuration.FindStringSubmatch(input)
	if match == nil {
		return nil
	}
	var result int64
	for index, unit := range []int64{86400, 3600, 60, 1} {
		part, _ := strconv.ParseInt(match[index+1], 10, 64)
		result += part * unit
	}
	if result > math.MaxInt64/int64(time.Second) {
		return nil
	}
	return &result
}
