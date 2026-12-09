package network

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	mirrorOwner = "external_ids:bbhyper-mirror"
	mirrorPlan  = "external_ids:bbhyper-mirror-plan"
)

type switchMirror struct {
	id, owner, source, destination, output, vlan string
	selectsAll                                   bool
}

func PreviewPortMirror(ctx context.Context, request PortMirror) (PortMirrorPlan, error) {
	var plan PortMirrorPlan
	err := withLock(ctx, ovsLockPath(), func() error {
		var err error
		plan, _, err = inspectPortMirror(ctx, request)
		return err
	})
	return plan, err
}

func ApplyPortMirror(ctx context.Context, approved PortMirrorPlan) error {
	if !approved.Valid() {
		return ErrInvalidPortMirror
	}
	return withLock(ctx, ovsLockPath(), func() error {
		plan, active, err := inspectPortMirror(ctx, approved.PortMirror)
		if err != nil {
			return err
		}
		if plan != approved {
			return ErrPortMirrorChanged
		}
		if active {
			return waitForMirrorForwarding(ctx)
		}
		body, err := json.Marshal(plan)
		if err != nil {
			return err
		}
		_, err = ovs(ctx,
			"--", "--id=@mirror", "create", "Mirror", "name=bbh-mirror-"+plan.ID, mirrorOwner+"="+plan.ID,
			mirrorPlan+"="+strconv.Quote(string(body)),
			"select_all=false", "select_src_port="+plan.SourcePort, "select_dst_port="+plan.SourcePort,
			"select_vlan="+strconv.Itoa(int(plan.SourceVLAN)), "output_port="+plan.AnalyzerPort,
			"--", "add", "Bridge", Switch, "mirrors", "@mirror")
		if err != nil {
			return err
		}
		return waitForMirrorForwarding(ctx)
	})
}

func StopPortMirror(ctx context.Context, id string) error {
	if !vmID.MatchString(id) {
		return errors.New("invalid mirror identifier")
	}
	return withLock(ctx, ovsLockPath(), func() error {
		if exists, err := switchExists(ctx); err != nil || !exists {
			return err
		}
		if err := checkSwitch(ctx); err != nil {
			return err
		}
		mirrors, err := guestSwitchMirrors(ctx)
		if err != nil {
			return err
		}
		if err := recordMirrorStop(id); err != nil {
			return err
		}
		for _, mirror := range mirrors {
			if mirror.owner == id {
				if _, err := ovs(ctx, "remove", "Bridge", Switch, "mirrors", mirror.id); err != nil {
					return err
				}
				break
			}
		}
		return discardMirrorForwardingCache(ctx)
	})
}

func waitForMirrorForwarding(ctx context.Context) error {
	// The first wait can finish a cycle that began before the OVSDB transaction.
	// Wait one full cycle after it before confirming the forwarding change.
	for range 2 {
		if _, err := run(ctx, "/usr/bin/ovs-appctl", "--timeout=3", "-t", "ovs-vswitchd", "revalidator/wait"); err != nil {
			return err
		}
	}
	return nil
}

func discardMirrorForwardingCache(ctx context.Context) error {
	// Open vSwitch 3.5 can keep mirroring cached flows after the Mirror row
	// is removed. Revalidation alone does not invalidate those entries.
	_, err := run(ctx, "/usr/bin/ovs-appctl", "--timeout=3", "-t", "ovs-vswitchd", "revalidator/purge")
	return err
}

func inspectPortMirror(ctx context.Context, request PortMirror) (plan PortMirrorPlan, active bool, err error) {
	if !request.Valid() {
		return plan, false, ErrInvalidPortMirror
	}
	if _, err := os.Stat(mirrorStopPath(request.ID)); err == nil {
		return plan, false, ErrPortMirrorStopped
	} else if !errors.Is(err, os.ErrNotExist) {
		return plan, false, err
	}
	if err := checkSwitch(ctx); err != nil {
		return plan, false, err
	}
	source, vlan, err := mirrorVMPort(ctx, VMPortID(request.SourceVM, request.SourceSlot))
	if err != nil {
		return plan, false, err
	}
	analyzer, analyzerVLAN, err := mirrorVMPort(ctx, VMPortID(request.AnalyzerVM, request.AnalyzerSlot))
	if err != nil {
		return plan, false, err
	}
	if source == analyzer {
		return plan, false, ErrInvalidPortMirror
	}
	plan = PortMirrorPlan{PortMirror: request, SourcePort: source, AnalyzerPort: analyzer,
		SourceVLAN: vlan, AnalyzerVLAN: analyzerVLAN}
	mirrors, err := guestSwitchMirrors(ctx)
	if err != nil {
		return PortMirrorPlan{}, false, err
	}
	for _, mirror := range mirrors {
		if mirror.owner == request.ID {
			if active || mirror.selectsAll || mirror.source != source || mirror.destination != source ||
				mirror.output != analyzer || mirror.vlan != strconv.Itoa(int(vlan)) {
				return PortMirrorPlan{}, false, ErrPortMirrorConflict
			}
			active = true
			continue
		}
		if mirror.selectsAll || mirror.output == source || mirror.output == analyzer ||
			mirrorUsesPort(mirror.source, analyzer) || mirrorUsesPort(mirror.destination, analyzer) {
			return PortMirrorPlan{}, false, ErrPortMirrorConflict
		}
	}
	return plan, active, nil
}

