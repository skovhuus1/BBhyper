package compute

import (
	"strings"
	"testing"
)

func TestSnapshotMeter(t *testing.T) {
	var values []int
	meter := snapshotMeter{stage: "copy", last: -1, report: func(p SnapshotRestoreProgress) {
		if !p.Valid() || p.Stage != "copy" {
			t.Fatal(p)
		}
		values = append(values, *p.Percent)
	}}
	for _, text := range []string{"\r    (34.", "67/100%)\r (NaN/100%)\r (130/100%)\n", strings.Repeat("x", 10000) + "\r", "(100.00/100%)\r\n"} {
		if n, err := meter.Write([]byte(text)); n != len(text) || err != nil {
			t.Fatalf("write %d %v", n, err)
		}
	}
	if len(values) != 2 || values[0] != 34 || values[1] != 100 || cap(meter.record) > 128 {
		t.Fatal(values)
	}
}

func TestSnapshotProgressValidation(t *testing.T) {
	var request FilesystemSnapshotRestoreRequest
	for _, test := range []struct {
		stage string
		n     int
		ok    bool
	}{
		{"copy", 0, true}, {"verify", 100, true}, {"publish", 1, false}, {"copy", -1, false}, {"prepare", 50, false}, {"verify", 101, false}, {"other", 0, false},
	} {
		status := FilesystemSnapshotRestoreStatus{State: "pending", Progress: &SnapshotRestoreProgress{Stage: test.stage, Percent: &test.n}}
		if status.Valid(request) != test.ok {
			t.Fatal(test)
		}
	}
}
