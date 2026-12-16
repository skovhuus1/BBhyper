package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Optional vendor utility. Only run a fixed, root-controlled executable and
// a read-only query. Never derive paths or arguments from controller output.
func (h *HostHardware) readControllers(parent context.Context) {
	for _, path := range []string{"/opt/MegaRAID/storcli/storcli64", "/usr/sbin/storcli64"} {
		if !trustedRAIDTool(path) {
			continue
		}
		ctx, cancel := context.WithTimeout(parent, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, path, "/call", "show", "all", "J")
		cmd.Env = []string{"LANG=C", "PATH=/usr/sbin:/usr/bin"}
		cmd.WaitDelay = time.Second
		pipe, err := cmd.StdoutPipe()
		if err != nil || cmd.Start() != nil {
			return
		}
		const limit = 4 << 20
		body, err := io.ReadAll(io.LimitReader(pipe, limit+1))
		if err != nil || len(body) > limit {
			cancel()
			_ = cmd.Wait()
			return
		}
		if cmd.Wait() == nil {
			h.parseControllers(body)
		}
		return
	}
}

func trustedRAIDTool(path string) bool {
	for p := path; p != "/"; p = filepath.Dir(p) {
		st, err := os.Lstat(p)
		if err != nil || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != 0 {
			return false
		}
		if p == path {
			if !st.Mode().IsRegular() || st.Mode().Perm()&0100 == 0 {
				return false
			}
		} else if !st.IsDir() {
			return false
		}
	}
	return true
}

var raidSlot = regexp.MustCompile("^[0-9]{0,5}:[0-9]{1,5}$")
var raidVolume = regexp.MustCompile("^[0-9]{1,5}/[0-9]{1,5}$")

func (h *HostHardware) parseControllers(body []byte) {
	var report struct {
		Controllers []struct {
			Status struct {
				Controller *int
				Status     string
			} `json:"Command Status"`
			Data struct {
				Volumes []struct {
					Position    string `json:"DG/VD"`
					Type, State string
				} `json:"VD LIST"`
				Disks []struct {
					Slot  string `json:"EID:Slt"`
					DG    json.RawMessage
					State string
				} `json:"PD LIST"`
			} `json:"Response Data"`
		}
	}
	if json.Unmarshal(body, &report) != nil {
		return
	}
	seen := map[string]bool{}
	var readings []RAIDReading
	for _, c := range report.Controllers {
		if c.Status.Status != "Success" || c.Status.Controller == nil || *c.Status.Controller < 0 || *c.Status.Controller > 65535 {
			continue
		}
		for _, v := range c.Data.Volumes {
			if len(h.RAID)+len(readings) >= maxHardwareReadings {
				break
			}
			if !raidVolume.MatchString(v.Position) || !validLabel(v.Type, 64) {
				continue
			}
			group, volume, _ := strings.Cut(v.Position, "/")
			name := fmt.Sprintf("C%d/DG%s/VD%s", *c.Status.Controller, group, volume)
			if seen[name] {
				return
			}
			seen[name] = true
			a := RAIDReading{Name: name, Level: v.Type, Members: map[string]bool{}}
			switch strings.ToLower(v.State) {
			case "optl":
				a.State = "optimal"
			case "dgrd", "pdgd":
				a.State = "degraded"
			case "ofln", "offln":
				a.State = "offline"
			default:
				continue
			}
			for _, pd := range c.Data.Disks {
				if len(a.Members) >= maxHardwareReadings {
					break
				}
				if !raidSlot.MatchString(pd.Slot) || strings.Trim(string(pd.DG), `"`) != group {
					continue
				}
				if _, exists := a.Members[pd.Slot]; exists {
					return
				}
				switch strings.ToLower(pd.State) {
				case "onln":
					a.Members[pd.Slot] = false
				case "ofln", "offln", "failed", "ubad", "msng":
					a.Members[pd.Slot] = true
				}
			}
			readings = append(readings, a)
		}
	}
	h.RAID = append(h.RAID, readings...)
}
