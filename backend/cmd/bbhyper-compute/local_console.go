package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const (
	consoleUp   = 0x80
	consoleDown = 0x81

	consoleNormal   = "\x1b[0;37;40m"
	consoleHeading  = "\x1b[1;36;40m"
	consoleBanner   = "\x1b[1;37;44m"
	consoleSelected = "\x1b[0;30;46m"
	consoleReady    = "\x1b[1;32;40m"
	consolePending  = "\x1b[1;33;40m"
	consoleDivider  = "\x1b[0;34;40m"
)

type consoleScreen struct {
	summary      map[string]string
	live         bool
	selected     int
	detailTitle  string
	detailLines  []string
	detailOffset int
	confirm      bool
}

func readConsoleSummary(ctx context.Context) map[string]string {
	output := consoleCommand(ctx, "/usr/lib/bbhyper/bbhyper-console")
	summary := map[string]string{"version": "BBHyper"}
	for _, line := range strings.Split(output, "\n") {
		if strings.HasSuffix(line, " Console") {
			summary["version"] = strings.TrimSuffix(line, " Console")
			continue
		}
		if key, value, ok := strings.Cut(line, " "); ok {
			summary[key] = strings.TrimSpace(value)
		}
	}
	return summary
}

func (s consoleScreen) actions() [4]string {
	last := "Local administrator login"
	if s.live {
		last = "Restart to installation menu"
	}
	return [4]string{"Management network", "System and services", "Check default gateway", last}
}

func (s *consoleScreen) handleKey(ctx context.Context, key byte, height int) bool {
	if s.detailTitle != "" {
		switch key {
		case '\x1b', '\r', '\n':
			s.detailTitle, s.confirm = "", false
		case consoleUp:
			s.detailOffset = max(0, s.detailOffset-1)
		case consoleDown:
			s.detailOffset = min(max(0, len(s.detailLines)-detailCapacity(height)), s.detailOffset+1)
		case 'y', 'Y':
			if s.confirm {
				err := exec.CommandContext(ctx, "systemctl", "reboot", "--no-block").Run()
				s.confirm = false
				if err != nil {
					s.show("Restart failed", err.Error())
				} else {
					s.show("Restart requested", "The host is restarting.")
				}
			}
		}
		return false
	}
	switch {
	case key == consoleUp:
		s.selected = (s.selected + 3) % 4
	case key == consoleDown:
		s.selected = (s.selected + 1) % 4
	case key >= '1' && key <= '4':
		s.selected = int(key - '1')
		s.open(ctx)
	case key == '\r' || key == '\n':
		s.open(ctx)
	case key == 'r' || key == 'R':
		return true
	}
	return false
}

func (s *consoleScreen) show(title, body string) {
	s.detailTitle = title
	s.detailLines = strings.Split(body, "\n")
	s.detailOffset = 0
}

func (s *consoleScreen) open(ctx context.Context) {
	title := s.actions()[s.selected]
	switch s.selected {
	case 0:
		addresses := consoleCommand(ctx, "ip", "-br", "-4", "addr", "show", "scope", "global")
		routes := consoleCommand(ctx, "ip", "-4", "route", "show", "default")
		dns := consoleCommand(ctx, "awk", "/^nameserver / {print $2}", "/etc/resolv.conf")
		s.show(title, "IPv4 interfaces\n"+consoleValue(addresses, "None")+
			"\n\nManagement MAC\n"+consoleValue(s.summary["MAC"], "Unavailable")+
			"\n\nDefault routes\n"+consoleValue(routes, "None")+
			"\n\nDNS resolvers\n"+consoleValue(dns, "None"))
	case 1:
		var lines strings.Builder
		for _, service := range []struct{ label, unit string }{
			{"Management API", "bbh-manager"},
			{"Web panel", "bbh-web"},
			{"Host agent", "bbh-agent"},
			{"State storage", "bbh-state"},
			{"Virtual switching", "openvswitch-switch"},
			{"OpenSSH", "ssh"},
		} {
			fmt.Fprintf(&lines, "%-20s %s\n", service.label,
				consoleValue(consoleCommand(ctx, "systemctl", "is-active", service.unit), "unknown"))
		}
		s.show(title, strings.TrimSuffix(lines.String(), "\n"))
	case 2:
		route := strings.Fields(consoleCommand(ctx, "ip", "-4", "route", "show", "default"))
		for index, word := range route {
			if word == "via" && index+1 < len(route) {
				result := consoleCommand(ctx, "ping", "-n", "-c", "1", "-W", "2", "--", route[index+1])
				s.show(title, consoleValue(result, "No reply from the default gateway."))
				return
			}
		}
		s.show(title, "The host has no IPv4 default gateway.")
	case 3:
		if s.live {
			s.show(title, "Restart the live system to choose Install BBHyper at boot.\n\nPress Y to restart or Esc to return.")
			s.confirm = true
			return
		}
		if err := exec.CommandContext(ctx, "systemctl", "start", "getty@tty2.service").Run(); err != nil {
			s.show(title, "Could not start the local login prompt.\n"+err.Error())
			return
		}
		if err := exec.CommandContext(ctx, "chvt", "2").Run(); err != nil {
			s.show(title, "Switch to VT 2 with Alt+F2.\nReturn here with Alt+F1.")
		}
	}
}

func consoleCommand(ctx context.Context, program string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	output, _ := exec.CommandContext(ctx, program, args...).Output()
	return strings.TrimSpace(string(output))
}

