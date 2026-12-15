package compute

import (
	"strings"
	"testing"
)

func TestDockerConstraints(t *testing.T) {
	for _, r := range []DockerRequest{
		{Action: "exec"}, {Action: "remove", ID: "web"}, {Action: "start", ID: strings.Repeat("a", 64), Name: "web"},
		{Action: "create", Name: "web", Image: "--privileged"}, {Action: "create", Name: "web", Image: "nginx", Volume: "/etc", Mount: "/data"},
		{Action: "create", Name: "web", Image: "nginx", Port: 80}, {Action: "create", Name: "web", Image: "nginx", Volume: "web", Mount: "/data,readonly"},
	} {
		if r.Valid() {
			t.Errorf("accepted %+v", r)
		}
	}
	if !(DockerRequest{Action: "create", Name: "web", Image: "nginx:alpine", Port: 8080, Target: 80, Volume: "web", Mount: "/data"}).Valid() {
		t.Fatal("valid service rejected")
	}
	list := DockerRequest{Action: "list"}
	if !list.parse([]byte("garbage"), nil, false, false).Failed || !list.parse(nil, nil, false, true).Failed {
		t.Fatal("malformed inventory presented as empty")
	}
}

func TestDockerSettings(t *testing.T) {
	r := DockerRequest{Action: "create", Image: "nginx:alpine", Name: "site", Port: 8000, Target: 80, ExtraPorts: "8443:443/tcp\n8000:53/udp", ExtraVolumes: "data:/data", Environment: "TZ=Europe/Copenhagen\nWELCOME=Hello world", Restart: "no"}
	args := strings.Join(r.arguments(), "|")
	for _, s := range []string{"--restart=no", "--publish|8000:53/udp", "--env|WELCOME=Hello world", "--mount|type=volume,source=data,target=/data"} {
		if !strings.Contains(args, s) {
			t.Fatal(args)
		}
	}
	for _, bad := range []string{"8000:9999", "1:0", "80:8443/sctp", "65536:1", "-1:80"} {
		r.ExtraPorts = bad
		if r.Valid() {
			t.Fatal(bad)
		}
	}
	r.ExtraPorts = ""
	for _, bad := range []string{"NO_VALUE", "A=1\nA=2", "--env=1", "B=a\x00b"} {
		r.Environment = bad
		if r.Valid() {
			t.Fatal("invalid environment")
		}
	}
	r.Environment = ""
	r.ExtraVolumes = "test:/dir\nother:/dir"
	if r.Valid() {
		t.Fatal("duplicate mount")
	}
}

func TestDockerResourceLimits(t *testing.T) {
	r := DockerRequest{Action: "create", Name: "web", Image: "nginx"}
	if strings.Contains(strings.Join(r.arguments(), " "), "--cpus") || strings.Contains(strings.Join(r.arguments(), " "), "--memory") {
		t.Fatal("default limits changed")
	}
	r.CPUPercent, r.MemoryMiB = 125, 256
	if !strings.Contains(strings.Join(r.arguments(), " "), "--cpus 1.25 --memory 256m nginx") {
		t.Fatal(r.arguments())
	}
	for _, bounds := range [][2]uint32{{10001, 64}, {10, 5}, {100, 1048577}} {
		r.CPUPercent, r.MemoryMiB = bounds[0], bounds[1]
		if r.Valid() {
			t.Fatal(bounds)
		}
	}
	if (DockerRequest{Action: "list", CPUPercent: 10}).Valid() {
		t.Fatal("list accepted limits")
	}
}

func TestLocalDockerImages(t *testing.T) {
	id := "sha256:" + strings.Repeat("3", 64)
	list := DockerRequest{Action: "images"}
	raw := []byte(`{"ID":"` + id + `","Repository":"local","Tag":"v1","Size":"1MB"}`)
	if !list.Valid() || len(list.parse(raw, nil, false, false).Images) != 1 || !list.parse(raw, nil, false, true).Failed || !list.parse([]byte("{}"), nil, false, false).Failed {
		t.Fatal("image inventory")
	}
	for _, bad := range []string{"web:latest", "--force", id[:20], strings.ToUpper(id)} {
		if (DockerRequest{Action: "remove-image", ID: bad}).Valid() {
			t.Fatal(bad)
		}
	}
	if strings.Join((DockerRequest{Action: "remove-image", ID: id}).arguments(), " ") != "image rm --no-prune "+id {
		t.Fatal("unexpected removal flags")
	}
	if !strings.Contains(strings.Join((DockerRequest{Action: "create", Name: "local", Image: id}).arguments(), " "), "--pull=never") {
		t.Fatal("local launch must not pull")
	}
}
