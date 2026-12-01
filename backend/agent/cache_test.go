package agent

import (
	"strings"
	"testing"

	"virtualization-platform/backend/media"
	"virtualization-platform/compute-engine"
)

func TestCacheCleanupRequiresMatchingCompletionAndNoVMReferences(t *testing.T) {
	first, second := compute.NewID(), compute.NewID()
	ref := media.CacheReference{ID: compute.NewID(), SHA256: strings.Repeat("a", 64)}
	completed := compute.Definition{ID: first,
		FinishedInstallation: compute.ISOAttachment{Name: "guest.iso", SHA256: ref.SHA256, Temporary: true},
		FinishedCacheID:      ref.ID}
	stillUsing := compute.Definition{ID: second, ISO: "another-name.iso", ISOTemporary: true, ISOSHA256: ref.SHA256}
	if got := cacheReferences([]compute.Definition{completed, stillUsing}, first, ref); got != media.CacheInUse {
		t.Fatalf("shared cache became eligible while another VM referenced it: %s", got)
	}
	if got := cacheReferences([]compute.Definition{completed}, first, ref); got != "" {
		t.Fatalf("confirmed and unreferenced cache was not eligible: %s", got)
	}
	ref.ID = compute.NewID()
	if got := cacheReferences([]compute.Definition{completed}, first, ref); got != media.CacheRetained {
		t.Fatalf("an earlier installation authorized deletion of a new cache object: %s", got)
	}
	if got := cacheReferences(nil, first, ref); got != media.CacheRetained {
		t.Fatalf("an unknown installation authorized deletion: %s", got)
	}
}
