package main

import (
	"context"
	"strings"
	"testing"
)

func TestLocalConsoleShowsManagementAndKeyboardActions(t *testing.T) {
	screen := consoleScreen{summary: map[string]string{
		"version": "BBHyper 0.1.0", "Host": "bbhyper-test", "IP": "192.168.4.20",
		"Web": "https://192.168.4.20", "MAC": "02:bb:00:00:04:20", "CPU": "6 logical CPUs", "VMs": "2 running",
	}}
	for _, viewport := range [][2]int{{80, 25}, {48, 17}} {
		frame := screen.render(viewport[0], viewport[1])
		for _, label := range []string{"BBHyper", "bbhyper-test", "https://192.168.4.20", "02:bb:00:00:04:20", "Local administrator login"} {
			if !strings.Contains(frame, label) {
				t.Errorf("the %dx%d console is missing %q", viewport[0], viewport[1], label)
			}
		}
	}

	ctx := context.Background()
	screen.handleKey(ctx, consoleDown, 25)
	if !strings.Contains(screen.render(80, 25), consoleSelected+" >  2   System and services") {
		t.Fatal("the selected action did not follow the arrow key")
	}
	if !screen.handleKey(ctx, 'r', 25) {
		t.Fatal("the refresh key did not request another host status read")
	}

	screen.live = true
	screen.handleKey(ctx, '4', 25)
	if !screen.confirm || !strings.Contains(screen.render(80, 25), "Press Y to restart or Esc to return.") {
		t.Fatal("restarting from live media should require explicit confirmation")
	}
	screen.handleKey(ctx, '\x1b', 25)
	if screen.confirm || screen.detailTitle != "" {
		t.Fatal("the Escape key did not return to the dashboard")
	}
}
