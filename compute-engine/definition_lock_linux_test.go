package compute

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDefinitionWriterBlocksServiceStartupRead(t *testing.T) {
	dir := t.TempDir()
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	done := make(chan error, 1)
	go func() {
		done <- WithDefinitionLock(t.Context(), dir, true, func() error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("could not lock local definitions: %v", err)
	case <-time.After(time.Second):
		t.Fatal("definition writer failed to acquire lock")
	}
	wait, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err := WithDefinitionLock(wait, dir, false, func() error {
		t.Error("startup read entered while the writer was active")
		return nil
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected read lock timeout, got %v", err)
	}
}
