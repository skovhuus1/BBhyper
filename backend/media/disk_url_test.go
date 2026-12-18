package media

import (
	"context"
	"testing"
)

func TestDiskURLRejectsPrivateSources(t *testing.T) {
	for _, s := range []string{"http://example.org/a", "https://127.0.0.1/a", "https://[::1]/a", "https://user@localhost/a", "file:///tmp/secret"} {
		if r, err := OpenDiskURL(context.Background(), s); err == nil {
			r.Body.Close()
			t.Fatal(s)
		}
	}
}
