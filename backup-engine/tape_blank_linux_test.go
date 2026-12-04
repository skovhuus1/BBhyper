package backup

import "testing"

func TestTapeBlankSenseRequiresCurrentBlankCheck(t *testing.T) {
	for _, test := range []struct {
		name  string
		sense []byte
		blank bool
	}{
		{"fixed blank check", []byte{0x70, 0, 0x48, 0, 0, 0, 0, 10, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}, true},
		{"descriptor end of data", []byte{0x72, 0x08, 0, 5, 0, 0, 0, 0}, true},
		{"descriptor no medium", []byte{0x72, 0x02, 0x3a, 0, 0, 0, 0, 0}, false},
		{"deferred blank check", []byte{0x73, 0x08, 0, 5, 0, 0, 0, 0}, false},
		{"truncated fixed sense", []byte{0x70, 0, 0x48, 0}, false},
		{"foreign zero block", make([]byte, 18), false},
	} {
		if got := isTapeBlankSense(test.sense); got != test.blank {
			t.Errorf("%s: %v, want %v", test.name, got, test.blank)
		}
	}
}