func consoleValue(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

type consoleFrame struct {
	strings.Builder
	width, height int
}

func (f *consoleFrame) line(row, column int, color, value string, fill bool) {
	length := f.width - column
	if length < 1 || column < 1 || row < 1 || row > f.height {
		return
	}
	value = strings.Map(func(r rune) rune {
		if r >= ' ' && r <= '~' {
			return r
		}
		return ' '
	}, value)
	if len(value) > length {
		value = value[:length]
	}
	fmt.Fprintf(f, "\x1b[%d;%dH%s%s", row, column, color, value)
	if fill {
		f.WriteString(strings.Repeat(" ", length-len(value)))
	}
}

func detailCapacity(height int) int { return max(1, height-7) }

func (s consoleScreen) render(width, height int) string {
	f := consoleFrame{width: width, height: height}
	f.WriteString(consoleNormal + "\x1b[H\x1b[2J")
	title, version := "   BBHyper", strings.TrimPrefix(s.summary["version"], "BBHyper ")
	if version == "BBHyper" {
		version = ""
	}
	f.line(1, 1, consoleBanner, title, true)
	if version != "" && width >= 40 {
		version = version[:min(len(version), width/3)]
		f.line(1, width-len(version)-3, consoleBanner, version, false)
	}
	f.line(2, 1, consoleBanner, "   LOCAL CONSOLE", true)
	if host := s.summary["Host"]; host != "" && width >= 40 {
		host = host[:min(len(host), width/3)]
		f.line(2, width-len(host)-3, consoleBanner, host, false)
	}

	if s.detailTitle != "" {
		f.line(4, 4, consoleHeading, s.detailTitle, false)
		start := min(s.detailOffset, max(0, len(s.detailLines)-detailCapacity(height)))
		for row, line := range s.detailLines[start:min(len(s.detailLines), start+detailCapacity(height))] {
			f.line(row+6, 4, consoleNormal, line, false)
		}
		footer := "  Up/Down  Scroll     Esc  Back"
		if s.confirm {
			footer = "  Y  Restart     Esc  Cancel"
		}
		f.line(height-1, 1, consoleBanner, footer, true)
		return f.String()
	}

	f.line(4, 4, consoleHeading, "MANAGEMENT ACCESS", false)
	web, address := s.summary["Web"], s.summary["IP"]
	status, statusColor := "NETWORK PENDING", consolePending
	switch {
	case s.live:
		f.line(5, 4, consolePending, "Running from boot media", false)
		status = "LIVE MEDIA"
	case strings.HasPrefix(web, "https://"):
		f.line(5, 4, consoleReady, web, false)
		f.line(6, 4, consoleNormal, "IPv4  "+address, false)
		status, statusColor = "WEB ONLINE", consoleReady
	case address != "" && !strings.HasPrefix(address, "Waiting"):
		f.line(5, 4, consolePending, "Web panel is starting or unavailable", false)
		f.line(6, 4, consoleNormal, "IPv4  "+strings.TrimSuffix(address, " (web interface pending)"), false)
		status = "WEB PENDING"
	default:
		f.line(5, 4, consolePending, "Waiting for a management IPv4 address", false)
	}
	if width >= 55 {
		f.line(4, width-len(status)-3, statusColor, status, false)
	}
	if mac := s.summary["MAC"]; mac != "" {
		f.line(7, 4, consoleNormal, "MAC   "+mac, false)
	} else if width >= 30 {
		f.line(7, 4, consoleDivider, strings.Repeat("-", width-8), false)
	}

	actionsRow := 8
	if height >= 22 && width >= 64 {
		secondColumn := width/2 + 2
		f.line(8, 4, consoleHeading, "HOST RESOURCES", false)
		f.line(8, secondColumn, consoleHeading, "VIRTUALIZATION", false)
		f.line(9, 4, consoleNormal, "CPU   "+consoleValue(s.summary["CPU"], "Unavailable"), false)
		f.line(10, 4, consoleNormal, "RAM   "+consoleValue(s.summary["RAM"], "Unavailable"), false)
		f.line(11, 4, consoleNormal, "Disk  "+consoleValue(s.summary["Disk"], "Unavailable"), false)
		f.line(9, secondColumn, consoleNormal, "KVM   "+consoleValue(s.summary["KVM"], "Unavailable"), false)
		f.line(10, secondColumn, consoleNormal, "VMs   "+consoleValue(s.summary["VMs"], "Unavailable"), false)
		f.line(12, 4, consoleDivider, strings.Repeat("-", width-8), false)
		actionsRow = 13
	}
	f.line(actionsRow, 4, consoleHeading, "HOST ACTIONS", false)
	for index, action := range s.actions() {
		marker, color := " ", consoleNormal
		if index == s.selected {
			marker, color = ">", consoleSelected
		}
		f.line(actionsRow+index+1, 4, color, fmt.Sprintf(" %s  %d   %s", marker, index+1, action), index == s.selected)
	}
	if height >= 23 {
		hints := [4]string{
			"View interfaces, default routes and DNS.",
			"Check management, switching and SSH services.",
			"Run an IPv4 connectivity check.",
			"Open the login prompt on VT 2. Return with Alt+F1.",
		}
		if s.live {
			hints[3] = "Restart to access the disk installation guide."
		}
		f.line(actionsRow+6, 4, consoleNormal, hints[s.selected], false)
	}
	footer := "  Up/Down Move   Enter Open   1-4 Select   R Refresh"
	if width < 57 {
		footer = "  Enter Open   1-4 Select   R Refresh"
	}
	f.line(height-1, 1, consoleBanner, footer, true)
	return f.String()
}
