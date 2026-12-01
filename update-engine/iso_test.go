package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestISOPartLayout(t *testing.T) {
	parts, err := imageParts(2*isoPartSize + 17)
	if err != nil || len(parts) != 3 ||
		parts[0] != (Asset{Name: Image + ".part0001", Size: isoPartSize}) ||
		parts[1] != (Asset{Name: Image + ".part0002", Size: isoPartSize}) ||
		parts[2] != (Asset{Name: Image + ".part0003", Size: 17}) {
		t.Fatalf("unexpected ISO part layout: %v, %v", parts, err)
	}
	if _, err := imageParts(int64(isoPartSize)*maxISOParts + 1); err == nil {
		t.Fatal("an image above the GitHub asset limit was accepted")
	}
}

func TestISOAssemblyPublishesOnlyVerifiedBytes(t *testing.T) {
	base := t.TempDir()
	source, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	for _, file := range assets {
		if err := source.WriteFile(file, []byte("fixture-"+file), 0600); err != nil {
			t.Fatal(err)
		}
	}
	manifest, err := CreateManifest(source, "1.1.0", "stable", strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	partDirectory := filepath.Join(base, "download")
	if err := manifest.SplitISO(t.Context(), source, partDirectory); err != nil {
		t.Fatal(err)
	}
	parts, err := os.OpenRoot(partDirectory)
	if err != nil {
		t.Fatal(err)
	}
	defer parts.Close()
	part := Image + ".part0001"
	data, err := parts.ReadFile(part)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(base, "verified")

	for _, failure := range []struct {
		name   string
		change func() error
	}{
		{"missing", func() error { return parts.Remove(part) }},
		{"truncated", func() error { return parts.WriteFile(part, data[:len(data)-1], 0600) }},
		{"altered", func() error { return parts.WriteFile(part, append([]byte("X"), data[1:]...), 0600) }},
		{"unexpected", func() error { return parts.WriteFile(Image+".part0002", data, 0600) }},
	} {
		t.Run(failure.name, func(t *testing.T) {
			if err := parts.WriteFile(part, data, 0600); err != nil {
				t.Fatal(err)
			}
			if err := failure.change(); err != nil {
				t.Fatal(err)
			}
			if err := manifest.AssembleISO(t.Context(), parts, output); err == nil {
				t.Fatal("invalid source was accepted")
			}
			if _, err := os.Stat(output); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid source published an output: %v", err)
			}
		})
	}
	if err := parts.Remove(Image + ".part0002"); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := manifest.AssembleISO(ctx, parts, output); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled assembly returned %v", err)
	}
	for range 2 {
		if err := manifest.AssembleISO(t.Context(), parts, output); err != nil {
			t.Fatal(err)
		}
	}
	name := filepath.Join(output, Image)
	if actual, err := os.ReadFile(name); err != nil || string(actual) != string(data) {
		t.Fatalf("assembled bytes did not match: %v", err)
	}
	const existing = "existing image"
	if err := os.WriteFile(name, []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}
	if err := manifest.AssembleISO(t.Context(), parts, output); err == nil {
		t.Fatal("assembly replaced a different existing image")
	}
	if actual, err := os.ReadFile(name); err != nil || string(actual) != existing {
		t.Fatalf("existing image changed: %v", err)
	}
}
