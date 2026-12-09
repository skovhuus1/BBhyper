package inventory

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"virtualization-platform/backend/auth"
	"virtualization-platform/backend/secrets"
	"virtualization-platform/network-engine"
)

func TestPortMirrorPreviewBindsActorHostAndPorts(t *testing.T) {
	vault, err := secrets.New(bytes.Repeat([]byte{23}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := Service{vault: vault}
	actor := auth.User{ID: "operator", OrganizationID: "org"}
	host := "target-host"
	plan := network.PortMirrorPlan{
		PortMirror: network.PortMirror{
			ID:           "b0ce201d-2f75-4af0-8565-88a182b26211",
			SourceVM:     "b0ce201d-2f75-4af0-8565-88a182b26212",
			AnalyzerVM:   "b0ce201d-2f75-4af0-8565-88a182b26213",
			AnalyzerSlot: 2,
		},
		SourcePort:   "b0ce201d-2f75-4af0-8565-88a182b26214",
		AnalyzerPort: "b0ce201d-2f75-4af0-8565-88a182b26215",
		SourceVLAN:   301,
		AnalyzerVLAN: 302,
	}
	approval := func(expires time.Time) PortMirrorPreview {
		t.Helper()
		data, err := json.Marshal(portMirrorApproval{Plan: plan, ExpiresAt: expires.Unix()})
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := vault.Seal(portMirrorScope(actor, host, plan.ID), data)
		if err != nil {
			t.Fatal(err)
		}
		return PortMirrorPreview{PortMirrorPlan: plan, Token: base64.RawURLEncoding.EncodeToString(sealed)}
	}
	approved := approval(time.Now().Add(time.Minute))
	if !s.validPortMirrorPreview(actor, host, approved) {
		t.Fatal("the current preview was rejected")
	}
	changed := approved
	changed.AnalyzerSlot = 3
	expired := approval(time.Now().Add(-time.Minute))
	for _, wrong := range []struct {
		name    string
		actor   auth.User
		host    string
		preview PortMirrorPreview
	}{
		{"another actor", auth.User{ID: "other", OrganizationID: actor.OrganizationID}, host, approved},
		{"another organization", auth.User{ID: actor.ID, OrganizationID: "other-org"}, host, approved},
		{"another host", actor, "other-host", approved},
		{"another adapter", actor, host, changed},
		{"expired", actor, host, expired},
	} {
		t.Run(wrong.name, func(t *testing.T) {
			if s.validPortMirrorPreview(wrong.actor, wrong.host, wrong.preview) {
				t.Fatal("a mismatched or expired preview was accepted")
			}
		})
	}
}
