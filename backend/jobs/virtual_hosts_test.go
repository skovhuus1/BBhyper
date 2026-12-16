package jobs

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Optional integration boundary for TestUpdateDeliveryQueue. PostgreSQL and
// the production scheduler decide when to evacuate and reboot each kernel.
type rolloutLabNode struct {
	t       *testing.T
	ctx     context.Context
	dir     string
	index   int
	bootID  string
	profile string
	cmd     *exec.Cmd
	input   io.WriteCloser
	output  *bufio.Scanner
}

func (n *rolloutLabNode) await(prefix string) string {
	n.t.Helper()
	for n.output.Scan() {
		line := strings.TrimSpace(n.output.Text())
		if strings.HasPrefix(line, "LAB "+prefix) {
			return strings.TrimPrefix(line, "LAB ")
		}
		n.t.Log(n.index, line)
	}
	n.t.Fatal("lost virtual host", n.index, prefix, n.output.Err())
	return ""
}
func (n *rolloutLabNode) action(command string) {
	n.t.Helper()
	if _, err := fmt.Fprintln(n.input, command); err != nil {
		n.t.Fatal(err)
	}
	if got := n.await(command); got != command {
		n.t.Fatal(got)
	}
}
func (n *rolloutLabNode) start(version string) {
	n.t.Helper()
	if n.cmd != nil || version != "0.1.0" && version != "0.2.0" {
		n.t.Fatal("bad lab version or duplicate boot")
	}
	name := fmt.Sprintf("BBHLAB-R%d", n.index)
	cpu := "qemu64,-svm"
	if n.index == 2 {
		cpu += ",+popcnt"
	}
	if version == "0.2.0" {
		cpu = "host"
	}
	wire := fmt.Sprintf("socket,id=link,udp=127.0.0.1:%d,localaddr=127.0.0.1:%d", 38500+3-n.index, 38500+n.index)
	n.cmd = exec.CommandContext(n.ctx, "qemu-system-x86_64", "-machine", "pc,accel=kvm", "-m", "1152", "-nodefaults", "-display", "none", "-no-reboot", "-serial", "stdio",
		"-cpu", cpu, "-kernel", filepath.Join(n.dir, "kernel"), "-initrd", filepath.Join(n.dir, "initrd-"+version), "-append", "console=ttyS0 quiet panic=1",
		"-smbios", "type=1,serial="+name, "-netdev", wire, "-device", fmt.Sprintf("virtio-net-pci,netdev=link,mac=52:54:00:78:00:%02d", n.index),
		"-drive", "file="+filepath.Join(n.dir, "share", "vm.img")+",format=raw,if=none,id=data,cache=none", "-device", "virtio-blk-pci,drive=data,share-rw=on,serial=BBH-SHARED")
	n.cmd.Stderr = os.Stderr
	out, err := n.cmd.StdoutPipe()
	if err != nil {
		n.t.Fatal(err)
	}
	n.output = bufio.NewScanner(out)
	n.input, err = n.cmd.StdinPipe()
	if err != nil {
		n.t.Fatal(err)
	}
	if err = n.cmd.Start(); err != nil {
		n.t.Fatal(err)
	}
	fields := strings.Fields(n.await("READY"))
	if len(fields) != 5 || len(fields[4]) != 64 || fields[1] != name || fields[2] != version || len(fields[3]) != 36 || fields[3] == n.bootID {
		n.t.Fatal("wrong boot", fields)
	}
	n.bootID = fields[3]
	n.profile = fields[4]
	n.t.Log("verified agent and kernel", fields)
}
func (n *rolloutLabNode) close() {
	if n.cmd != nil && n.cmd.Process != nil {
		_ = n.cmd.Process.Kill()
		_ = n.cmd.Wait()
		n.cmd = nil
	}
}

type virtualRolloutLab struct {
	nodes [2]*rolloutLabNode
	moved int
}

func startRolloutLab(t *testing.T, ctx context.Context) *virtualRolloutLab {
	dir := os.Getenv("BBHYPER_VIRTUAL_ROLLOUT")
	if dir == "" {
		return nil
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("requires absolute lab directory")
	}
	lab := new(virtualRolloutLab)
	for i := range lab.nodes {
		node := &rolloutLabNode{t: t, ctx: ctx, dir: dir, index: i + 1}
		t.Cleanup(node.close)
		lab.nodes[i] = node
		node.start("0.1.0")
	}
	if lab.nodes[0].bootID == lab.nodes[1].bootID {
		t.Fatal("shared boot ID")
	}
	lab.nodes[0].action("boot")
	lab.nodes[0].action("load")
	return lab
}
func (l *virtualRolloutLab) move(index int, live bool) {
	if l == nil || l.moved > index {
		return
	}
	source, target := l.nodes[index], l.nodes[1-index]
	source.action("load")
	target.action("empty")
	if live {
		if _, err := fmt.Fprintln(target.input, "receive"); err != nil {
			source.t.Fatal(err)
		}
		target.await("listening")
		source.action("send")
		target.await("receive")
		source.action("empty")
		target.action("resume")
	} else {
		source.action("stop")
		source.action("empty")
		target.action("boot")
	}
	target.action("load")
	l.moved++
	source.t.Log("BBH_EVACUATED", index, "live", live)
}
func (l *virtualRolloutLab) reboot(index int, version string) {
	if l == nil {
		return
	}
	node, peer := l.nodes[index], l.nodes[1-index]
	if l.moved != index+1 {
		node.t.Fatal("reboot before evacuation")
	}
	node.action("empty")
	peer.action("load")
	if _, err := fmt.Fprintln(peer.input, "during"); err != nil {
		node.t.Fatal(err)
	}
	peer.await("writing")
	node.action("reboot")
	for node.output.Scan() {
	}
	if err := node.cmd.Wait(); err != nil {
		node.t.Fatal(err)
	}
	node.cmd = nil
	started := time.Now()
	node.start(version)
	node.action("empty")
	if _, err := fmt.Fprintln(peer.input, "finish"); err != nil {
		node.t.Fatal(err)
	}
	peer.await("during")
	peer.action("load")
	node.t.Log("BBH_VERIFIED_REBOOT", index, time.Since(started))
	if index == 1 {
		peer.action("stop")
		for _, host := range l.nodes {
			host.close()
		}
		path := filepath.Join(node.dir, "share", "vm.img")
		if data, err := exec.CommandContext(node.ctx, "qemu-img", "check", "-f", "qcow2", path).CombinedOutput(); err != nil {
			node.t.Fatal(err, string(data))
		}
		if data, err := exec.CommandContext(node.ctx, "qemu-io", "-f", "qcow2", "-c", "read -P 64 4096 1", path).CombinedOutput(); err != nil {
			node.t.Fatal(err, string(data))
		}
		node.t.Log("BBH_TWO_HOST_ROLLOUT_OK")
	}
}
