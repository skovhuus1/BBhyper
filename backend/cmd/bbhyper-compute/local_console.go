package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	consoleUp       = 0x80
	consoleDown     = 0x81
	consoleLanguage = 0x82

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
	language     string
	languagePath string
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
	last := s.text("Lokalt administratorlogin", "Local administrator login")
	if s.live {
		last = s.text("Genstart til installationsmenu", "Restart to installation menu")
	}
	return [4]string{
		s.text("Management-netværk", "Management network"),
		s.text("System og tjenester", "System and services"),
		s.text("Test standardgateway", "Check default gateway"),
		last,
	}
}

func (s *consoleScreen) handleKey(ctx context.Context, key byte, height int) bool {
	if key == consoleLanguage || key == 'l' || key == 'L' {
		s.changeLanguage()
		return false
	}
	if s.detailTitle != "" {
		switch key {
		case '\x1b', '\r', '\n':
			s.detailTitle, s.confirm = "", false
		case consoleUp:
			s.detailOffset = max(0, s.detailOffset-1)
		case consoleDown:
			s.detailOffset = min(max(0, len(s.detailLines)-detailCapacity(height)), s.detailOffset+1)
		case 'y', 'Y', 'j', 'J':
			if s.confirm && (key == 'y' || key == 'Y' || s.language == "da") {
				err := exec.CommandContext(ctx, "systemctl", "reboot", "--no-block").Run()
				s.confirm = false
				if err != nil {
					s.show(s.text("Genstart mislykkedes", "Restart failed"), err.Error())
				} else {
					s.show(s.text("Genstart anmodet", "Restart requested"),
						s.text("Værten genstarter.", "The host is restarting."))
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

func decodeConsoleEscape(read func(int) (byte, error)) (byte, error) {
	const escapeTimeout = 35
	prefix, err := read(escapeTimeout)
	if err != nil || (prefix != '[' && prefix != 'O') {
		return '\x1b', err
	}
	code, err := read(escapeTimeout)
	if err != nil {
		return 0, err
	}
	switch {
	case code == 'A':
		return consoleUp, nil
	case code == 'B':
		return consoleDown, nil
	case prefix == 'O' && code == 'Q':
		return consoleLanguage, nil
	case prefix == '[' && code == '[':
		code, err := read(escapeTimeout)
		if code == 'B' {
			return consoleLanguage, err
		}
		return 0, err
	case prefix == '[' && code == '1':
		digit, err := read(escapeTimeout)
		if err != nil || digit != '2' {
			return 0, err
		}
		end, err := read(escapeTimeout)
		if end == '~' {
			return consoleLanguage, err
		}
		return 0, err
	default:
		return 0, nil
	}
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
		none := s.text("Ingen", "None")
		s.show(title, s.text("IPv4-netkort\n", "IPv4 interfaces\n")+consoleValue(addresses, none)+
			s.text("\n\nManagement-MAC\n", "\n\nManagement MAC\n")+consoleValue(s.summary["MAC"], s.text("Utilgængelig", "Unavailable"))+
			s.text("\n\nStandardruter\n", "\n\nDefault routes\n")+consoleValue(routes, none)+
			s.text("\n\nDNS-servere\n", "\n\nDNS resolvers\n")+consoleValue(dns, none))
	case 1:
		var lines strings.Builder
		states := map[string]string{
			"active": "aktiv", "inactive": "stoppet", "failed": "fejl",
			"activating": "starter", "deactivating": "stopper", "unknown": "ukendt",
		}
		for _, service := range []struct{ danish, english, unit string }{
			{"Management-API", "Management API", "bbh-manager"},
			{"Webpanel", "Web panel", "bbh-web"},
			{"Værtsagent", "Host agent", "bbh-agent"},
			{"Systemlager", "State storage", "bbh-state"},
			{"Virtuelt netværk", "Virtual switching", "openvswitch-switch"},
			{"OpenSSH", "OpenSSH", "ssh"},
			{"Backupmodtager", "Backup receiver", "bbh-backup-node"},
		} {
			role := s.summary["Role"]
			if (service.unit == "bbh-backup-node" && role != "backup") ||
				((role == "compute" || role == "backup") && (service.unit == "bbh-manager" || service.unit == "bbh-web" || service.unit == "bbh-state")) {
				continue
			}
			state := consoleValue(consoleCommand(ctx, "systemctl", "is-active", service.unit), "unknown")
			if s.language == "da" {
				state = consoleValue(states[state], state)
			}
			fmt.Fprintf(&lines, "%-20s %s\n", s.text(service.danish, service.english), state)
		}
		s.show(title, strings.TrimSuffix(lines.String(), "\n"))
	case 2:
		route := strings.Fields(consoleCommand(ctx, "ip", "-4", "route", "show", "default"))
		for index, word := range route {
			if word == "via" && index+1 < len(route) {
				result := consoleCommand(ctx, "ping", "-n", "-c", "1", "-W", "2", "--", route[index+1])
				s.show(title, consoleValue(result, s.text("Standardgatewayen svarede ikke.", "No reply from the default gateway.")))
				return
			}
		}
		s.show(title, s.text("Værten har ingen IPv4-standardgateway.", "The host has no IPv4 default gateway."))
	case 3:
		if s.live {
			s.show(title, s.text("Genstart mediet for at vælge Install BBHyper ved opstart.\n\nTryk J for at genstarte eller Esc for at gå tilbage.",
				"Restart the live system to choose Install BBHyper at boot.\n\nPress Y to restart or Esc to return."))
			s.confirm = true
			return
		}
		if err := exec.CommandContext(ctx, "systemctl", "start", "getty@tty2.service").Run(); err != nil {
			s.show(title, s.text("Kunne ikke åbne den lokale loginprompt.\n", "Could not start the local login prompt.\n")+err.Error())
			return
		}
		if err := exec.CommandContext(ctx, "chvt", "2").Run(); err != nil {
			s.show(title, s.text("Skift til terminal 2 med Alt+F2.\nVend tilbage med Alt+F1.",
				"Switch to VT 2 with Alt+F2.\nReturn here with Alt+F1."))
		}
	}
}

func consoleCommand(ctx context.Context, program string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, program, args...)
	command.Env = append(os.Environ(), "LC_ALL=C")
	output, _ := command.Output()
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
	cells := []rune(strings.Map(func(r rune) rune {
		if r >= ' ' && r <= '~' || strings.ContainsRune("ÆØÅæøåÉé", r) {
			return r
		}
		return ' '
	}, value))
	if len(cells) > length {
		cells = cells[:length]
	}
	fmt.Fprintf(f, "\x1b[%d;%dH%s%s", row, column, color, string(cells))
	if fill {
		f.WriteString(strings.Repeat(" ", length-len(cells)))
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
	f.line(2, 1, consoleBanner, s.text("   LOKAL VÆRTSKONSOL", "   LOCAL CONSOLE"), true)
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
		footer := s.text("  Op/Ned Rul   Esc Tilbage   F2 DA/EN", "  Up/Down Scroll   Esc Back   F2 DA/EN")
		if s.confirm {
			footer = s.text("  J Genstart   Esc Annullér", "  Y Restart   Esc Cancel")
		}
		f.line(height-1, 1, consoleBanner, footer, true)
		return f.String()
	}

	f.line(4, 4, consoleHeading, s.text("MANAGEMENT-ADGANG", "MANAGEMENT ACCESS"), false)
	web, address := s.summary["Web"], s.summary["IP"]
	status, statusColor := s.text("AFVENTER NETVÆRK", "NETWORK PENDING"), consolePending
	switch {
	case s.live:
		f.line(5, 4, consolePending, s.text("Kører fra opstartsmedie", "Running from boot media"), false)
		status = s.text("OPSTARTSMEDIE", "LIVE MEDIA")
	case s.summary["Role"] == "compute" || s.summary["Role"] == "backup":
		if address == "" || strings.HasPrefix(address, "Waiting") {
			address = s.text("Afventer IP-adresse", "Waiting for IPv4 address")
		}
		f.line(6, 4, consoleNormal, "IPv4  "+address, false)
		status = s.text("AFVENTER REGISTRERING", "AWAITING ENROLLMENT")
		if s.summary["Join"] == "registered" {
			status, statusColor = s.text("REGISTRERET", "REGISTERED"), consoleReady
		}
		role := s.text("Virtualiseringsvært", "Virtualization host")
		if s.summary["Role"] == "backup" {
			role = s.text("Backupvært", "Backup host")
		}
		if width < 55 {
			if s.summary["Join"] == "registered" {
				role += s.text(" / Registreret", " / Registered")
			} else {
				role += s.text(" / Afventer", " / Pending")
			}
		}
		f.line(5, 4, consoleHeading, role, false)
	case strings.HasPrefix(web, "https://"):
		f.line(5, 4, consoleReady, web, false)
		f.line(6, 4, consoleNormal, "IPv4  "+address, false)
		status, statusColor = s.text("WEB KLAR", "WEB ONLINE"), consoleReady
	case address != "" && !strings.HasPrefix(address, "Waiting"):
		f.line(5, 4, consolePending, s.text("Webpanelet starter eller er utilgængeligt", "Web panel is starting or unavailable"), false)
		f.line(6, 4, consoleNormal, "IPv4  "+strings.TrimSuffix(address, " (web interface pending)"), false)
		status = s.text("AFVENTER WEB", "WEB PENDING")
	default:
		f.line(5, 4, consolePending, s.text("Afventer IP-adresse til management", "Waiting for a management IPv4 address"), false)
	}
	if width >= 55 {
		f.line(4, width-utf8.RuneCountInString(status)-3, statusColor, status, false)
	}
	if mac := s.summary["MAC"]; mac != "" {
		f.line(7, 4, consoleNormal, "MAC   "+mac, false)
	} else if width >= 30 {
		f.line(7, 4, consoleDivider, strings.Repeat("-", width-8), false)
	}

	actionsRow := 8
	if height >= 22 && width >= 64 {
		secondColumn := width/2 + 2
		f.line(8, 4, consoleHeading, s.text("VÆRTSRESSOURCER", "HOST RESOURCES"), false)
		unavailable := s.text("Utilgængelig", "Unavailable")
		cpu := strings.ReplaceAll(s.summary["CPU"], " logical CPUs", s.text(" logiske kerner", " logical CPUs"))
		disk := strings.ReplaceAll(s.summary["Disk"], " free / ", s.text(" fri / ", " free / "))
		kvm := strings.NewReplacer(
			"Device available", s.text("Enhed til stede", "Device available"),
			"Device unavailable", s.text("Ingen enhed", "Device unavailable"),
		).Replace(s.summary["KVM"])
		vms := strings.ReplaceAll(s.summary["VMs"], " running", s.text(" kører", " running"))
		f.line(9, 4, consoleNormal, "CPU   "+consoleValue(cpu, unavailable), false)
		f.line(10, 4, consoleNormal, "RAM   "+consoleValue(s.summary["RAM"], unavailable), false)
		f.line(11, 4, consoleNormal, "Disk  "+consoleValue(disk, unavailable), false)
		if s.summary["Role"] == "backup" {
			f.line(8, secondColumn, consoleHeading, "BACKUP", false)
			state := s.summary["Backup"]
			switch state {
			case "active":
				state = s.text("Aktiv", "Active")
			case "inactive":
				state = s.text("Stoppet", "Stopped")
			case "failed":
				state = s.text("Fejl", "Failed")
			}
			f.line(9, secondColumn, consoleNormal, s.text("Modtager", "Receiver")+" "+consoleValue(state, unavailable), false)
		} else {
			f.line(8, secondColumn, consoleHeading, s.text("VIRTUALISERING", "VIRTUALIZATION"), false)
			f.line(9, secondColumn, consoleNormal, "KVM   "+consoleValue(kvm, unavailable), false)
			f.line(10, secondColumn, consoleNormal, "VM    "+consoleValue(vms, unavailable), false)
		}
		f.line(12, 4, consoleDivider, strings.Repeat("-", width-8), false)
		actionsRow = 13
	}
	f.line(actionsRow, 4, consoleHeading, s.text("VÆRTSHANDLINGER", "HOST ACTIONS"), false)
	for index, action := range s.actions() {
		marker, color := " ", consoleNormal
		if index == s.selected {
			marker, color = ">", consoleSelected
		}
		f.line(actionsRow+index+1, 4, color, fmt.Sprintf(" %s  %d   %s", marker, index+1, action), index == s.selected)
	}
	if height >= 23 {
		hints := [4]string{
			s.text("Se netkort, standardruter og DNS.", "View interfaces, default routes and DNS."),
			s.text("Kontrollér management, switching og SSH.", "Check management, switching and SSH services."),
			s.text("Afprøv IPv4-forbindelsen.", "Run an IPv4 connectivity check."),
			s.text("Åbn login på terminal 2. Vend tilbage med Alt+F1.", "Open the login prompt on VT 2. Return with Alt+F1."),
		}
		if s.live {
			hints[3] = s.text("Genstart for at åbne installationsguiden.", "Restart to access the disk installation guide.")
		}
		f.line(actionsRow+6, 4, consoleNormal, hints[s.selected], false)
	}
	footer := s.text("  Op/Ned Flyt   Enter Åbn   1-4 Vælg   F2 DA/EN   R Opdatér",
		"  Up/Down Move   Enter Open   1-4 Select   F2 DA/EN   R Refresh")
	if width < 68 {
		footer = s.text("  Enter Åbn   1-4 Vælg   F2 DA/EN   R Opdatér", "  Enter Open   1-4 Select   F2 DA/EN   R Refresh")
	}
	f.line(height-1, 1, consoleBanner, footer, true)
	return f.String()
}
