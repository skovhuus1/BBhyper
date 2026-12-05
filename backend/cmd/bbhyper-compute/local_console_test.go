package main

import (
	"context"
	"path/filepath"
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

func TestLocalConsoleLanguagePersistsAcrossViews(t *testing.T) {
	path := filepath.Join(t.TempDir(), "console-language")
	screen := consoleScreen{
		language: readConsoleLanguage(path, "en_US.UTF-8"), languagePath: path,
		summary: map[string]string{"IP": "192.168.4.20", "Web": "https://192.168.4.20", "MAC": "02:bb:00:00:04:20"},
	}
	ctx := context.Background()
	screen.handleKey(ctx, consoleLanguage, 25)
	if got := readConsoleLanguage(path, "en_US.UTF-8"); got != "da" {
		t.Fatalf("the terminal did not store Danish: %q", got)
	}
	for _, viewport := range [][2]int{{80, 25}, {48, 17}} {
		frame := screen.render(viewport[0], viewport[1])
		for _, label := range []string{"LOKAL VÆRTSKONSOL", "Management-netværk", "F2 DA/EN", "02:bb:00:00:04:20"} {
			if !strings.Contains(frame, label) {
				t.Errorf("the %dx%d Danish console is missing %q", viewport[0], viewport[1], label)
			}
		}
	}
	reopened := consoleScreen{language: readConsoleLanguage(path, "en_US.UTF-8"), languagePath: path}
	reopened.handleKey(ctx, 'l', 25)
	if got := readConsoleLanguage(path, "da_DK.UTF-8"); got != "en" {
		t.Fatalf("the reopened terminal did not store English: %q", got)
	}
}

func TestLocalConsoleF2EscapeSequences(t *testing.T) {
	for _, sequence := range []string{"[[B", "OQ", "[12~"} {
		data := []byte(sequence)
		key, err := decodeConsoleEscape(func(_ int) (byte, error) {
			if len(data) == 0 {
				return 0, nil
			}
			key := data[0]
			data = data[1:]
			return key, nil
		})
		if err != nil || key != consoleLanguage {
			t.Errorf("did not decode F2 for %q: key=%d err=%v", sequence, key, err)
		}
	}
}

func TestLocalConsoleShowsComputeEnrollment(t *testing.T) {
	screen := consoleScreen{language: "da", summary: map[string]string{
		"Role": "compute", "IP": "192.168.4.20", "MAC": "02:bb:00:00:04:20", "Join": "pending",
	}}
	for _, width := range []int{48, 80} {
		frame := screen.render(width, 25)
		for _, label := range []string{"Virtualiseringsvært", "192.168.4.20", "02:bb:00:00:04:20"} {
			if !strings.Contains(frame, label) {
				t.Errorf("the %d-column console is missing %q", width, label)
			}
		}
		if !strings.Contains(strings.ToLower(frame), "afventer") || strings.Contains(strings.ToLower(frame), "web") {
			t.Errorf("the %d-column compute console should show its pending registration", width)
		}
	}
	screen.language = "en"
	screen.summary["Join"] = "registered"
	screen.summary["IP"] = "Waiting for a management IPv4 address"
	frame := screen.render(80, 25)
	for _, label := range []string{"Virtualization host", "Waiting for IPv4 address", "REGISTERED"} {
		if !strings.Contains(frame, label) {
			t.Errorf("the enrolled compute console is missing %q", label)
		}
	}
}
