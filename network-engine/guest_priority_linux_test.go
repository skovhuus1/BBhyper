package network

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestGuestPriorityPolicy(t *testing.T) {
	const id = "eb5fa342-89d4-47de-be68-a8d78561a51b"
	for key, mark := range map[string]string{"high": "0:6", "low": "0:2", "": ""} {
		policy := GuestPolicy{Priority: key, Rules: GuestRules{{Direction: "out", Action: "allow", Protocol: "any"}}}
		script := guestPolicyScript(id, TapName(id), policy)
		count := strings.Count(script, "meta priority set")
		if !policy.Valid() || (key == "" && count != 0) || (key != "" && count != 1) {
			t.Fatalf("unexpected priority for %q: %s", key, script)
		}
		if key != "" {
			index := strings.Index(script, "meta priority set "+mark)
			if index < 0 || index >= strings.Index(script, "counter accept") {
				t.Fatalf("priority does not precede accept: %s", script)
			}
		}
	}
	if (GuestPolicy{Priority: "urgent"}).Valid() {
		t.Fatal("invalid priority accepted")
	}
}

func TestNativeGuestPolicyPriority(t *testing.T) {
	if os.Getenv("BBHYPER_TEST_GUEST_POLICY") != "1" {
		t.Skip("requires disposable Open vSwitch, netns, nftables and tc")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 42*time.Second)
	defer cancel()
	const bridge = "bbh-prio-test"
	const sink = "bbh-prio-out"
	ids := []string{"6c024a5b-f60b-4802-9f35-62312ff82180", "7450d57b-5d4c-42d2-b728-96771f5734d2"}
	must := func(cmd string, args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, cmd, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v %s", cmd, args, err, out)
		}
	}
	ip := func(args ...string) { t.Helper(); must("ip", args...) }
	must("ovs-vsctl", "add-br", bridge)
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 8*time.Second)
		defer stop()
		for _, id := range ids {
			_ = applyGuestPolicy(cleanup, id, TapName(id), GuestPolicy{})
		}
		_, _ = ovs(cleanup, "--if-exists", "del-br", bridge)
	}()
	for i, port := range []string{TapName(ids[0]), TapName(ids[1]), sink} {
		ns := fmt.Sprintf("bbh-prio-%d", i)
		peer := ns + "p"
		ip("netns", "add", ns)
		defer exec.Command("ip", "netns", "del", ns).Run()
		ip("link", "add", port, "type", "veth", "peer", "name", peer, "netns", ns)
		ip("link", "set", port, "up")
		must("ovs-vsctl", "add-port", bridge, port)
		ip("-n", ns, "addr", "add", fmt.Sprintf("192.0.2.%d/24", 10+i), "dev", peer)
		ip("-n", ns, "link", "set", peer, "up")
	}
	// The shared test output is the only bottleneck. Use the default PRIO
	// mapping and constrain the higher class with the guest's OVS policer.
	must("tc", "qdisc", "add", "dev", sink, "root", "handle", "1:", "tbf", "rate", "8mbit", "burst", "32kb", "latency", "40ms")
	must("tc", "qdisc", "add", "dev", sink, "parent", "1:1", "handle", "10:", "prio")
	for band := 1; band <= 3; band++ {
		must("tc", "qdisc", "replace", "dev", sink, "parent", fmt.Sprintf("10:%d", band), "pfifo", "limit", "32")
	}
	for i := range ids {
		ip("netns", "exec", fmt.Sprintf("bbh-prio-%d", i), "ping", "-c", "1", "-W", "2", "192.0.2.12")
	}
	for high := range ids {
		for i, id := range ids {
			priority, rate, burst := "low", "0", "0"
			if i == high {
				priority, rate, burst = "high", "6000", "600"
			}
			must("ovs-vsctl", "set", "Interface", TapName(id), "ingress_policing_rate="+rate, "ingress_policing_burst="+burst)
			if err := applyGuestPolicy(ctx, id, TapName(id), GuestPolicy{Priority: priority}); err != nil {
				t.Fatal(err)
			}
		}
		if err := checkEgressPolicer(ctx, TapName(ids[high])); err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(ctx, "python3", "-c", priorityProbe, fmt.Sprint(high)).CombinedOutput()
		if err != nil {
			stats, _ := exec.CommandContext(ctx, "tc", "-s", "qdisc", "show", "dev", sink).CombinedOutput()
			t.Fatalf("priority %d: %s %v\n%s", high, out, err, stats)
		}
		t.Log(string(out))
	}
	for _, id := range ids {
		must("ovs-vsctl", "set", "Interface", TapName(id), "ingress_policing_rate=0", "ingress_policing_burst=0")
		if err := applyGuestPolicy(ctx, id, TapName(id), GuestPolicy{}); err != nil {
			t.Fatal(err)
		}
		if GuestPolicyObserved(ctx, id, GuestPolicy{Priority: "high"}) || GuestPolicyObserved(ctx, id, GuestPolicy{Priority: "low"}) {
			t.Fatal("priority remained after removal")
		}
	}
	must("tc", "qdisc", "del", "dev", sink, "root")
	out, err := exec.CommandContext(ctx, "python3", "-c", priorityProbe, "-1").CombinedOutput()
	if err != nil {
		t.Fatalf("unrestricted output: %v %s", err, out)
	}
	t.Log(string(out))
}

const priorityProbe = `
import subprocess,sys,time
receiver="""
import socket,time
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
s.bind(('192.0.2.12',19010))
s.settimeout(.2)
print('ready',flush=True)
start=time.monotonic()
counts=[0,0]
while time.monotonic()-start<4:
    try: data,peer=s.recvfrom(2048)
    except socket.timeout: continue
    if time.monotonic()-start>=1:
        counts[int(peer[0].split('.')[-1])-10]+=len(data)
print(*counts)
"""
sender="""
import socket,time
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM)
data=b'a'*1200
s.setblocking(False)
start=time.monotonic()
while time.monotonic()-start<4.1:
    for _ in range(4):
        try:s.sendto(data,('192.0.2.12',19010))
        except BlockingIOError:break
    time.sleep(.001)
"""
def launch(i,code):
    return subprocess.Popen(['ip','netns','exec','bbh-prio-'+str(i),'python3','-c',code],stdout=subprocess.PIPE,text=True)
sink=launch(2,receiver)
assert sink.stdout.readline().strip()=='ready'
sources=[launch(i,sender) for i in range(2)]
for src in sources:assert src.wait(timeout=8)==0
assert sink.wait(timeout=2)==0
rates=[int(n)*8/3e6 for n in sink.stdout.read().split()]
high=int(sys.argv[1])
print('high',high,'payload Mbit/s',rates,flush=True)
if high<0:assert min(rates)>10
else:
    assert 4.5<rates[high]<6.4 and 0.3<rates[1-high]<3.4 and rates[high]>1.5*rates[1-high]
`