func ListPortMirrors(ctx context.Context) ([]PortMirrorPlan, error) {
	plans := make([]PortMirrorPlan, 0)
	err := withLock(ctx, ovsLockPath(), func() error {
		if exists, err := switchExists(ctx); err != nil || !exists {
			return err
		}
		if err := checkSwitch(ctx); err != nil {
			return err
		}
		mirrors, err := guestSwitchMirrors(ctx)
		if err != nil {
			return err
		}
		for _, mirror := range mirrors {
			if !vmID.MatchString(mirror.owner) {
				continue
			}
			value, err := ovs(ctx, "get", "Mirror", mirror.id, mirrorPlan)
			if err != nil {
				return err
			}
			body, err := strconv.Unquote(value)
			var plan PortMirrorPlan
			if err != nil || json.Unmarshal([]byte(body), &plan) != nil || !plan.Valid() ||
				plan.ID != mirror.owner || plan.SourcePort != mirror.source ||
				plan.SourcePort != mirror.destination || plan.AnalyzerPort != mirror.output ||
				mirror.selectsAll || mirror.vlan != strconv.Itoa(int(plan.SourceVLAN)) {
				return errors.New("invalid BBHyper mirror session in Open vSwitch")
			}
			plans = append(plans, plan)
		}
		return nil
	})
	return plans, err
}

func mirrorStopPath(id string) string { return filepath.Join(GroupsDir, ".mirror-stops", id) }

func recordMirrorStop(id string) error {
	path := mirrorStopPath(id)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func mirrorVMPort(ctx context.Context, id string) (string, uint16, error) {
	tap := TapName(id)
	alias, err := os.ReadFile(filepath.Join("/sys/class/net", tap, "ifalias"))
	if err != nil || strings.TrimSpace(string(alias)) != "bbhyper:"+id {
		return "", 0, ErrPortMirrorPortUnavailable
	}
	bridge, err := ovs(ctx, "port-to-br", tap)
	if err != nil {
		return "", 0, err
	}
	info, err := ovs(ctx, "get", "Port", tap, portKey, "vlan_mode", "tag", "_uuid",
		"--", "get", "Interface", tap, "ofport")
	if err != nil {
		return "", 0, err
	}
	fields := ovsValues(info)
	if bridge != Switch || len(fields) != 5 || fields[0] != id || fields[1] != "access" || !vmID.MatchString(fields[3]) {
		return "", 0, ErrPortMirrorPortUnavailable
	}
	vlan, vlanErr := strconv.ParseUint(fields[2], 10, 16)
	ofport, portErr := strconv.Atoi(fields[4])
	if vlanErr != nil || vlan < 1 || vlan > MaxVLAN || portErr != nil || ofport < 1 {
		return "", 0, ErrPortMirrorPortUnavailable
	}
	return fields[3], uint16(vlan), nil
}

func guestSwitchMirrors(ctx context.Context) ([]switchMirror, error) {
	value, err := ovs(ctx, "get", "Bridge", Switch, "mirrors")
	if err != nil {
		return nil, err
	}
	ids := mirrorRefs(value)
	if len(ids) == 0 {
		return nil, nil
	}
	for _, id := range ids {
		if !vmID.MatchString(id) {
			return nil, errors.New("invalid Open vSwitch mirror reference")
		}
	}
	args := []string{"--format=csv", "--no-headings",
		"--columns=_uuid,select_src_port,select_dst_port,output_port,select_vlan,select_all", "list", "Mirror"}
	rows, err := ovs(ctx, append(args, ids...)...)
	if err != nil {
		return nil, err
	}
	reader := csv.NewReader(strings.NewReader(rows))
	reader.FieldsPerRecord = 6
	values, err := reader.ReadAll()
	if err != nil || len(values) != len(ids) {
		return nil, errors.New("invalid Open vSwitch mirror state")
	}
	mirrors := make([]switchMirror, 0, len(values))
	for _, row := range values {
		if !vmID.MatchString(row[0]) {
			return nil, errors.New("invalid Open vSwitch mirror entry")
		}
		owner, err := ovs(ctx, "--if-exists", "get", "Mirror", row[0], mirrorOwner)
		if err != nil {
			return nil, err
		}
		mirrors = append(mirrors, switchMirror{
			id: row[0], owner: strings.Trim(owner, `"`), source: mirrorRefList(row[1]),
			destination: mirrorRefList(row[2]), output: mirrorRefList(row[3]),
			vlan: mirrorRefList(row[4]), selectsAll: row[5] == "true",
		})
	}
	return mirrors, nil
}

func mirrorRefs(value string) []string {
	return strings.Fields(strings.NewReplacer("[", "", "]", "", ",", " ").Replace(value))
}

func mirrorRefList(value string) string { return strings.Join(mirrorRefs(value), " ") }

func mirrorUsesPort(value, port string) bool {
	for ref := range strings.FieldsSeq(value) {
		if ref == port {
			return true
		}
	}
	return false
}

// Removing either adapter ends its mirrors before the VLAN is used again.
func guestPortMirrorRemovalCommands(ctx context.Context, port string) ([]string, error) {
	mirrors, err := guestSwitchMirrors(ctx)
	if err != nil {
		return nil, err
	}
	var commands []string
	for _, mirror := range mirrors {
		if vmID.MatchString(mirror.owner) && (mirror.output == port ||
			mirrorUsesPort(mirror.source, port) || mirrorUsesPort(mirror.destination, port)) {
			commands = append(commands, "--", "remove", "Bridge", Switch, "mirrors", mirror.id)
		}
	}
	return commands, nil
}
