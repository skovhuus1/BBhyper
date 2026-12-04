package backup

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRetentionCalendarBuckets(t *testing.T) {
	const vm = "10000000-0000-0000-0000-000000000001"
	now := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	points := []RetentionPoint{
		testRetentionPoint(t, vm, 1, "2026-01-05T05:23:00-03:00"),
		testRetentionPoint(t, vm, 2, "2026-01-05T08:13:00Z"),
		testRetentionPoint(t, vm, 3, "2026-01-05T07:55:00Z"),
		testRetentionPoint(t, vm, 4, "2026-01-04T22:15:00Z"),
		testRetentionPoint(t, vm, 5, "2026-01-04T00:02:00Z"),
		testRetentionPoint(t, vm, 6, "2025-12-29T04:30:00Z"),
		testRetentionPoint(t, vm, 7, "2025-12-28T15:00:00Z"),
		testRetentionPoint(t, vm, 8, "2025-10-28T15:00:00Z"),
		testRetentionPoint(t, vm, 9, "2024-12-28T15:00:00Z"),
		testRetentionPoint(t, vm, 10, "2024-10-28T15:00:00Z"),
	}
	for _, test := range []struct {
		name   string
		policy RetentionPolicy
		kept   []int
	}{
		{"hourly", RetentionPolicy{KeepHourly: 2}, []int{1, 3}},
		{"daily", RetentionPolicy{KeepDaily: 2}, []int{1, 4}},
		{"weekly", RetentionPolicy{KeepWeekly: 2}, []int{1, 4}},
		{"monthly", RetentionPolicy{KeepMonthly: 2}, []int{1, 6}},
		{"yearly", RetentionPolicy{KeepYearly: 3}, []int{1, 6, 9}},
		{"combined", RetentionPolicy{KeepLast: 2, KeepHourly: 2, KeepDaily: 2, KeepYearly: 2}, []int{1, 2, 3, 4, 6}},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan, err := selectRetention("repo", test.policy, now, slices.Clone(points))
			if err != nil || !digestPattern.MatchString(plan.ID) {
				t.Fatalf("plan %+v: %v", plan, err)
			}
			var actual []string
			for _, point := range plan.Points {
				if point.Keep {
					actual = append(actual, point.ID)
				}
			}
			var wanted []string
			for _, index := range test.kept {
				wanted = append(wanted, points[index-1].ID)
			}
			if !slices.Equal(actual, wanted) {
				t.Fatalf("kept %v, want %v", actual, wanted)
			}
		})
	}
}

func TestRetentionProtectionAndScope(t *testing.T) {
	target, other := "10000000-0000-0000-0000-000000000001", "10000000-0000-0000-0000-000000000002"
	now := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	points := []RetentionPoint{
		testRetentionPoint(t, target, 1, "2026-01-07T08:00:00Z"),
		testRetentionPoint(t, target, 2, "2026-01-07T08:00:00Z"),
		testRetentionPoint(t, target, 3, "2026-01-05T07:00:00Z"),
		testRetentionPoint(t, target, 4, "2026-01-04T22:15:00Z"),
		testRetentionPoint(t, target, 5, "2026-01-10T00:02:00Z"),
		testRetentionPoint(t, other, 6, "2026-01-08T04:30:00Z"),
		testRetentionPoint(t, other, 7, "2026-01-04T15:00:00Z"),
	}
	points[2].ManualHold = true
	points[3].Protected = true
	policy := RetentionPolicy{VMID: target, KeepLast: 1}
	plan, err := selectRetention("repo", policy, now, slices.Clone(points))
	if err != nil {
		t.Fatal(err)
	}
	for _, point := range plan.Points {
		if point.Keep != (point.ID != points[1].ID) {
			t.Fatalf("unexpected selection: %+v", point)
		}
	}
	reversed := slices.Clone(points)
	slices.Reverse(reversed)
	reordered, err := selectRetention("repo", policy, now, reversed)
	if err != nil || reordered.ID != plan.ID {
		t.Fatalf("the inventory order changed the approval ID: %+v, %v", reordered, err)
	}
	points[2].ManualHold = false
	changed, err := selectRetention("repo", policy, now, points)
	if err != nil || changed.ID == plan.ID {
		t.Fatalf("a protection change did not invalidate the approval: %+v, %v", changed, err)
	}
	if plan, err := selectRetention("repo", RetentionPolicy{}, now, points); err != ErrRetentionPolicy || plan.ID != "" {
		t.Fatalf("an empty policy produced a plan: %+v, %v", plan, err)
	}
}

func testRetentionPoint(t *testing.T, vm string, i int, created string) RetentionPoint {
	t.Helper()
	at, err := time.Parse(time.RFC3339, created)
	if err != nil {
		t.Fatal(err)
	}
	return RetentionPoint{ID: fmt.Sprintf("20000000-0000-0000-0000-%012x", i),
		VMID: vm, CreatedAt: at, ManifestSHA256: strings.Repeat("a", 64)}
}
