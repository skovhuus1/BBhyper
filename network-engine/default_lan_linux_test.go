package network

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestSeedUntaggedLAN(t *testing.T) {
	for _, mode := range []string{"new", "occupied", "existing"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if mode == "existing" {
				if err := Define(dir, PortGroup{VLAN: 123, Name: "Existing"}); err != nil {
					t.Fatal(err)
				}
			}
			free := func(context.Context, uint16) (bool, error) { return mode == "occupied", nil }
			var generation string
			for range 2 {
				if err := seedUntaggedLAN(t.Context(), dir, free); err != nil {
					t.Fatal(err)
				}
				g, err := Group(dir, 2)
				if mode != "new" {
					if !errors.Is(err, os.ErrNotExist) {
						t.Fatal(g, err)
					}
					continue
				}
				if err != nil || g.Name != "LAN" || g.Generation == "" || g.InternetSharing || generation != "" && g.Generation != generation {
					t.Fatal(g, err)
				}
				generation = g.Generation
			}
		})
	}
}
