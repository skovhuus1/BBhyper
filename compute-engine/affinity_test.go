package compute

import (
	"encoding/json"
	"testing"
)

func TestHostAffinity(t *testing.T) {
	a, b, c, vm := NewID(), NewID(), NewID(), NewID()
	data, _ := json.Marshal([]HostAffinity{{VM: vm, Require: []string{a, b}, Exclude: []string{b}}})
	if allowedOnHost(data, vm, a) != nil || allowedOnHost(data, vm, b) == nil || allowedOnHost(data, vm, c) == nil || allowedOnHost(data, NewID(), b) != nil {
		t.Fatal("host constraints ignored")
	}
}
