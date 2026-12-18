package updatecenter

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestInternalSource(t *testing.T) {
	t.Setenv("BBHYPER_UPDATE_REPOSITORY", "Hidden/Project")
	t.Setenv("BBHYPER_UPDATE_VERSION_FILE", t.TempDir()+"/missing")
	s := Load()
	data, err := json.Marshal(s.Status())
	if err != nil || !strings.Contains(string(data), `"source":"BBHyper"`) || strings.Contains(string(data), "Hidden") || strings.Contains(string(data), "repository") {
		t.Fatalf("public status %s %v", data, err)
	}
	if notes := publicNotes("Fix VM\nhttps://github.com/hidden/project\nHidden%2FProject\nMore fixes", s.repository); notes != "Fix VM\nMore fixes" {
		t.Fatal(notes)
	}
}

func TestDistributionSettings(t *testing.T) {
	t.Setenv("BBHYPER_UPDATE_TOKEN_FILE", "")
	t.Setenv("BBHYPER_UPDATE_REPOSITORY", "")
	if repo, transition := sourceSettings(); repo != distribution || !transition {
		t.Fatal(repo)
	}
	t.Setenv("BBHYPER_UPDATE_TOKEN_FILE", "configured")
	if repo, transition := sourceSettings(); repo != original || transition {
		t.Fatal("credentials crossed endpoints")
	}
	t.Setenv("BBHYPER_UPDATE_REPOSITORY", "custom/private")
	if repo, transition := sourceSettings(); repo != "custom/private" || transition {
		t.Fatal(repo)
	}
}
