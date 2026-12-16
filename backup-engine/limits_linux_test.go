package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRepositoryLimits(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	const a = "a1b190be-ae78-4ce8-84cf-cd1f6a2293bd"
	const b = "b6dbd76b-3b08-4ce0-89ad-a69a79de0c30"
	set := func(id string, limits repositoryLimits) {
		data, _ := json.Marshal(limits)
		if err := os.WriteFile(filepath.Join(config, id+".json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	set(a, repositoryLimits{2, 1 << 30, 20, 1 << 30, 10000})
	set(b, repositoryLimits{1, 1 << 30, 10000, 1 << 30, 10000})
	first, free, err := acquireLimits(ctx, config, work, b, a, b)
	if err != nil {
		t.Fatal(err)
	}
	defer free()
	blocked, cancel := context.WithTimeout(ctx, 60*time.Millisecond)
	defer cancel()
	if _, _, err = acquireLimits(blocked, config, work, a, b); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting for busy destination: %v", err)
	}
	second, release, err := acquireLimits(ctx, config, work, a)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	run := func(ctx context.Context) error {
		for i := 0; i < 5; i++ {
			if _, err := Copy(ctx, io.Discard, bytes.NewReader(make([]byte, 1024))); err != nil {
				return err
			}
		}
		return nil
	}
	start := time.Now()
	results := make(chan error, 2)
	for _, job := range []context.Context{first, second} {
		go func() { results <- run(job) }()
	}
	for range 2 {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) < 440*time.Millisecond {
		t.Fatal("shared operation limit exceeded")
	}
	free()
	release()
	for _, limits := range []repositoryLimits{{1, 20480, 10000, 1 << 30, 10000}, {1, 1 << 30, 10000, 20480, 10000}, {1, 1 << 30, 10000, 1 << 30, 20}} {
		set(b, limits)
		c, stop, e := acquireLimits(ctx, config, work, b)
		if e != nil {
			t.Fatal(e)
		}
		start = time.Now()
		err = run(c)
		stop()
		if err != nil || time.Since(start) < 190*time.Millisecond {
			t.Fatalf("limit %+v not enforced: %v", limits, err)
		}
	}
	set(a, repositoryLimits{})
	if _, _, err := acquireLimits(ctx, config, work, a); err == nil {
		t.Fatal("invalid limits ignored")
	}
}
