package agent

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func TestSSHDisableVerifiesResultWithoutStoppingInactiveSocket(t *testing.T) {
	activeService := sshUnit{name: "ssh.service", load: "loaded", active: "active", files: "enabled"}
	inactiveSocket := sshUnit{name: "ssh.socket", load: "loaded", active: "inactive", files: "disabled"}
	before := sshUnits{service: activeService, socket: inactiveSocket}
	enabled := false
	command := SSHAccessCommand{Enabled: &enabled, Revision: before.state().Revision}
	var requested bool
	systemctl := func(_ context.Context, args ...string) ([]byte, error) {
		if args[0] == "disable" {
			if !slices.Equal(args, []string{"disable", "--now", "ssh.service"}) {
				t.Fatalf("unexpected systemctl arguments %q", args)
			}
			requested = true
			return nil, errors.New("the change completed but the command returned a warning")
		}
		if args[len(args)-1] == "ssh.service" && !requested {
			return []byte("LoadState=loaded\nActiveState=active\nUnitFileState=enabled\n"), nil
		}
		return []byte("LoadState=loaded\nActiveState=inactive\nUnitFileState=disabled\n"), nil
	}
	state, err := sshAccess(t.Context(), command, systemctl)
	if !requested || err != nil || state.Running || state.OnBoot || state.Revision == command.Revision {
		t.Fatalf("disable requested %t, state %+v, error %v", requested, state, err)
	}
}
