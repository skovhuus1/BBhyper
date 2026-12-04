package backup

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

var (
	ErrRetentionPolicy  = errors.New("invalid backup retention policy")
	ErrRetentionChanged = errors.New("the repository no longer matches the retention plan")
)

type RetentionPolicy struct {
	VMID        string `json:"vmId,omitempty"`
	KeepLast    uint16 `json:"keepLast,omitempty"`
	KeepHourly  uint16 `json:"keepHourly,omitempty"`
	KeepDaily   uint16 `json:"keepDaily,omitempty"`
	KeepWeekly  uint16 `json:"keepWeekly,omitempty"`
	KeepMonthly uint16 `json:"keepMonthly,omitempty"`
	KeepYearly  uint16 `json:"keepYearly,omitempty"`
}

func (policy RetentionPolicy) Valid() bool {
	return (policy.VMID == "" || ValidID(policy.VMID)) &&
		(policy.KeepLast != 0 || policy.KeepHourly != 0 || policy.KeepDaily != 0 ||
			policy.KeepWeekly != 0 || policy.KeepMonthly != 0 || policy.KeepYearly != 0)
}

type RetentionProtection struct {
	ManualHold bool `json:"manualHold"`
	Protected  bool `json:"protected"`
}

type RetentionPoint struct {
	ID             string    `json:"id"`
	VMID           string    `json:"vmId"`
	ManifestSHA256 string    `json:"manifestSha256"`
	CreatedAt      time.Time `json:"createdAt"`
	RetentionProtection
	Keep bool `json:"keep"`
}

type RetentionPlan struct {
	ID         string           `json:"id"`
	Repository string           `json:"repository"`
	AsOf       time.Time        `json:"asOf"`
	Policy     RetentionPolicy  `json:"policy"`
	Points     []RetentionPoint `json:"points"`
}

type RetentionResult struct {
	PlanID          string   `json:"planId"`
	ExpiredPointIDs []string `json:"expiredPointIds"`
	KeptPointIDs    []string `json:"keptPointIds"`
}

func (plan RetentionPlan) ValidApproval() bool {
	if !plan.Policy.Valid() || plan.AsOf.IsZero() || !digestPattern.MatchString(plan.ID) {
		return false
	}
	digest, err := plan.digest()
	return err == nil && plan.ID == digest
}

func (plan RetentionPlan) digest() (string, error) {
	plan.ID = ""
	data, err := json.Marshal(plan)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func selectRetention(repository string, policy RetentionPolicy, now time.Time, points []RetentionPoint) (RetentionPlan, error) {
	if !policy.Valid() || now.IsZero() {
		return RetentionPlan{}, ErrRetentionPolicy
	}
	now = now.UTC()
	slices.SortFunc(points, func(a, b RetentionPoint) int {
		if vm := strings.Compare(a.VMID, b.VMID); vm != 0 {
			return vm
		}
		if when := b.CreatedAt.Compare(a.CreatedAt); when != 0 {
			return when
		}
		return strings.Compare(a.ID, b.ID)
	})
	quotas := [5]int{int(policy.KeepHourly), int(policy.KeepDaily), int(policy.KeepWeekly), int(policy.KeepMonthly), int(policy.KeepYearly)}
	var vm string
	var latest int
	var seen [5]map[time.Time]struct{}
	for index := range points {
		point := &points[index]
		if point.VMID != vm {
			vm, latest = point.VMID, 0
			seen = [5]map[time.Time]struct{}{}
		}
		point.CreatedAt = point.CreatedAt.UTC()
		point.Keep = true
		if (policy.VMID != "" && point.VMID != policy.VMID) || point.Protected || point.ManualHold || point.CreatedAt.After(now) {
			continue
		}
		point.Keep = latest < int(policy.KeepLast)
		latest++
		for period, start := range retentionBuckets(point.CreatedAt) {
			if len(seen[period]) >= quotas[period] {
				continue
			}
			if _, exists := seen[period][start]; !exists {
				if seen[period] == nil {
					seen[period] = make(map[time.Time]struct{})
				}
				seen[period][start] = struct{}{}
				point.Keep = true
			}
		}
	}
	plan := RetentionPlan{Repository: repository, AsOf: now, Policy: policy, Points: points}
	var err error
	plan.ID, err = plan.digest()
	return plan, err
}

func retentionBuckets(when time.Time) [5]time.Time {
	year, month, day := when.Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return [5]time.Time{
		when.Truncate(time.Hour),
		midnight,
		midnight.AddDate(0, 0, -((int(midnight.Weekday()) + 6) % 7)),
		time.Date(year, month, 1, 0, 0, 0, 0, time.UTC),
		time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC),
	}
}
