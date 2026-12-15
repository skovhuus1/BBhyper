package compute

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// CloudInit is deliberately comparable: import retries and VM revision checks
// compare whole specifications. Only public, structured data is accepted.
type CloudInit struct {
	Docker   bool   `json:"docker,omitempty"`
	Hostname string `json:"hostname"`
	Username string `json:"username"`
	SSHKey   string `json:"sshKey"`
	Address  string `json:"address,omitempty"`
	Gateway  string `json:"gateway,omitempty"`
	DNS      string `json:"dns,omitempty"`
}

func (c CloudInit) profile() (UbuntuProfile, error) {
	p := UbuntuProfile{Hostname: c.Hostname, Username: c.Username, SSHKeys: []string{c.SSHKey}}
	if c.Address != "" || c.Gateway != "" || c.DNS != "" {
		p.Network = &UbuntuNetwork{Address: c.Address, Gateway: c.Gateway, DNS: strings.Split(c.DNS, ",")}
	}
	normalized, err := p.Normalize()
	if err != nil || len(normalized.SSHKeys) != 1 || normalized.SSHKeys[0] != c.SSHKey {
		return UbuntuProfile{}, errors.New("invalid cloud-init profile or non-canonical public key")
	}
	return normalized, nil
}

func (d Definition) cloudSeed() (map[string][]byte, error) {
	p, err := d.CloudInit.profile()
	if err != nil {
		return nil, err
	}
	metadata, err := json.Marshal(map[string]string{"instance-id": "bbhyper-" + d.ID, "local-hostname": p.Hostname})
	if err != nil {
		return nil, err
	}
	config := map[string]any{
		"disable_root": true, "ssh_pwauth": false,
		"users": []map[string]any{{"name": p.Username, "lock_passwd": true, "shell": "/bin/bash",
			"sudo": "ALL=(ALL) NOPASSWD:ALL", "ssh_authorized_keys": p.SSHKeys}},
	}
	if d.CloudInit.Docker {
		config["package_update"] = true
		config["packages"] = []string{"docker.io", "qemu-guest-agent"}
		config["runcmd"] = [][]string{{"systemctl", "enable", "--now", "docker.service"}, {"systemctl", "start", "qemu-guest-agent.service"}}
	}
	data, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"user-data": append([]byte("#cloud-config\n"), data...), "meta-data": metadata}
	if p.Network != nil {
		config, _, err := p.Network.config(d)
		if err != nil {
			return nil, err
		}
		files["network-config"], err = json.Marshal(config)
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (d Definition) attachCloudSeed(ctx context.Context, runtime string, args []string) ([]string, func(), error) {
	files, err := d.cloudSeed()
	if err != nil {
		return nil, nil, err
	}
	work, err := os.MkdirTemp(runtime, "cloud-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(work) }
	fail := func(err error) ([]string, func(), error) { cleanup(); return nil, nil, err }
	input := filepath.Join(work, "input")
	if err := os.Mkdir(input, 0700); err != nil {
		return fail(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(input, name), body, 0600); err != nil {
			return fail(err)
		}
	}
	image := filepath.Join(work, "cidata.iso")
	if err := exec.CommandContext(ctx, xorriso, "-as", "mkisofs", "-quiet", "-V", "CIDATA", "-J", "-R", "-o", image, input).Run(); err != nil {
		return fail(err)
	}
	block, err := fileBlock("cloud-init", "raw", image, true, false)
	if err != nil {
		return fail(err)
	}
	return append(args, "-blockdev", block, "-device", "ide-cd,bus=ide.2,drive=cloud-init"), cleanup, nil
}
