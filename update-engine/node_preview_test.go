package update

import (
	"strings"
	"testing"
)

func TestNodePreviewApprovalReceipt(t *testing.T) {
	const config = "etc/bbhyper/nginx.conf"
	preview := NodePreview{ManifestID: strings.Repeat("a", 64), PlanID: strings.Repeat("b", 64), Channel: "stable",
		InstalledVersion: "1.1.0", Version: "1.2.0", Add: 5, Replace: 1, ReviewConfig: []string{config}}
	if !preview.Valid(preview.ManifestID, "stable", "") {
		t.Fatal("valid node preview was rejected")
	}
	if preview.Valid(preview.ManifestID, "stable", preview.PlanID) {
		t.Fatal("a preview was accepted as an approved preparation")
	}
	prepared := preview
	prepared.Prepared, prepared.Reused = true, true
	if !prepared.Valid(preview.ManifestID, "stable", preview.PlanID) || prepared.Valid(preview.ManifestID, "stable", strings.Repeat("c", 64)) {
		t.Fatal("prepared receipt did not pin the expected plan")
	}
	for _, files := range [][]string{nil, {config, config}, {"etc/bbhyper/manager.env"}} {
		prepared.ReviewConfig = files
		if prepared.Valid(preview.ManifestID, "stable", preview.PlanID) {
			t.Fatalf("invalid review file list was accepted: %v", files)
		}
	}
}
