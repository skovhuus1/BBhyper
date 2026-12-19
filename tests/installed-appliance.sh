#!/bin/bash
set -euo pipefail
umask 077

temp=$(mktemp -d)
finish() {
    local status=$?
    local unit
    rm -fr -- "$temp"
    if ((status != 0)); then
        systemctl --no-pager --plain --failed || true
        systemctl show -p Id -p ActiveState -p Result -p ExecMainStatus \
            bbh-state.service bbh-init.service bbh-manager.service bbh-web.service bbh-local-console.service || true
        journalctl --boot --unit bbh-init.service --no-pager --lines 24 || true
        journalctl --boot --unit bbh-local-console.service --no-pager --lines 24 || true
        while read -r unit _; do
            systemctl show -p Id -p Result -p ExecStartPre -p ExecMainStatus "$unit" || true
            journalctl --boot --unit "$unit" --no-pager --lines 16 || true
        done < <(systemctl --no-pager --plain --no-legend list-units --state=failed 'bbhyper-vm@*.service')
        journalctl --boot --unit bbh-agent.service --grep 'VM (deletion|configuration edit) failed' --no-pager --lines 12 || true
        journalctl --boot --unit bbh-agent.service --grep 'OpenSSH state could not be confirmed' --no-pager --lines 12 || true
        journalctl --boot --unit bbh-agent.service --grep 'host console' --no-pager --lines 12 || true
        journalctl --boot --unit bbh-backup-node.service --no-pager --lines 12 || true
        printf '\nBBHYPER_INSTALLED_SMOKE_FAILED\n'
    fi
}
trap finish EXIT
trap 'printf "Installed appliance check failed at line %d (exit %d).\n" "$LINENO" "$?" >&2' ERR
graphical_failure=0
credentials=/var/lib/bbhyper/credentials
origin=https://127.0.0.1
cookiejar="$temp/session"

request() {
    curl --silent --show-error --fail --max-time 15 --cacert "$credentials/tls.crt" "$@"
}

guest_boot_diagnostics() {
    local vm=$1
    python3 - "$vm" <<'PY'
import base64
import gzip
import json
from pathlib import Path
import socket
import sys

vm = sys.argv[1]
prefix = f"BBHYPER_GRAPHICAL_TEST: {vm}"
runtime = Path(f"/run/bbhyper-guest-{vm}")
try:
    with socket.socket(socket.AF_UNIX) as qmp:
        qmp.settimeout(4)
        qmp.connect(str(runtime / "qmp.sock"))
        with qmp.makefile("rwb", buffering=0) as messages:
            json.loads(messages.readline())

            def execute(command, arguments=None):
                request = {"execute": command, "id": command}
                if arguments is not None:
                    request["arguments"] = arguments
                qmp.sendall(json.dumps(request).encode() + b"\n")
                while True:
                    response = json.loads(messages.readline())
                    if response.get("id") == command:
                        if "error" in response:
                            raise ValueError(f"{command}: {response['error']}")
                        return response["return"]

            execute("qmp_capabilities")
            print(f"{prefix} QMP state {json.dumps(execute('query-status'))}")
            devices = []
            for block in execute("query-block"):
                media = block.get("inserted", {})
                devices.append({"device": block["device"], "removable": block["removable"],
                                "filename": media.get("file"), "status": block.get("io-status")})
            print(f"{prefix} QMP media {json.dumps(devices)}")
            registers = execute("human-monitor-command", {"command-line": "info registers"})
            for line in registers.splitlines():
                if line.startswith(("RIP=", "EIP=", "CS =", "CR0=", "EFER=", "RAX=", "RSI=", "EAX=")):
                    print(f"{prefix} vCPU {line}")
            screenshot = runtime / "ci-boot-failure.ppm"
            execute("screendump", {"filename": str(screenshot)})
            encoded = base64.b64encode(gzip.compress(screenshot.read_bytes())).decode()
            screenshot.unlink()
            if len(encoded) > 65536:
                print(f"{prefix} screenshot exceeded the serial log limit")
            else:
                for index in range(0, len(encoded), 1600):
                    print(f"{prefix} SCREEN {index // 1600:03d} {encoded[index:index + 1600]}")
except (OSError, ValueError, KeyError) as error:
    print(f"{prefix} could not collect QMP diagnostics: {error}")
PY
}

for path in / /etc /usr /usr/lib /usr/share; do
    access=$(stat -c '%u:%g %a' "$path")
    if [[ "$access" != '0:0 755' ]]; then
        printf 'The installed directory %s must have owner 0:0 and mode 0755, got %s.\n' "$path" "$access" >&2
        exit 1
    fi
done

for ((waited=0; waited<60; waited++)); do
    if request "$origin/health/ready" > "$temp/ready" 2>/dev/null; then
        break
    fi
    sleep 1
done
grep -q '"status":"ready"' "$temp/ready"
test -x /usr/lib/bbhyper/bbhyper-management-gateway
systemctl is-active --quiet bbh-management-gateway.timer
systemctl is-active --quiet bbh-management-gateway.socket
python3 - <<'PY'
import json
import os
import socket
import stat
from uuid import uuid4

path = "/run/bbh-management-gateway.sock"
metadata = os.lstat(path)
assert stat.S_ISSOCK(metadata.st_mode) and stat.S_IMODE(metadata.st_mode) == 0o600 and metadata.st_uid == 0
with socket.socket(socket.AF_UNIX) as gateway:
    gateway.settimeout(8)
    gateway.connect(path)
    gateway.sendall(json.dumps({"action": "status", "id": str(uuid4())}).encode() + b"\n")
    with gateway.makefile("rb") as stream:
        response = json.loads(stream.readline(4096))
    assert response["result"]["status"] == "idle", response
PY
menu_probe=/var/lib/bbhyper/bbh-ci-boot-menu
if [[ -f $menu_probe/version ]]; then
    expected=$(< "$menu_probe/version")
    test "$(< /etc/bbhyper/version)" = "BBHyper $expected"
    test "$(< "$menu_probe/before-restart")" = "$expected"
    test ! -L /system-update
    sha256sum --status -c "$menu_probe/tls-before"
    test ! -e "/var/lib/bbhyper/node-updates/$(< "$menu_probe/manifest")"
    test -s "/var/lib/bbhyper/update-transactions/$(< "$menu_probe/plan")/plan.json"
    echo BBHYPER_INSTALLED_TLS_AND_UPDATE_CLEANUP_OK
    /usr/lib/bbhyper/bbhyper-release scheduled-node | python3 -c \
        'import json,sys; update=json.load(sys.stdin); assert update["state"] == "installed" and update["planId"] == sys.argv[1] and update["version"] == sys.argv[2]' \
        "$(< "$menu_probe/plan")" "$expected"
    rm -f -- /etc/bbhyper/update-keys/bbh-ci-boot-test.pem \
        /etc/systemd/system/bbh-system-update.service.d/99-bbh-ci-verify-menu.conf
    echo BBHYPER_INSTALLED_GATEWAY_RESTORED_AFTER_UPDATE
    printf '\nBBHYPER_BOOT_MENU_UPDATED_BEFORE_RESTART\nBBHYPER_INSTALLED_SMOKE_OK\n'
    exit 0
fi
echo BBHYPER_INSTALLED_GATEWAY_READY
test "$(< /etc/bbhyper/version)" = "BBHyper $(/usr/lib/bbhyper/bbhyper-agent --version)"
/usr/bin/etcd --version
test "$(systemctl is-enabled etcd.service || true)" = masked
test "$(systemctl is-enabled bbh-quorum.service || true)" = disabled
test "$(systemctl is-enabled bbh-ha-activation.timer || true)" = disabled
test -f /etc/systemd/system/bbh-ha-activation.service
! systemctl is-active --quiet bbh-ha-activation.timer
test "$(systemctl is-enabled bbh-ha-failover.timer || true)" = disabled
test -f /etc/systemd/system/bbh-ha-failover.service
! systemctl is-active --quiet bbh-ha-failover.timer
if systemctl is-active --quiet etcd.service || systemctl is-active --quiet bbh-quorum.service; then
    echo 'An unconfigured appliance started an etcd service.' >&2
    exit 1
fi
test ! -e /etc/bbhyper/quorum/member.json
echo BBHYPER_QUORUM_RUNTIME_AVAILABLE
encrypted_reboot() {
    modprobe qemu_fw_cfg
    modprobe dm_crypt
    python3 - "$1" "$restart_probe" "$temp" <<'PY'
import base64, http.server, json, os, secrets, ssl, subprocess, sys, threading, uuid
from pathlib import Path
action, work, scratch=sys.argv[1],Path(sys.argv[2]),Path(sys.argv[3])
provider=Path("/etc/bbhyper/key-provider.json")
assert not provider.exists() and not provider.is_symlink()
keys=Path("/sys/firmware/qemu_fw_cfg/by_name/opt/bbh-ci/keys/raw").read_bytes()
assert len(keys)==64
marker=work/"sealed-test"
identifier=str(uuid.uuid4()) if action=="create" else marker.read_text()
disk=Path("/mnt/bbhyper-backup-volumes/sealed-"+identifier)/"guest.qcow2"
token=secrets.token_hex(24)
class TestKeys(http.server.BaseHTTPRequestHandler):
    def log_message(self,*_): pass
    def do_GET(self):
        for v in (1,2):
            if self.headers.get("X-Vault-Token")==token and self.path==f"/v1/ci/data/bbhyper/{identifier}?version={v}":
                key=base64.b64encode(keys[(v-1)*32:v*32]).decode()
                self.send_response(200)
                self.end_headers()
                self.wfile.write(json.dumps({"data":{"data":{"key":key},"metadata":{"version":v}}}).encode())
                return
        self.send_error(403)
ca=scratch/"test-ca.pem"
private=scratch/"test-ca.key"
subprocess.check_call(["openssl","req","-newkey","ec","-pkeyopt","ec_paramgen_curve:prime256v1","-x509","-nodes","-subj","/CN=localhost","-addext","subjectAltName=IP:127.0.0.1","-out",ca,"-keyout",private])
tls=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
tls.load_cert_chain(ca,private)
server=http.server.HTTPServer(("127.0.0.1",0),TestKeys)
server.socket=tls.wrap_socket(server.socket,server_side=True)
threading.Thread(target=server.serve_forever,daemon=True).start()
def op(name,*args):
    return json.loads(subprocess.check_output(["/usr/lib/bbhyper/bbhyper-compute","encrypted-store",name,identifier,*args]))
if action!="create":
    assert not disk.exists() and not op("status")["mounted"]
    try: op("open")
    except subprocess.CalledProcessError: pass
    else: raise RuntimeError("unapproved unlock")
with provider.open("x") as f:
    json.dump(dict(token=token,ca=str(ca),endpoint=f"https://127.0.0.1:{server.server_port}/v1/ci/data/bbhyper"),f)
try:
    if action=="create":
        assert op("create","--version","1","--gib","1")["mounted"]
        subprocess.check_call(["qemu-img","create","-f","qcow2",disk,"48M"])
        subprocess.check_call(["qemu-io","-f","qcow2","-c","write -P 126 2M 1M",disk])
        assert not op("close")["mounted"]
        assert op("rotate","--version","2")["version"]==2
        marker.write_text(identifier)
    else:
        status=op("open")
        assert status["mounted"] and status["version"]==2
        subprocess.check_call(["qemu-io","-f","qcow2","-c","read -P 126 2M 1M",disk])
        assert not op("close")["mounted"]
        marker.unlink()
        print("BBHYPER_SEALED_REBOOT_OK")
finally:
    provider.unlink()
    server.shutdown()
    server.server_close()
PY
}

restart_probe=/var/lib/bbhyper/bbh-ci-host-restart
if [[ -f $restart_probe/operation ]]; then
    boot=$(< /proc/sys/kernel/random/boot_id)
    test "$boot" != "$(< "$restart_probe/previous-boot")"
    if [[ -f $restart_probe/sealed-test ]]; then encrypted_reboot recover; fi
    operation=$(< "$restart_probe/operation")
    host=$(< "$restart_probe/host")
    for ((waited=0; waited<80; waited++)); do
        if request -b "$restart_probe/session" "$origin/api/v1/jobs/$operation" > "$temp/restarted-job" &&
            grep -Fq '"status":"completed"' "$temp/restarted-job"; then
            break
        fi
        sleep 1
    done
    if ! grep -Fq '"status":"completed"' "$temp/restarted-job" ||
        ! grep -Fq "\"newBootId\":\"$boot\"" "$temp/restarted-job"; then
        printf 'Management did not confirm restart %s on Linux boot %s.\n' "$operation" "$boot" >&2
        python3 - "$temp/restarted-job" /var/lib/bbhyper/update-transactions/.host-restart.json <<'PY'
import json
import sys

for path, fields in zip(sys.argv[1:], (
    ("status", "phase", "errorCode"),
    ("operationId", "bootId", "state", "code"),
)):
    try:
        with open(path) as source:
            data = json.load(source)
        print(f"{path}: {json.dumps({key: data.get(key) for key in fields})}", file=sys.stderr)
    except (OSError, ValueError, AttributeError) as error:
        print(f"{path}: {error}", file=sys.stderr)
PY
        exit 1
    fi
    test ! -e /run/bbh-update-reboot
    csrf=$(request -b "$restart_probe/session" "$origin/api/v1/session" |
        sed -n 's/.*"csrfToken":"\([A-Za-z0-9_-]*\)".*/\1/p')
    request -b "$restart_probe/session" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$restart_probe/request" "$origin/api/v1/hosts/$host/restart" > "$temp/restarted-replay"
    grep -Fq '"status":"completed"' "$temp/restarted-replay"
    grep -Fq "\"newBootId\":\"$boot\"" "$temp/restarted-replay"
    request -b "$restart_probe/session" "$origin/api/v1/jobs/$operation" > "$temp/replayed-detail"
    request -b "$restart_probe/session" "$origin/api/v1/jobs?view=history&status=completed" > "$temp/replayed-history"
    python3 - "$operation" "$temp/restarted-job" "$temp/replayed-detail" "$temp/replayed-history" <<'PY'
import json
import sys

def read(path):
    with open(path) as source:
        return json.load(source)

before, after, page = map(read, sys.argv[2:])
assert before["id"] == after["id"] == sys.argv[1]
assert after["startedAt"] and after["finishedAt"] and before["events"] == after["events"]
states = [event["status"] for event in after["events"]]
assert states[0] == "queued" and "running" in states and states[-1] == "completed" and states.count("completed") == 1, states
assert all(job["status"] == "completed" for job in page["jobs"])
assert sum(job["id"] == sys.argv[1] for job in page["jobs"]) == 1
PY
    echo BBHYPER_JOB_HISTORY_REATTACHED_OK
    test ! -e /run/bbh-update-reboot
    if [[ -b /dev/disk/by-id/virtio-bbh-ci-local ]]; then
        test "$(findmnt -rn -o MAJ:MIN -M /mnt/bbhyper-backup-volumes/CiStore)" = "$(lsblk -dnro MAJ:MIN /dev/disk/by-id/virtio-bbh-ci-local)"
    fi
    if [[ -f $restart_probe/ordered-vms ]]; then
        mapfile -t ordered < "$restart_probe/ordered-vms"
        test "${#ordered[@]}" -eq 3
        if [[ -b /dev/disk/by-id/virtio-bbh-ci-local ]]; then
            sha256sum --status -c "$restart_probe/datastore.sha256"
            uuid=$(blkid -p -s UUID -o value /dev/disk/by-id/virtio-bbh-ci-local)
            python3 - "${ordered[0]}" "$uuid" <<'PY'
import json, sys
with open("/etc/bbhyper/vms/" + sys.argv[1] + ".json") as file:
    machine = json.load(file)
assert machine["isoStorageId"] == sys.argv[2]
assert machine["iso"] == "ci-restart-" + sys.argv[2] + ".iso"
PY
        fi
        if ! python3 - "${ordered[@]}" <<'PY'
import socket
import sys
import time

# A nested host can spend over two minutes in the guest's early port I/O.
# The ordered guests share a single boot window.
deadline = time.monotonic() + 240
for vm in sys.argv[1:]:
    ready = False
    last_error = ""
    data = b""
    while time.monotonic() < deadline and not ready:
        try:
            with socket.socket(socket.AF_UNIX) as serial:
                serial.settimeout(2)
                serial.connect(f"/run/bbhyper-guest-{vm}/serial.sock")
                while time.monotonic() < deadline:
                    chunk = serial.recv(4096)
                    if not chunk:
                        break
                    data = (data + chunk)[-4096:]
                    if b"BBHYPER_GRAPHICAL_VM_READY" in data:
                        ready = True
                        break
        except OSError as error:
            last_error = str(error)
            time.sleep(0.25)
    assert ready, f"guest {vm} did not reach ACPI readiness: {last_error}\n{data.decode(errors='replace')}"
PY
        then
            cat /run/bbhyper-vm-autostart/plan.json >&2 || true
            systemctl list-timers --all 'bbhyper-vm-autostart-*' >&2 || true
            journalctl --boot --no-pager -n 30 -u bbh-agent.service -u bbhhyper-boot-vm-plan.service >&2 || true
            for id in "${ordered[@]}"; do
                guest_boot_diagnostics "$id" >&2 || true
                /usr/lib/bbhyper/bbhyper-compute status "$id" >&2 || true
                journalctl --boot --no-pager -n 24 -u "bbhyper-vm-autostart-$id.service" -u "bbhyper-vm@$id.service" >&2 || true
            done
            exit 1
        fi
        timestamps=()
        for id in "${ordered[@]}"; do
            timestamps+=("$(systemctl show -p ActiveEnterTimestampMonotonic --value "bbhyper-vm@$id.service")")
        done
        python3 - "${ordered[@]}" "${timestamps[@]}" <<'PY'
import json
import sys

with open("/run/bbhyper-vm-autostart/plan.json") as source:
    plan = json.load(source)
delays = {vm["id"]: vm["delaySeconds"] for vm in plan["vms"]}
assert all(delays[vm] == 8 for vm in sys.argv[1:4]), delays
start = [int(value) for value in sys.argv[4:]]
assert start[0] * 1000 - plan["readyNano"] >= 7_750_000_000, start
assert start[0] < start[1] < start[2], start
PY
        /usr/lib/bbhyper/bbhyper-compute vm-shutdown-plan 2> "$temp/ordered-stop"
        diff -u <(printf 'VM shutdown plan confirmed %s stopped\n' "${ordered[2]}" "${ordered[1]}" "${ordered[0]}") "$temp/ordered-stop"
        for index in "${!ordered[@]}"; do
            id=${ordered[index]}
            test "$(systemctl show -p ActiveState --value "bbhyper-vm@$id.service")" = inactive
            revision=$(/usr/lib/bbhyper/bbhyper-compute definition-revision "$id")
            operation=$(< /proc/sys/kernel/random/uuid)
            request -X PATCH -b "$restart_probe/session" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
                --data-binary "$(printf '{"id":"%s","revision":"%s","name":"CI VM lifecycle %s","vcpus":1,"memoryMiB":384,"networkVlan":0,"startPolicy":{"autostart":false,"delaySeconds":0,"dependencies":[]}}' "$operation" "$revision" "$index")" \
                "$origin/api/v1/hosts/$host/vms/$id/configuration" > "$temp/reset-autostart"
            for ((waited=0; waited<40; waited++)); do
                request -b "$restart_probe/session" "$origin/api/v1/jobs/$operation" > "$temp/reset-autostart-job"
                if grep -Fq '"status":"completed"' "$temp/reset-autostart-job"; then break; fi
                sleep 1
            done
            grep -Fq '"status":"completed"' "$temp/reset-autostart-job"
        done
        rm -f -- "$restart_probe/ordered-vms"
        if [[ -f $restart_probe/datastore.sha256 ]]; then
            sha256sum --status -c "$restart_probe/datastore.sha256"
            rm -- "$restart_probe/datastore.sha256"
            echo BBHYPER_ISO_DATASTORE_REBOOT_OK
        fi
        echo BBHYPER_VM_DEPENDENCY_ORDER_OK
        echo BBHYPER_VM_AUTOSTART_REBOOT_OK
    elif [[ -f $restart_probe/autostart-vm ]]; then
        read -r auto_vm < "$restart_probe/autostart-vm"
        auto_unit="bbhyper-vm@$auto_vm.service"
        for ((waited=0; waited<50; waited++)); do
            if systemctl is-active --quiet "$auto_unit" &&
                /usr/lib/bbhyper/bbhyper-compute status "$auto_vm" > "$temp/auto-status" &&
                grep -Fq '"running":true' "$temp/auto-status"; then
                break
            fi
            sleep 1
        done
        if ! grep -Fq '"running":true' "$temp/auto-status"; then
            cat "$temp/auto-status" >&2 || true
            journalctl --boot --no-pager -n 40 -u bbh-agent.service -u bbhhyper-boot-vm-plan.service \
                -u "bbhyper-vm-autostart-$auto_vm.service" -u "$auto_unit" >&2 || true
            exit 1
        fi
        started=$(systemctl show --property=ActiveEnterTimestampMonotonic --value "$auto_unit")
        python3 - "$auto_vm" "$started" <<'PY'
import json
import sys

with open("/run/bbhyper-vm-autostart/plan.json") as source:
    plan = json.load(source)
item = next(vm for vm in plan["vms"] if vm["id"] == sys.argv[1])
assert item["delaySeconds"] == 8
assert int(sys.argv[2]) * 1000 - plan["readyNano"] >= 7_750_000_000
PY
        systemctl stop "$auto_unit"
        revision=$(/usr/lib/bbhyper/bbhyper-compute definition-revision "$auto_vm")
        operation=$(< /proc/sys/kernel/random/uuid)
        request -X PATCH -b "$restart_probe/session" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$(printf '{"id":"%s","revision":"%s","name":"CI VM autostart","vcpus":1,"memoryMiB":128,"networkVlan":0,"startPolicy":{"autostart":false,"delaySeconds":8}}' "$operation" "$revision")" \
            "$origin/api/v1/hosts/$host/vms/$auto_vm/configuration" > "$temp/reset-autostart"
        for ((waited=0; waited<40; waited++)); do
            request -b "$restart_probe/session" "$origin/api/v1/jobs/$operation" > "$temp/reset-autostart-job"
            if grep -Fq '"status":"completed"' "$temp/reset-autostart-job"; then break; fi
            sleep 1
        done
        grep -Fq '"status":"completed"' "$temp/reset-autostart-job"
        rm -f -- "$restart_probe/autostart-vm"
        echo BBHYPER_VM_AUTOSTART_REBOOT_OK
    fi
    /usr/lib/bbhyper/bbh-ci-boot-update "$origin" "$restart_probe/session" "$csrf" "$host" apply
    rm -f -- "$restart_probe/session" "$restart_probe/request" "$restart_probe/operation" "$restart_probe/previous-boot" "$restart_probe/host"
    rmdir -- "$restart_probe"
    printf '\nBBHYPER_HOST_RESTART_RECONCILED\n'
    systemctl reboot
    exit 0
fi
theme=/usr/share/bbhyper/boot/host-menu.txt
if ! grep -Eq '^set theme=.*/usr/share/bbhyper/boot/host-menu\.txt$' /boot/grub/grub.cfg ||
        ! grep -Fq "text = \"$(/usr/lib/bbhyper/bbhyper-agent --version)\"" "$theme" ||
        grep -Fq 'Install or recover' "$theme"; then
    echo 'The installed GRUB menu did not load the theme for the current BBHyper version.' >&2
    grep -hE 'GRUB_(THEME|TERMINAL)|^terminal_(input|output)|^set theme=' \
        /etc/default/grub /etc/default/grub.d/60-bbhyper.cfg /boot/grub/grub.cfg >&2 || true
    ls -l "$theme" >&2 || true
    exit 1
fi
gui_ready() {
    local invocation
    invocation=$(systemctl show --property=InvocationID --value bbh-local-console.service)
    [[ -n $invocation ]] || return 1
    journalctl --boot --no-pager --unit bbh-local-console.service --output=cat \
        "_SYSTEMD_INVOCATION_ID=$invocation" --grep '^BBHyper graphical console ready$' --lines 1 |
        grep -Fxq 'BBHyper graphical console ready'
}
wait_console() {
    local waited
    for ((waited=0; waited<30; waited++)); do
        if gui_ready; then return; fi
        sleep 1
    done
    gui_ready
}
wait_console
test -z "$(ss -H -ltn 'sport = :6000')"
python3 - <<'PYTHON'
import ctypes
import os
from pathlib import Path

for process in Path("/proc").glob("[0-9]*/cmdline"):
    try:
        args = process.read_bytes().split(b"\0")
    except FileNotFoundError:
        continue
    if args[:2] == [b"/usr/lib/xorg/Xorg", b":0"] and b"-auth" in args:
        os.environb[b"XAUTHORITY"] = args[args.index(b"-auth") + 1]
        break
else:
    raise SystemExit("BBHyper's Xorg server was not found")

x11 = ctypes.CDLL("libX11.so.6")
x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
x11.XOpenDisplay.restype = ctypes.c_void_p
x11.XCloseDisplay.argtypes = [ctypes.c_void_p]
x11.XGetScreenSaver.argtypes = [ctypes.c_void_p] + [ctypes.POINTER(ctypes.c_int)] * 4
display = x11.XOpenDisplay(b":0")
if not display:
    raise SystemExit("Could not query the active BBHyper display")
try:
    timeout, interval, blanking, exposures = (ctypes.c_int() for _ in range(4))
    x11.XGetScreenSaver(display, timeout, interval, blanking, exposures)
    if timeout.value:
        raise SystemExit(f"BBHyper screen saver is enabled ({timeout.value}s)")
    xext = ctypes.CDLL("libXext.so.6")
    xext.DPMSCapable.argtypes = [ctypes.c_void_p]
    xext.DPMSInfo.argtypes = [
        ctypes.c_void_p, ctypes.POINTER(ctypes.c_ushort), ctypes.POINTER(ctypes.c_int),
    ]
    if xext.DPMSCapable(display):
        level, enabled = ctypes.c_ushort(), ctypes.c_int()
        if not xext.DPMSInfo(display, level, enabled) or enabled.value:
            raise SystemExit("BBHyper display power saving is enabled or unconfirmed")
finally:
    x11.XCloseDisplay(display)
PYTHON
language_file=/var/lib/bbhyper/console-language
test ! -e "$language_file"
initial_language=$(python3 - <<'PYTHON'
import runpy

console = runpy.run_path("/usr/lib/bbhyper/bbhyper-console-gui")
print(console["default_language"]())
PYTHON
)
case $initial_language in
    da) next_language=en ;;
    en) next_language=da ;;
    *) exit 1 ;;
esac
expect_console_language() {
    local expected=$1 waited
    for ((waited=0; waited<30; waited++)); do
        if [[ -f $language_file && $(< "$language_file") == "$expected" ]]; then return; fi
        sleep 1
    done
    printf 'The graphical console did not store language %s after F2.\n' "$expected" >&2
    return 1
}
echo BBHYPER_LOCAL_GUI_F2_FIRST
expect_console_language "$next_language"
systemctl restart bbh-local-console.service
wait_console
echo BBHYPER_LOCAL_GUI_F2_SECOND
expect_console_language "$initial_language"
echo BBHYPER_LOCAL_GUI_OK
echo BBHYPER_LOCAL_GUI_LANGUAGE_OK
unshare --net bash -euc '
    ip link add lxcbr0 type bridge
    ip link set lxcbr0 up
    ip addr add 10.0.3.1/24 dev lxcbr0
    test -z "$(/usr/lib/bbhyper/bbhyper-init --address)"
    summary=$(/usr/lib/bbhyper/bbhyper-console)
    if grep -q "^MAC " <<< "$summary"; then exit 1; fi
    ip link add managed0 type veth peer name managed1
    ip link set managed0 address 02:bb:00:00:00:42
    ip link set managed0 up
    ip link set managed1 up
    ip addr add 192.0.2.42/24 dev managed0
    test "$(/usr/lib/bbhyper/bbhyper-init --address)" = 192.0.2.42
    summary=$(/usr/lib/bbhyper/bbhyper-console)
    grep -Fxq "IP    192.0.2.42 (web interface pending)" <<< "$summary"
    grep -Fxq "MAC   02:bb:00:00:00:42" <<< "$summary"
'
web=/usr/share/bbhyper/web
test "$(stat -c '%a' /etc/bbhyper/nginx.conf)" = 644
test "$(stat -c '%a' /etc/systemd/system/bbh-agent.service)" = 644
for binary in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do
    test "$(stat -c '%a' "/usr/lib/bbhyper/$binary")" = 755
done
test -z "$(find "$web" \( -type f ! -perm 0644 -o -type d ! -perm 0755 \) -print -quit)"
request "$origin/" | grep -q '<title>BBhyper</title>'
request "$origin/api/v1/session" > "$temp/first-session"
grep -q '"setupRequired":true' "$temp/first-session"
grep -q '"installerAccount":true' "$temp/first-session"

install -m 0600 /usr/lib/bbhyper/bbh-ci-login "$temp/installer-password"
rm -- /usr/lib/bbhyper/bbh-ci-login
IFS= read -r password < "$temp/installer-password"
test "${#password}" = 8
encoded_password=$(printf '%s' "$password" | sed 's/\\/\\\\/g')
printf '{"username":"bbhyper-ci","password":"%s"}' "$encoded_password" > "$temp/setup"
printf '{"username":"other-admin","password":"%s"}' "$encoded_password" > "$temp/other-account"
printf '{"username":"bbhyper-ci","password":"%s?"}' "$encoded_password" > "$temp/wrong-password"
unset encoded_password
unset password
for bad in other-account wrong-password; do
    test "$(request --no-fail -o "$temp/setup-denied" -w '%{http_code}' \
        -H "Origin: $origin" -H 'Content-Type: application/json' \
        --data-binary "@$temp/$bad" "$origin/api/v1/setup")" = 401
    grep -q '"code":"invalid_credentials"' "$temp/setup-denied"
done
ip addr add 192.168.4.4/32 dev lo
ip addr add 203.0.113.21/32 dev lo
test "$(request --no-fail --interface 203.0.113.21 -o "$temp/setup-blocked" -w '%{http_code}' \
    -H "Origin: $origin" -H 'Content-Type: application/json' -H 'X-Forwarded-For: 127.0.0.1' \
    -H 'X-BBHyper-Setup-Token: untrusted' --data-binary "@$temp/setup" "$origin/api/v1/setup")" = 403
grep -q '"code":"setup_local_network_required"' "$temp/setup-blocked"
test "$(request --no-fail --interface 192.168.4.4 -o "$temp/setup-forwarded" -w '%{http_code}' \
    -H "Origin: $origin" -H 'Content-Type: application/json' -H 'Forwarded: for=203.0.113.21' \
    --data-binary "@$temp/setup" "$origin/api/v1/setup")" = 403
grep -q '"code":"setup_local_network_required"' "$temp/setup-forwarded"
request --interface 192.168.4.4 -c "$cookiejar" -H "Origin: $origin" -H 'Content-Type: application/json' \
    --data-binary "@$temp/setup" "$origin/api/v1/setup"
ip addr del 192.168.4.4/32 dev lo
ip addr del 203.0.113.21/32 dev lo
test "$(request --no-fail -o "$temp/setup-used" -w '%{http_code}' -H "Origin: $origin" \
    -H 'Content-Type: application/json' --data-binary "@$temp/setup" "$origin/api/v1/setup")" = 409
grep -q '"code":"setup_complete"' "$temp/setup-used"
request -b "$cookiejar" "$origin/api/v1/session" > "$temp/first-admin"
grep -q '"username":"bbhyper-ci"' "$temp/first-admin"
first_csrf=$(sed -n 's/.*"csrfToken":"\([A-Za-z0-9_-]*\)".*/\1/p' "$temp/first-admin")
if [[ -f /usr/lib/bbhyper/bbh-ci-managed-join-sha ]]; then
    /usr/lib/bbhyper/bbh-ci-managed-join
    request -b "$cookiejar" "$origin/api/v1/nodes/local-pairing" |
        python3 -c 'import json,sys; s=json.load(sys.stdin); assert s["state"]=="connected" and s["address"]=="192.0.2.45" and s["systemUuid"]'
    echo BBHYPER_INSTALLED_PANEL_PAIRING_OK
fi
test -n "$first_csrf"
request -b "$cookiejar" -c "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $first_csrf" \
    -X POST "$origin/api/v1/logout"
request -c "$cookiejar" -H "Origin: $origin" -H 'Content-Type: application/json' \
    --data-binary "@$temp/setup" "$origin/api/v1/login"
echo BBHYPER_FIRST_ADMIN_OK
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/inventory"
grep -q '"endpoint":"https://127.0.0.1:9450"' "$temp/inventory"
grep -q '"kind":"host"' "$temp/inventory"

host=$(sed -n 's/^{"hosts":\[{"id":"\([0-9a-f-]*\)".*/\1/p' "$temp/inventory")
test "${#host}" -eq 36
quorum_url="$origin/api/v1/hosts/$host/quorum"
request -b "$cookiejar" "$quorum_url" > "$temp/quorum"
grep -q '"state":"unconfigured"' "$temp/quorum"
test "$(request --no-fail -o /dev/null -w '%{http_code}' "$quorum_url")" = 401
echo BBHYPER_QUORUM_STATUS_API_OK
csrf=$(request -b "$cookiejar" "$origin/api/v1/session" | sed -n 's/.*"csrfToken":"\([A-Za-z0-9_-]*\)".*/\1/p')
test -n "$csrf"
local_backup_base="$origin/api/v1/hosts/$host/backup-repositories"
local_backup_id=$(< /proc/sys/kernel/random/uuid)
local_backup_directory="ci-repository-$local_backup_id"
local_backup_storage=$(request -b "$cookiejar" "$local_backup_base/local/storage" | python3 -c \
    'import json,sys; print(next(choice["id"] for choice in json.load(sys.stdin) if choice["name"] == "BBHyper"))')
printf '{"repositoryId":"%s","storageId":"%s","directory":"%s","maximumBytes":1073741824}' \
    "$local_backup_id" "$local_backup_storage" "$local_backup_directory" > "$temp/local-backup-test"
local_backup_post() {
    local file=$1 route=$2
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$file" "$local_backup_base/$route"
}
local_backup_post "$temp/local-backup-test" 'local/test' > "$temp/local-backup-tested"
grep -q '"ready":true' "$temp/local-backup-tested"
grep -q '"probeCleaned":true' "$temp/local-backup-tested"
test ! -e "/var/lib/bbhyper/backups/$local_backup_directory"
python3 -c 'import json,sys; data=json.load(sys.stdin); data["name"]="CI local backup"; print(json.dumps(data))' \
    < "$temp/local-backup-test" > "$temp/local-backup-register"
local_backup_post "$temp/local-backup-register" local > "$temp/local-backup-registered"
local_backup_post "$temp/local-backup-register" local > "$temp/local-backup-retried"
cmp "$temp/local-backup-registered" "$temp/local-backup-retried"
test "$(stat -c '%u:%g %a' "/var/lib/bbhyper/backups/$local_backup_directory/bbhyper-capacity.json")" = '0:0 600'
request -b "$cookiejar" "$local_backup_base" | python3 -c \
    'import json,sys; repo=next(row for row in json.load(sys.stdin)["repositories"] if row["id"]==sys.argv[1]); assert repo["available"] and repo["capacityBytes"] == repo["freeBytes"] == 1073741824, repo' "$local_backup_id"
echo BBHYPER_INSTALLED_LOCAL_REPOSITORY_OK

backup_node_url="$origin/api/v1/hosts/$host/backup-node"
request -b "$cookiejar" "$backup_node_url" | grep -q '"enabled":false'
test -s "$credentials/backup-node/tls.crt"
test -s "$credentials/backup-node/tls.key"
! systemctl is-active --quiet bbh-backup-node.service
test "$(request --no-fail -o /dev/null -w '%{http_code}' -b "$cookiejar" -H "Origin: $origin" \
    -H 'Content-Type: application/json' --data '{"action":"enable"}' "$backup_node_url")" = 403

# Give this offline test appliance a scoped address for the separate backup listener.
backup_node_address=192.0.2.90
ip addr add "$backup_node_address/32" scope host dev lo
backup_node_tls="$credentials/backup-node"
openssl req -new -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -sha256 -nodes -days 1 \
    -subj "/CN=$backup_node_address" -addext "subjectAltName=IP:$backup_node_address" \
    -addext 'basicConstraints=critical,CA:FALSE' -addext 'extendedKeyUsage=serverAuth' \
    -keyout "$backup_node_tls/tls.key" -out "$backup_node_tls/tls.crt" >/dev/null 2>&1
backup_node_post() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "$1" "$backup_node_url"
}
backup_node_post '{"action":"enable"}' | grep -q '"serving":true'
backup_node_id=$(< /proc/sys/kernel/random/uuid)
backup_node_post "$(printf '{"action":"create-export","id":"%s","name":"CI native backup","limitBytes":1073741824}' "$backup_node_id")" \
    > "$temp/backup-node-export"
/usr/lib/bbhyper/bbhyper-compute backup offsite-keygen --file "$temp/backup-node.age" >/dev/null
python3 - "$temp/backup-node-export" "$temp/backup-node.age" "$backup_node_id" > "$temp/backup-node-register" <<'PY'
import json
import sys

state = json.load(open(sys.argv[1]))
assert state["serving"] and state["tokenExportId"] == sys.argv[3]
print(json.dumps({
    "native": True, "repositoryId": sys.argv[3], "endpoint": state["origin"] + "/v1/repositories/" + sys.argv[3] + "/",
    "token": state["token"], "certificateAuthority": state["certificateAuthority"],
    "name": "CI native backup", "recoveryIdentity": open(sys.argv[2]).read().strip(),
}))
PY
python3 -c 'import json,sys; request=json.load(sys.stdin); del request["name"], request["recoveryIdentity"]; print(json.dumps(request))' \
    < "$temp/backup-node-register" > "$temp/backup-node-test"
local_backup_post "$temp/backup-node-test" 'webdav/test' | grep -q '"probeCleaned":true'
local_backup_post "$temp/backup-node-register" webdav | grep -q '"ready":true'
request -b "$cookiejar" "$local_backup_base" | python3 -c \
    'import json,sys; assert any(row["id"] == sys.argv[1] and row.get("kind") == "bbhyper" for row in json.load(sys.stdin)["repositories"])' "$backup_node_id"
metadata_node_key="$temp/metadata-node.age-key"
metadata_node_public=$(/usr/lib/bbhyper/bbhyper-compute backup offsite-keygen --file "$metadata_node_key")
metadata_node_generation=$(< /proc/sys/kernel/random/uuid)
/usr/lib/bbhyper/bbhyper-compute metadata capture --backup-node "$backup_node_id" --id "$metadata_node_generation" \
    --recipient "$metadata_node_public" > "$temp/metadata-node-receipt"
metadata_node_sha=$(python3 -c 'import json,sys; receipt=json.load(sys.stdin); assert receipt["generation"] == sys.argv[1] and receipt["database"]; print(receipt["sha256"])' \
    "$metadata_node_generation" < "$temp/metadata-node-receipt")
systemctl restart bbh-backup-node.service
local_backup_post "$temp/backup-node-test" 'webdav/test' | grep -q '"ready":true'
/usr/lib/bbhyper/bbhyper-compute metadata fetch-backup-node --backup-node "$backup_node_id" --id "$metadata_node_generation" \
    --sha256 "$metadata_node_sha" --output "$temp/metadata-node.age" > "$temp/metadata-node-fetch"
cmp "$temp/metadata-node-receipt" "$temp/metadata-node-fetch"
/usr/lib/bbhyper/bbhyper-compute metadata stage --input "$temp/metadata-node.age" --sha256 "$metadata_node_sha" \
    --identity-file "$metadata_node_key" --output "$temp/metadata-node-restored" >/dev/null
cmp /etc/bbhyper/version "$temp/metadata-node-restored/node/etc/bbhyper/version"
metadata_node_probe_db=bbh_ci_metadata_recovered
runuser -u postgres -- createdb --template template0 "$metadata_node_probe_db"
runuser -u postgres -- pg_restore --no-owner --no-acl --exit-on-error --dbname "$metadata_node_probe_db" \
    < "$temp/metadata-node-restored/management.pgcustom"
test "$(runuser -u postgres -- psql -X -At "$metadata_node_probe_db" -c "SELECT count(*) FROM users WHERE username = 'bbhyper-ci'")" = 1
runuser -u postgres -- dropdb "$metadata_node_probe_db"
echo BBHYPER_INSTALLED_NATIVE_METADATA_OK
backup_node_post '{"action":"disable"}' | grep -q '"serving":false'
! systemctl is-active --quiet bbh-backup-node.service
test "$(stat -c '%u:%g %a' "/var/lib/bbhyper/backup-node/$backup_node_id")" = '0:0 700'
ip addr del "$backup_node_address/32" dev lo
echo BBHYPER_INSTALLED_NATIVE_BACKUP_NODE_OK
/usr/lib/bbhyper/bbh-ci-management-recovery "$origin" "$cookiejar" "$temp/setup" "$host"
rm -- "$temp/setup"
csrf=$(request -b "$cookiejar" "$origin/api/v1/session" | sed -n 's/.*"csrfToken":"\([A-Za-z0-9_-]*\)".*/\1/p')
test -n "$csrf"

if [[ -x /usr/lib/bbhyper/bbh-ci-s3-setup && ! -c /dev/kvm ]]; then
    /usr/lib/bbhyper/bbh-ci-s3-setup "$origin" "$cookiejar" "$csrf" "$host"
fi
if [[ -x /usr/lib/bbhyper/bbh-ci-offsite-disk-restore ]]; then
    BBHYPER_TEST_OFFSITE_DISK_RESTORE=1 BBHYPER_TEST_OFFSITE_MANAGEMENT_HOST="$host" \
        BBHYPER_TEST_OFFSITE_MANAGEMENT_COOKIE="$cookiejar" BBHYPER_TEST_OFFSITE_MANAGEMENT_CSRF="$csrf" \
        /usr/lib/bbhyper/bbh-ci-offsite-disk-restore \
        -test.v -test.run '^TestNativeSFTPDiskRestore$' -test.timeout 9m
    echo BBHYPER_INSTALLED_OFFSITE_DISK_RESTORE_OK
fi
test "$(request --no-fail -o "$temp/quorum-provision" -w '%{http_code}' -b "$cookiejar" \
    -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' --data '{}' \
    "$origin/api/v1/jobs/$host/provision-quorum-member")" = 400
grep -q '"code":"quorum_provision_invalid"' "$temp/quorum-provision"
installed_release=$(< /etc/bbhyper/version)
if [[ $installed_release == *-dev.* || $installed_release == *-beta.* ]]; then
    if [[ $installed_release == *-beta.* ]]; then
        test ! -e /etc/bbhyper/update-keys/bbh-development-ed25519.pem
    else
        test -s /etc/bbhyper/update-keys/bbh-development-ed25519.pem
    fi
    test -s /etc/bbhyper/update-keys/bbh-development-dev162-ed25519.pem
    request -b "$cookiejar" "$origin/api/v1/updates" > "$temp/update-readiness"
    grep -q '"ready":true' "$temp/update-readiness"
    grep -q '"distributionReady":true' "$temp/update-readiness"
    echo BBHYPER_UPDATE_TRUST_OK
fi
/usr/lib/bbhyper/bbh-ci-boot-update "$origin" "$cookiejar" "$csrf" "$host"

ssh_url="$origin/api/v1/hosts/$host/ssh-access"
ssh_request() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' "$@"
}
ssh_banner() {
    timeout 3 bash -c 'IFS= read -r banner </dev/tcp/127.0.0.1/22 && [[ $banner == SSH-2.0-OpenSSH_* ]]'
}
ssh_change() {
    local desired=$1 revision=$2
    ssh_request -X PUT --data-binary "$(printf '{"enabled":%s,"revision":"%s"}' "$desired" "$revision")" "$ssh_url"
}
ssh_revision() {
    sed -n 's/.*"revision":"\([0-9a-f]\{64\}\)".*/\1/p'
}
systemctl is-active --quiet ssh.service
systemctl is-enabled --quiet ssh.service
test "$(stat -c '%u:%a' /etc/ssh/ssh_host_ed25519_key)" = 0:600
/usr/sbin/sshd -T > "$temp/sshd-settings"
grep -Fxq 'permitrootlogin no' "$temp/sshd-settings"
grep -Fxq 'allowgroups sudo' "$temp/sshd-settings"
ssh_banner
{
    printf '127.0.0.1 '
    cat /etc/ssh/ssh_host_ed25519_key.pub
} > "$temp/known-hosts"
cat > "$temp/askpass" <<'ASKPASS'
#!/bin/sh
exec cat "$BBH_CI_PASSWORD"
ASKPASS
chmod 0700 "$temp/askpass"
test "$(SSH_ASKPASS="$temp/askpass" SSH_ASKPASS_REQUIRE=force BBH_CI_PASSWORD="$temp/installer-password" \
    timeout 10 ssh -T -o ConnectTimeout=3 -o StrictHostKeyChecking=yes -o "UserKnownHostsFile=$temp/known-hosts" \
    -o HostKeyAlgorithms=ssh-ed25519 -o PreferredAuthentications=password -o NumberOfPasswordPrompts=1 \
    bbhyper-ci@127.0.0.1 'id -un' < /dev/null)" = bbhyper-ci
rm -- "$temp/installer-password" "$temp/askpass"
echo BBHYPER_SHARED_INSTALLER_LOGIN_OK
ssh_request "$ssh_url" > "$temp/ssh-on"
grep -q '"running":true,"onBoot":true' "$temp/ssh-on"
enabled_revision=$(ssh_revision < "$temp/ssh-on")
test -n "$enabled_revision"
test "$(request --no-fail -o "$temp/ssh-csrf" -w '%{http_code}' -b "$cookiejar" -H "Origin: $origin" \
    -H 'Content-Type: application/json' -X PUT \
    --data-binary "$(printf '{"enabled":false,"revision":"%s"}' "$enabled_revision")" "$ssh_url")" = 403
grep -q '"code":"csrf_rejected"' "$temp/ssh-csrf"
ssh_banner
ssh_change false "$enabled_revision" > "$temp/ssh-off"
grep -q '"running":false,"onBoot":false' "$temp/ssh-off"
if ssh_banner 2>/dev/null; then
    echo 'OpenSSH accepted a new connection after being disabled.' >&2
    exit 1
fi
disabled_revision=$(ssh_revision < "$temp/ssh-off")
test -n "$disabled_revision"
test "$(ssh_request --no-fail -o "$temp/ssh-stale" -w '%{http_code}' -X PUT \
    --data-binary "$(printf '{"enabled":true,"revision":"%s"}' "$enabled_revision")" "$ssh_url")" = 409
grep -q '"code":"ssh_access_changed"' "$temp/ssh-stale"
ssh_change true "$disabled_revision" > "$temp/ssh-on-again"
grep -q '"running":true,"onBoot":true' "$temp/ssh-on-again"
ssh_banner
test "$(runuser -u postgres -- psql --no-password --dbname=bbhyper -Atc \
    "SELECT count(*) FROM audit_logs WHERE subject_id='$host' AND action IN ('host.ssh.enable','host.ssh.disable') AND result='confirmed'")" = 2
echo BBHYPER_HOST_SSH_ACCESS_OK

vm=1710f370-d185-4d7e-84db-ec4565b14c62
start=false
expected=stopped
if [[ -c /dev/kvm ]]; then
    start=true
    expected=running
fi
printf '{"id":"%s","name":"CI VM","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":%s}' "$vm" "$start" > "$temp/vm"
create() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$1" "$origin/api/v1/hosts/$host/vms"
}
create "$temp/vm" > "$temp/accepted"
grep -q "\"id\":\"$vm\"" "$temp/accepted"
create "$temp/vm" > "$temp/replay"
grep -q "\"id\":\"$vm\"" "$temp/replay"
wait_job() {
    local id=$1 output=$2
    for ((waited=0; waited<50; waited++)); do
        request -b "$cookiejar" "$origin/api/v1/jobs/$id" > "$output"
        if grep -q '"status":"completed"' "$output"; then
            return 0
        fi
        if grep -Eq '"status":"(failed|recovery_required)"' "$output"; then
            break
        fi
        sleep 1
    done
    cat "$output" >&2
    return 1
}
power_job() {
    local guest=$1 action=$2 state=$3 operation
    operation=$(< /proc/sys/kernel/random/uuid)
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "$(printf '{"id":"%s","confirmed":true}' "$operation")" \
        "$origin/api/v1/vms/$guest/$action" > "$temp/power-accepted" || return 1
    wait_job "$operation" "$temp/power-job" || return 1
    grep -Fq "\"result\":{\"id\":\"$guest\",\"state\":\"$state\"}" "$temp/power-job"
}
if [[ -f /usr/lib/bbhyper/bbh-ci-lxc ]]; then
    source /usr/lib/bbhyper/bbh-ci-lxc
    test_installed_lxc
fi
wait_job "$vm" "$temp/job"
grep -q "\"result\":{\"id\":\"$vm\",\"state\":\"$expected\"}" "$temp/job"
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/with-vm"
grep -q "\"externalId\":\"$vm\"" "$temp/with-vm"
test -f "/etc/bbhyper/vms/$vm.json"

# Only the disposable virtio disk explicitly attached by iso_install_smoke.sh.
ci_disk=/dev/disk/by-id/virtio-bbh-ci-local
if [[ -b $ci_disk ]]; then
    if [[ ! -e /sys/class/net/bbh-mgmt ]]; then
        journalctl --boot -u bbh-agent.service --no-pager > "$temp/ci-agent.log"
        if grep -F 'no port named bbh-mgmt' "$temp/ci-agent.log"; then
            exit 1
        fi
    fi
    test -x /usr/lib/systemd/system-generators/bbh-local-datastores
    storage_url="$origin/api/v1/hosts/$host/storage/local-datastores"
    storage_id=$(< /proc/sys/kernel/random/uuid)
    request -b "$cookiejar" "$storage_url" > "$temp/storage-inventory"
    python3 - "$temp/storage-inventory" "$ci_disk" "$storage_id" > "$temp/storage-create" <<'PY'
import json
import os
import sys

with open(sys.argv[1]) as source:
    disk, = (d for d in json.load(source)["disks"] if d["device"] == os.path.realpath(sys.argv[2]))
if disk.get("blocked") or disk.get("serial") != "bbh-ci-local" or disk["sizeBytes"] != 1 << 30:
    raise SystemExit("Unexpected CI datastore disk")
print(json.dumps(dict(id=sys.argv[3], name="CiStore", confirmation="CiStore",
                      disk={key: disk[key] for key in ("id", "revision")})))
PY
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$temp/storage-create" "$storage_url" > "$temp/storage-accepted"
    if ! wait_job "$storage_id" "$temp/storage-job"; then
        lsblk -f "$ci_disk" >&2 || true
        journalctl --boot --no-pager -u bbh-agent.service --grep 'local datastore' -n 12 >&2 || true
        journalctl --boot --no-pager -u bbh-local-datastore-check@CiStore.service \
            -u "$(systemd-escape --path --suffix=mount /mnt/bbhyper-backup-volumes/CiStore)" -n 20 >&2 || true
        exit 1
    fi
    test "$(blkid -p -s TYPE -o value "$ci_disk")" = ext4
    test "$(blkid -p -s UUID -o value "$ci_disk")" = "$storage_id"
    test "$(findmnt -rn -o MAJ:MIN -M /mnt/bbhyper-backup-volumes/CiStore)" = "$(lsblk -dnro MAJ:MIN "$ci_disk")"
    # Only the disposable virtio fixture is eligible for this destructive test.
    test "$(lsblk -dno SERIAL "$ci_disk")" = bbh-ci-local
    for target_fs in xfs ext4; do
        original=$storage_id
        detach_id=$(< /proc/sys/kernel/random/uuid)
        request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
          --data-binary "{\"id\":\"$detach_id\",\"name\":\"CiStore\",\"confirmation\":\"CiStore\",\"detachId\":\"$original\"}" "$storage_url" > "$temp/storage-detached"
        wait_job "$detach_id" "$temp/storage-job"
        storage_id=$(< /proc/sys/kernel/random/uuid)
        request -b "$cookiejar" "$storage_url" > "$temp/storage-inventory"
        python3 - "$temp/storage-inventory" "$ci_disk" "$original" "$storage_id" "$target_fs" > "$temp/storage-format" <<'PY'
import json, os, sys
with open(sys.argv[1]) as file:
    inventory = json.load(file)
dev = os.path.realpath(sys.argv[2])
disk, = (d for d in inventory["disks"] if d["device"] == dev)
old, = (d for d in inventory["importable"] if d["device"] == dev and d["uuid"] == sys.argv[3])
assert disk["serial"] == "bbh-ci-local" and disk["sizeBytes"] == 1 << 30 and inventory["xfsFormat"]
assert not old.get("parent") and old["reformatDisk"]["id"] == disk["id"]
print(json.dumps(dict(id=sys.argv[4], name="CiStore", disk=old["reformatDisk"], replaceId=old["uuid"],
                      replaceType=old["type"], format=sys.argv[5], confirmation="SLET "+old["uuid"]+" CiStore "+sys.argv[5])))
PY
        request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
          --data-binary "@$temp/storage-format" "$storage_url" > "$temp/storage-accepted"
        wait_job "$storage_id" "$temp/storage-job"
        test "$(blkid -p -s TYPE -o value "$ci_disk")" = "$target_fs"
        test "$(blkid -p -s UUID -o value "$ci_disk")" = "$storage_id"
        test "$(findmnt -rn -o MAJ:MIN -M /mnt/bbhyper-backup-volumes/CiStore)" = "$(lsblk -dnro MAJ:MIN "$ci_disk")"
        echo "BBHYPER_REFORMAT_OK $target_fs"
    done
    echo BBHYPER_LOCAL_DATASTORE_OK
fi

support_url="$origin/api/v1/hosts/$host/support-bundle"
request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -X POST \
    -D "$temp/support-headers" -o "$temp/support.zip" "$support_url"
grep -Fiq 'content-type: application/zip' "$temp/support-headers"
grep -Fiq "filename=\"BBHyper-support-$host.zip\"" "$temp/support-headers"
python3 - "$temp/support.zip" "$host" "$vm" "$expected" <<'PY'
import json
import sys
import zipfile

path, host, vm, state = sys.argv[1:]
with zipfile.ZipFile(path) as archive:
    assert sorted(archive.namelist()) == ["host.json", "manifest.json", "resources.json", "timeline.json"]
    assert json.loads(archive.read("host.json"))["id"] == host
    resources = json.loads(archive.read("resources.json"))
    assert any(resource.get("vmId") == vm and resource["state"] == state for resource in resources)
    events = json.loads(archive.read("timeline.json"))
    assert any(event.get("vmId") == vm and event["jobId"] == vm and event["kind"] == "vm.create"
               and event["status"] == "completed" for event in events)
    for member in archive.namelist():
        body = archive.read(member)
        assert b"bbhyper-ci" not in body and b"127.0.0.1" not in body and b"CI VM" not in body
PY
echo BBHYPER_SUPPORT_BUNDLE_OK

# Seed a local probe and a synthetic catalog row inside the offline test appliance.
probe=/usr/lib/bbhyper/bbh-ci-guest.iso
digest=$(sha256sum "$probe")
digest=${digest%% *}
probe_name=ubuntu-24.04.99-live-server-amd64.iso
image_id=$(printf '%s\n%s\n%s' ubuntu-24.04 "$probe_name" "$digest" | sha256sum)
image_id=${image_id%% *}
store=/var/lib/bbhyper/content/iso
cache="$store/.catalog"
cache_probe=/usr/lib/bbhyper/bbh-ci-media
seed_owned_iso() {
    BBHYPER_CI_ISO_STORE="$store" BBHYPER_CI_ISO_PROBE="$probe" "$cache_probe" -test.run '^TestInstalledCacheProbe$' -test.v
}
if [[ -x $cache_probe ]]; then
    seed_owned_iso
else
    install -d -m 0755 "$cache"
    install -m 0644 "$probe" "$cache/$digest.iso"
fi
runuser -u postgres -- psql --no-password --set=ON_ERROR_STOP=1 --dbname=bbhyper \
    --set=image_id="$image_id" --set=digest="$digest" --set=filename="$probe_name" <<'SQL'
INSERT INTO os_catalog_sources (id, verified_at) VALUES ('ubuntu-24.04', now());
INSERT INTO os_catalog_images (id, source_id, image)
VALUES (:'image_id', 'ubuntu-24.04', jsonb_build_object(
  'id', :'image_id', 'sourceId', 'ubuntu-24.04', 'product', 'Ubuntu Server',
  'version', '24.04.99', 'architecture', 'amd64', 'filename', :'filename',
  'url', 'https://releases.ubuntu.com/noble/' || :'filename', 'sha256', :'digest',
  'signer', '843938DF228D22F7B3742BC0D94AA3F0EFE21092', 'standardUntil', '2029-05')
);
SQL
catalog_vm=5d109c94-f00c-4c85-8e27-23f50d752d5b
if [[ $start == true ]]; then
    dropin="/run/systemd/system/bbhyper-vm@$catalog_vm.service.d"
    install -d "$dropin"
    printf '[Service]\nInaccessiblePaths=/dev/kvm\n' > "$dropin/60-test-software-acceleration.conf"
    systemctl daemon-reload
fi
systemctl is-enabled --quiet openvswitch-switch.service
systemctl is-active --quiet ovs-vswitchd.service
test -c /dev/net/tun
port_group=86064ae3-f0a0-45aa-ba9c-9a7a4be15335
port_group_url="$origin/api/v1/hosts/$host/network/port-groups"
printf '{"id":"%s","vlan":203,"name":"Testnet"}' "$port_group" > "$temp/port-group"
network_request() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' "$@"
}
network_request --data-binary "@$temp/port-group" "$port_group_url/preview" > "$temp/network-preview"
test ! -e /etc/bbhyper/networks/203.json
token=$(sed -n 's/.*"previewToken":"\([A-Za-z0-9_-]*\)".*/\1/p' "$temp/network-preview")
test -n "$token"
printf '{"id":"%s","vlan":203,"name":"Testnet","switch":"bbhyper-sw0","previewToken":"%s"}' "$port_group" "$token" > "$temp/network-apply"
printf '{"id":"%s","vlan":203,"name":"Changed","switch":"bbhyper-sw0","previewToken":"%s"}' "$port_group" "$token" > "$temp/network-invalid"
test "$(network_request --no-fail -o "$temp/network-rejected" -w '%{http_code}' \
    --data-binary "@$temp/network-invalid" "$port_group_url")" = 409
grep -q '"code":"port_group_preview_required"' "$temp/network-rejected"
test ! -e /etc/bbhyper/networks/203.json
network_request --data-binary "@$temp/network-apply" "$port_group_url" > "$temp/network-accepted"
network_request --data-binary "@$temp/network-apply" "$port_group_url" > "$temp/network-replay"
wait_job "$port_group" "$temp/network-job"
grep -q '"kind":"network.portgroup.create"' "$temp/network-job"
network_result=$(sed -n 's/.*"result":\({[^}]*}\).*/\1/p' "$temp/network-job")
grep -q '"vlan":203' <<< "$network_result"
grep -q '"name":"Testnet"' <<< "$network_result"
grep -q '"switch":"bbhyper-sw0"' <<< "$network_result"
if grep -q 'previewToken' "$temp/network-job"; then
    echo "The port group preview token leaked into the public job" >&2
    exit 1
fi
for ((waited=0; waited<20; waited++)); do
    request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/with-networks"
    if grep -q '"vlan":203,"name":"Testnet"' "$temp/with-networks"; then
        break
    fi
    sleep 1
done
grep -q '"vlan":203,"name":"Testnet"' "$temp/with-networks"
echo BBHYPER_PORT_GROUP_API_OK
for ((waited=0; waited<30; waited++)); do
    request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/with-sharing"
    if grep -Fq '"internetSharing":true' "$temp/with-sharing"; then break; fi
    sleep 1
done
sharing_vlan=$(python3 - "$temp/with-sharing" "$host" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    host, = [item for item in json.load(source)["hosts"] if item["id"] == sys.argv[2]]
group, = [item for item in host["capabilities"]["portGroups"] if item.get("internetSharing")]
assert group["name"] == "Internet sharing (NAT)"
assert 1 < group["vlan"] <= 4094
print(group["vlan"])
PY
)
test -x /usr/bin/slirp4netns
test -s /run/bbhyper-guest-internet/ready
sharing_port=$(ovs-vsctl --timeout=3 --data=bare --no-headings --columns=name find Port external_ids:bbhyper-vm=guest-internet)
test "$(ovs-vsctl --timeout=3 get Port "$sharing_port" tag)" = "$sharing_vlan"
echo BBHYPER_INSTALLED_GUEST_INTERNET_READY
if [[ -f /usr/lib/bbhyper/bbh-ci-hotplug ]]; then
    test "$start" = true
    ( set -E; . /usr/lib/bbhyper/bbh-ci-hotplug )
fi

uplink_mac=52:54:00:bb:06:62
uplink_iface=$(grep -lFx "$uplink_mac" /sys/class/net/*/address)
uplink_iface=${uplink_iface%/address}
uplink_iface=${uplink_iface##*/}
test -e "/sys/class/net/$uplink_iface/device"
uplink_url="$origin/api/v1/hosts/$host/network/uplinks"
uplink_id=047b7073-93ea-4cdd-95e3-e766999404db
uplink_query=$(printf '{"id":"%s","interface":"%s","vlans":[203]}' "$uplink_id" "$uplink_iface")
ip address add 192.0.2.10/32 dev "$uplink_iface"
network_request "$uplink_url" > "$temp/uplink-protected-list"
python3 - "$temp/uplink-protected-list" "$uplink_mac" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    port, = [item for item in json.load(source) if item["device"]["mac"] == sys.argv[2]]
assert port["blocked"] == "uplink_protected"
PY
test "$(network_request --no-fail -o "$temp/uplink-protected" -w '%{http_code}' \
    --data-binary "$uplink_query" "$uplink_url/preview")" = 409
grep -q '"code":"uplink_protected"' "$temp/uplink-protected"
ip address del 192.0.2.10/32 dev "$uplink_iface"

uplink_plan=$(network_request --data-binary "$uplink_query" "$uplink_url/preview")
printf '{"id":"%s",%s' "$uplink_id" "${uplink_plan#\{}" > "$temp/uplink-apply"
sed 's/"vlan":203/"vlan":204/' "$temp/uplink-apply" > "$temp/uplink-tampered"
test "$(network_request --no-fail -o "$temp/uplink-rejected" -w '%{http_code}' \
    --data-binary "@$temp/uplink-tampered" "$uplink_url")" = 409
grep -q '"code":"uplink_preview_required"' "$temp/uplink-rejected"
uplink_port_record=$(ovs-vsctl --timeout=3 --if-exists get Port "$uplink_iface" _uuid)
test -z "$uplink_port_record"
network_request --data-binary "@$temp/uplink-apply" "$uplink_url" > "$temp/uplink-accepted"
network_request --data-binary "@$temp/uplink-apply" "$uplink_url" > "$temp/uplink-replay"
wait_job "$uplink_id" "$temp/uplink-job"
grep -q '"kind":"network.uplink.change"' "$temp/uplink-job"
if grep -q 'previewToken' "$temp/uplink-job"; then
    echo "The uplink preview token leaked into the public job" >&2
    exit 1
fi
test "$(( $(< "/sys/class/net/$uplink_iface/flags") & 1 ))" = 1
ip link set dev "$uplink_iface" down
test "$(( $(< "/sys/class/net/$uplink_iface/flags") & 1 ))" = 0
ip address add 192.0.2.10/32 dev "$uplink_iface"
systemctl restart bbh-agent.service
test "$(( $(< "/sys/class/net/$uplink_iface/flags") & 1 ))" = 0
ip address del 192.0.2.10/32 dev "$uplink_iface"
systemctl restart bbh-agent.service
test "$(( $(< "/sys/class/net/$uplink_iface/flags") & 1 ))" = 1
network_request "$uplink_url" > "$temp/uplink-active"
python3 - "$temp/uplink-active" "$uplink_mac" "$uplink_id" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    port, = [item for item in json.load(source) if item["device"]["mac"] == sys.argv[2]]
assert "blocked" not in port
assert port["binding"]["operation"] == sys.argv[3]
assert [group["vlan"] for group in port["binding"]["groups"]] == [203]
PY
echo BBHYPER_GUEST_UPLINK_RESTORED_ON_AGENT_START
assert_host_lan_default() {
    request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/lan-inventory"
    python3 - "$temp/lan-inventory" "$host" "$1" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    host, = (item for item in json.load(source)["hosts"] if item["id"] == sys.argv[2])
expected = int(sys.argv[3])
actual = host["capabilities"].get("defaultLANVlan", 0)
assert actual == expected, f"Inventory has default LAN {actual}, expected {expected}"
PY
}

lan_uplink_id=0b154bac-d5f8-4efb-8a8e-bbfb58e5f876
lan_plan=$(network_request --data-binary \
    "$(printf '{"id":"%s","interface":"%s","vlans":[203],"untagged":true,"lanDefault":true}' "$lan_uplink_id" "$uplink_iface")" "$uplink_url/preview")
printf '{"id":"%s",%s' "$lan_uplink_id" "${lan_plan#\{}" > "$temp/uplink-lan"
network_request --data-binary "@$temp/uplink-lan" "$uplink_url" > "$temp/uplink-lan-accepted"
wait_job "$lan_uplink_id" "$temp/uplink-lan-job"
test "$(ovs-vsctl --timeout=3 get Port "$uplink_iface" vlan_mode tag trunks)" = "$(printf 'access\n203\n[]')"
assert_host_lan_default 203
(
    trap 'ovs-vsctl --timeout=3 --if-exists del-port bbh-ci-lan; ip netns del bbh-ci-lan' EXIT
    ip netns add bbh-ci-lan
    ip link add bbh-ci-lan type veth peer name bbh-ci-client netns bbh-ci-lan
    ovs-vsctl --timeout=3 add-port bbhyper-sw0 bbh-ci-lan tag=203 vlan_mode=access
    ip link set bbh-ci-lan up
    ip -n bbh-ci-lan link set bbh-ci-client up
    ip netns exec bbh-ci-lan dhcpcd -4 -1 -L -t 25 -c /bin/true bbh-ci-client
    ip -n bbh-ci-lan -o -4 addr show dev bbh-ci-client | grep -Eq 'inet 192\.0\.2\.[0-9]+/24'
    ip netns exec bbh-ci-lan ping -n -W 2 -c 1 192.0.2.2
)
echo BBHYPER_GUEST_LAN_ROUTER_DHCP_OK

remove_uplink_id=20db22c0-d8e1-427d-9f48-30135e9d8dbb
remove_uplink_plan=$(network_request --data-binary \
    "$(printf '{"id":"%s","interface":"%s","remove":true}' "$remove_uplink_id" "$uplink_iface")" "$uplink_url/preview")
printf '{"id":"%s",%s' "$remove_uplink_id" "${remove_uplink_plan#\{}" > "$temp/uplink-remove"
network_request --data-binary "@$temp/uplink-remove" "$uplink_url" > "$temp/uplink-remove-accepted"
wait_job "$remove_uplink_id" "$temp/uplink-remove-job"
uplink_port_record=$(ovs-vsctl --timeout=3 --if-exists get Port "$uplink_iface" _uuid)
test -z "$uplink_port_record"
assert_host_lan_default 0
echo BBHYPER_GUEST_LAN_INVENTORY_REFRESH_OK
echo BBHYPER_GUEST_UPLINK_API_OK

printf '{"id":"%s","name":"CI catalogue VM","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":%s,"catalogImageId":"%s","networkVlan":203}' \
    "$catalog_vm" "$start" "$image_id" > "$temp/catalog-vm"
create "$temp/catalog-vm" > "$temp/catalog-accepted"
wait_job "$catalog_vm" "$temp/catalog-job"
grep -q "\"result\":{\"id\":\"$catalog_vm\",\"state\":\"$expected\"}" "$temp/catalog-job"
grep -q '"reused":true' "$temp/catalog-job"
grep -q '"policy":"TEMPORARY"' "$temp/catalog-job"
grep -q '"isoTemporary": true' "/etc/bbhyper/vms/$catalog_vm.json"
if [[ $start == true ]]; then
    vm_runner=$(systemctl show -p MainPID --value "bbhyper-vm@$catalog_vm.service")
    ps --ppid "$vm_runner" -o args= > "$temp/catalog-process"
    grep -Fq ' -accel tcg ' "$temp/catalog-process"
    echo BBHYPER_CATALOG_VM_SOFTWARE_BOOT_OK
fi
grep -q '"networkVlan": 203' "/etc/bbhyper/vms/$catalog_vm.json"
grep -Eq '"networkGeneration": "[0-9a-f]{64}"' "/etc/bbhyper/vms/$catalog_vm.json"
grep -q "\"isoSha256\": \"$digest\"" "/etc/bbhyper/vms/$catalog_vm.json"
if [[ $start == true ]]; then
    port=$(ovs-vsctl --timeout=3 --data=bare --no-headings --columns=name find Port "external_ids:bbhyper-vm=$catalog_vm")
    test "$(ovs-vsctl --timeout=3 get Port "$port" tag)" = 203

    analyzer_vm=$(< /proc/sys/kernel/random/uuid)
    mirror_id=$(< /proc/sys/kernel/random/uuid)
    mirrors_url="$origin/api/v1/hosts/$host/network/mirrors"
    printf '{"id":"%s","name":"CI mirror analyzer","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":true,"networkVlan":203}' \
        "$analyzer_vm" > "$temp/mirror-vm"
    create "$temp/mirror-vm" > "$temp/mirror-vm-accepted"
    wait_job "$analyzer_vm" "$temp/mirror-vm-job"
    for ((waited=0; waited<45; waited++)); do
        request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/mirror-inventory"
        if python3 - "$temp/mirror-inventory" "$catalog_vm" "$analyzer_vm" <<'PY'
import json
import sys

with open(sys.argv[1]) as source:
    live = {row["externalId"] for row in json.load(source)["resources"]
            if row["kind"] == "vm" and row["status"] == "running" and not row.get("stale")}
sys.exit(not set(sys.argv[2:]).issubset(live))
PY
        then break; fi
        sleep 1
    done
    test "$waited" -lt 45
    mirror_request=$(printf '{"id":"%s","sourceVM":"%s","sourceSlot":0,"analyzerVM":"%s","analyzerSlot":0}' \
        "$mirror_id" "$catalog_vm" "$analyzer_vm")
    network_request --data-binary "$mirror_request" "$mirrors_url/preview" > "$temp/mirror-plan"
    sed 's/"sourceVlan":203/"sourceVlan":204/' "$temp/mirror-plan" > "$temp/mirror-tampered"
    test "$(network_request --no-fail -o "$temp/mirror-rejected" -w '%{http_code}' \
        --data-binary "@$temp/mirror-tampered" "$mirrors_url")" = 409
    grep -Fq '"code":"port_mirror_preview_required"' "$temp/mirror-rejected"
    network_request --data-binary "@$temp/mirror-plan" "$mirrors_url"
    network_request --data-binary "@$temp/mirror-plan" "$mirrors_url"
    test "$(ovs-vsctl --timeout=3 get Mirror "bbh-mirror-$mirror_id" select_vlan)" = '[203]'
    network_request "$mirrors_url" | grep -Fq "\"id\":\"$mirror_id\""
    network_request --data-binary '{}' "$mirrors_url/$mirror_id/stop"
    test "$(network_request "$mirrors_url")" = '[]'
    test "$(network_request --no-fail -o "$temp/mirror-replay-stopped" -w '%{http_code}' \
        --data-binary "@$temp/mirror-plan" "$mirrors_url")" = 409
    grep -Fq '"code":"port_mirror_stopped"' "$temp/mirror-replay-stopped"
    test "$(runuser -u postgres -- psql --no-password --dbname=bbhyper -Atc \
        "SELECT count(DISTINCT action) FROM audit_logs WHERE subject_id='$mirror_id' AND result='confirmed' AND action IN ('network.mirror.start','network.mirror.stop')")" = 2
    test "$(runuser -u postgres -- psql --no-password --dbname=bbhyper -Atc \
        "SELECT count(*) FROM audit_logs WHERE subject_id='$mirror_id' AND action='network.mirror.start' AND result='denied'")" = 1

    power_job "$analyzer_vm" force-stop stopped
    analyzer_revision=$(request -b "$cookiejar" "$origin/api/v1/inventory" | python3 -c \
        'import json,sys; print(next(r["configurationRevision"] for r in json.load(sys.stdin)["resources"] if r["externalId"] == sys.argv[1]))' "$analyzer_vm")
    delete_analyzer=$(< /proc/sys/kernel/random/uuid)
    network_request -X DELETE --data-binary "$(printf '{"id":"%s","revision":"%s","confirmName":"CI mirror analyzer","diskPolicy":"delete"}' \
        "$delete_analyzer" "$analyzer_revision")" "$origin/api/v1/vms/$analyzer_vm" > "$temp/mirror-vm-delete"
    wait_job "$delete_analyzer" "$temp/mirror-vm-deleted"
    echo BBHYPER_PORT_MIRROR_MANAGEMENT_OK
fi

apply_network_change() {
    local id=$1 payload=$2 response
    response=$(network_request --data-binary "$payload" "$port_group_url/preview")
    printf '{"id":"%s",%s' "$id" "${response#\{}" > "$temp/network-change"
    network_request --data-binary "@$temp/network-change" "$port_group_url" > "$temp/change-accepted"
    wait_job "$id" "$temp/change-job"
}
rename_group=abec6252-13bc-4b54-a452-1cc1240b64a4
apply_network_change "$rename_group" "$(printf '{"id":"%s","vlan":203,"action":"rename","name":"Renamed Testnet"}' "$rename_group")"
grep -q '"kind":"network.portgroup.rename"' "$temp/change-job"
grep -q '"previousName":"Testnet"' "$temp/change-job"
busy_group=7174d59c-cb49-4112-8bda-8ddeef42ae04
test "$(network_request --no-fail -o "$temp/network-in-use" -w '%{http_code}' \
    --data-binary "$(printf '{"id":"%s","vlan":203,"action":"remove"}' "$busy_group")" "$port_group_url/preview")" = 409
grep -q '"code":"port_group_in_use"' "$temp/network-in-use"

unused_group=a2d24d5e-a98e-41c5-9966-6b59ad8f98dd
apply_network_change "$unused_group" "$(printf '{"id":"%s","vlan":207,"name":"Temporary net"}' "$unused_group")"
test -f /etc/bbhyper/networks/207.json
removed_group=589eb4a3-3cf1-4de7-b126-cd75d72dc1d2
apply_network_change "$removed_group" "$(printf '{"id":"%s","vlan":207,"action":"remove"}' "$removed_group")"
grep -q '"kind":"network.portgroup.remove"' "$temp/change-job"
test ! -e /etc/bbhyper/networks/207.json
echo BBHYPER_PORT_GROUP_LIFECYCLE_API_OK

# Exercise the real network-agent service and its systemd sandbox on the appliance.
ip link add bbh-ci-underlay type dummy
# The fixture needs a local route to the peer. Keep it out of management IP discovery.
ip addr add 192.0.2.1/30 scope link dev bbh-ci-underlay
ip link set dev bbh-ci-underlay mtu 1600 up
test "$(/usr/lib/bbhyper/bbhyper-init --address)" != 192.0.2.1
local_agent=/etc/bbhyper-agent
agent_id=$(<"$local_agent/agent-id")
agent_token=$(<"$local_agent/token")
vxlan_id=72304d91-f0b6-46ce-a277-ab0841a944ba
agent_request() {
    curl --silent --show-error --fail-with-body --max-time 20 \
        --cacert "$local_agent/tls.crt" --cert "$credentials/controller/tls.crt" --key "$credentials/controller/tls.key" \
        -H "Authorization: Bearer $agent_token" -H "X-BBHyper-Agent-ID: $agent_id" \
        "$@"
}
agent_request https://127.0.0.1:9450/v1/inventory > "$temp/vxlan-inventory"
grep -q '"vxlanManagement":true' "$temp/vxlan-inventory"
grep -q '"vxlanMonitoring":true' "$temp/vxlan-inventory"
vxlan_agent_url="https://127.0.0.1:9450/v1/network/vxlan/$vxlan_id"
printf '{"vlan":203,"desired":{"vni":74203,"local":"192.0.2.1","peer":"192.0.2.2"}}' > "$temp/vxlan-preview"
agent_request -X PUT -H 'Content-Type: application/json' --data-binary "@$temp/vxlan-preview" "$vxlan_agent_url/preview" > "$temp/vxlan-plan"
grep -q '"interface":"bbh-ci-underlay","mtu":1600' "$temp/vxlan-plan"
sed 's/,"underlay":{[^}]*}//' "$temp/vxlan-plan" > "$temp/vxlan-apply"
agent_request -X PUT -H 'Content-Type: application/json' --data-binary "@$temp/vxlan-apply" "$vxlan_agent_url" > "$temp/vxlan-rollback"
test "$(ovs-vsctl --timeout=3 get Port bbx203 tag)" = 203
agent_request -X PUT -H 'Content-Type: application/json' --data-binary '{"vlan":203}' "$vxlan_agent_url/status" > "$temp/vxlan-status"
grep -q '"state":"ready"' "$temp/vxlan-status"
grep -q '"interface":"bbh-ci-underlay","mtu":1600' "$temp/vxlan-status"
agent_request -X PUT -H 'Content-Type: application/json' --data-binary "@$temp/vxlan-rollback" "$vxlan_agent_url" > "$temp/vxlan-restored"
test -z "$(ovs-vsctl --timeout=3 --if-exists get Port bbx203 name)"
agent_request -X PUT -H 'Content-Type: application/json' --data-binary '{"vlan":203}' "$vxlan_agent_url/status" > "$temp/vxlan-status"
grep -q '"state":"absent"' "$temp/vxlan-status"
ip link del bbh-ci-underlay
unset agent_token
echo BBHYPER_VXLAN_AGENT_API_OK

console_probe=/usr/lib/bbhyper/bbh-ci-console
if [[ -x $console_probe ]]; then
    console_cookie() {
        local role=$1 cookie
        openssl rand -out "$temp/console-session" 32
        # Match Go's base64url alphabet and store only a digest in the database.
        cookie=$(openssl base64 -A < "$temp/console-session" | tr '+/' '-_' | tr -d '=')
        local session_digest
        session_digest=$(sha256sum "$temp/console-session")
        session_digest=${session_digest%% *}
        runuser -u postgres -- psql --no-password --quiet --set=ON_ERROR_STOP=1 --dbname=bbhyper \
            --set=role="$role" --set=digest="$session_digest" <<'SQL'
WITH created AS (
    INSERT INTO users (organization_id, email, password_hash)
    SELECT organization_id, :'role' || '@example.test', password_hash FROM users WHERE username='bbhyper-ci'
    RETURNING id, organization_id
), assigned AS (
    INSERT INTO role_assignments (user_id, role_id, scope_kind, scope_id)
    SELECT id, :'role', 'organization', organization_id FROM created
)
INSERT INTO sessions (token_digest, user_id, expires_at)
SELECT decode(:'digest', 'hex'), id, now()+interval '8 minutes' FROM created;
SQL
        rm -- "$temp/console-session"
        printf '__Host-bbhyper-session=%s' "$cookie"
    }

    support_cookie=$(console_cookie support-technician)
    readonly_cookie=$(console_cookie read-only)
    host_admin_cookie=$(console_cookie super-admin)
    BBHYPER_CI_HOST_CONSOLE_COOKIE="$host_admin_cookie" BBHYPER_CI_SUPPORT_COOKIE="$support_cookie" \
        BBHYPER_CI_READONLY_COOKIE="$readonly_cookie" BBHYPER_CI_HOST_CONSOLE_URL="$origin/api/v1/hosts/$host/console" \
        BBHYPER_CI_CONSOLE_ORIGIN="$origin" BBHYPER_CI_CONSOLE_CERT="$credentials/tls.crt" \
        "$console_probe" -test.v -test.run '^TestInstalledHostConsole$'
    host_console_audit() {
        runuser -u postgres -- psql --no-password --tuples-only --no-align --set=ON_ERROR_STOP=1 \
            --dbname=bbhyper --command="SELECT count(*) FROM audit_logs WHERE subject_id='$host' AND action IN ('host.console.open','host.console.close') AND result='success'"
    }
    for ((waited=0; waited<20; waited++)); do
        if [[ $(host_console_audit) == 2 ]] &&
            [[ -z $(systemctl --no-pager --plain --no-legend list-units --state=running 'bbhyper-host-console@*.service') ]]; then
            break
        fi
        sleep .25
    done
    test "$waited" -lt 20
    echo BBHYPER_HOST_ROOT_CONSOLE_OK
fi
if [[ -x $console_probe && $start == true ]]; then
    console_vm=cdd5ba1b-c08e-41fa-9d62-970ac2575268
    printf '{"id":"%s","name":"CI serial console VM","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":true,"catalogImageId":"%s"}' \
        "$console_vm" "$image_id" > "$temp/console-vm"
    create "$temp/console-vm" > "$temp/console-accepted"
    wait_job "$console_vm" "$temp/console-job"
    grep -q "\"result\":{\"id\":\"$console_vm\",\"state\":\"running\"}" "$temp/console-job"

    BBHYPER_CI_SUPPORT_COOKIE="$support_cookie" BBHYPER_CI_READONLY_COOKIE="$readonly_cookie" \
        BBHYPER_CI_CONSOLE_URL="$origin/api/v1/hosts/$host/vms/$console_vm/serial-console" \
        BBHYPER_CI_CONSOLE_ORIGIN="$origin" BBHYPER_CI_CONSOLE_CERT="$credentials/tls.crt" \
        "$console_probe" -test.v -test.run '^TestInstalledSerialConsole$'
    test "$(runuser -u postgres -- psql --no-password --tuples-only --no-align --set=ON_ERROR_STOP=1 \
        --dbname=bbhyper --command="SELECT count(*) FROM audit_logs WHERE subject_id='$console_vm' AND action='vm.console.open'")" -ge 2
    console_eject=69349fe0-a8cc-49d5-9278-058875278043
    network_request --data-binary "$(printf '{"id":"%s","confirmed":true,"media":{"name":"%s","sha256":"%s","temporary":true}}' \
        "$console_eject" "$probe_name" "$digest")" "$origin/api/v1/hosts/$host/vms/$console_vm/finish-installation" > "$temp/console-eject"
    wait_job "$console_eject" "$temp/console-eject-job"
    systemctl stop "bbhyper-vm@$console_vm.service"
    echo BBHYPER_SERIAL_CONSOLE_OK

    graphical_media=/usr/lib/bbhyper/bbh-ci-graphical.iso
    if [[ -f $graphical_media ]]; then
        graphical_vm=e04a7f10-c0ec-4fc7-a974-fe2e82926382
        install -m 0644 -- "$graphical_media" "$store/bbh-ci-graphical.iso"
        printf '{"id":"%s","name":"CI graphical console VM","vcpus":1,"memoryMiB":384,"diskGiB":1,"start":true,"iso":"bbh-ci-graphical.iso"}' \
            "$graphical_vm" > "$temp/graphical-vm"
        create "$temp/graphical-vm" > "$temp/graphical-accepted"
        wait_job "$graphical_vm" "$temp/graphical-job"
        grep -q "\"result\":{\"id\":\"$graphical_vm\",\"state\":\"running\"}" "$temp/graphical-job"
        if BBHYPER_CI_SUPPORT_COOKIE="$support_cookie" BBHYPER_CI_READONLY_COOKIE="$readonly_cookie" \
            BBHYPER_CI_GRAPHICAL_CONSOLE_VM="$origin/api/v1/hosts/$host/vms/$graphical_vm" \
            BBHYPER_CI_CONSOLE_ORIGIN="$origin" BBHYPER_CI_CONSOLE_CERT="$credentials/tls.crt" \
            "$console_probe" -test.v -test.run '^TestInstalledGraphicalConsole$' > "$temp/graphical-console.log" 2>&1; then
            echo BBHYPER_GRAPHICAL_CONSOLE_OK
            if power_job "$graphical_vm" shutdown stopped; then
                echo BBHYPER_VM_GRACEFUL_SHUTDOWN_OK
            else
                echo 'BBHYPER_GRAPHICAL_TEST: guest shutdown did not reach stopped' >&2
                graphical_failure=1
            fi
        else
            graphical_failure=1
            sed 's/^/BBHYPER_GRAPHICAL_TEST: /' "$temp/graphical-console.log" >&2
            guest_boot_diagnostics "$graphical_vm" >&2 || true
            journalctl --boot --unit "bbhyper-vm@$graphical_vm.service" --no-pager --lines 24 |
                sed 's/^/BBHYPER_GRAPHICAL_TEST: /' >&2
        fi
        systemctl stop "bbhyper-vm@$graphical_vm.service"
    fi
    unset support_cookie readonly_cookie
fi

if [[ -x $cache_probe ]]; then
    shared_vm=b3f2a9fb-b916-47a3-bd87-e9ea200d66a4
    printf '{"id":"%s","name":"CI second catalogue VM","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":false,"catalogImageId":"%s"}' \
        "$shared_vm" "$image_id" > "$temp/shared-vm"
    create "$temp/shared-vm" > "$temp/shared-accepted"
    wait_job "$shared_vm" "$temp/shared-job"
    grep -q "\"result\":{\"id\":\"$shared_vm\",\"state\":\"stopped\"}" "$temp/shared-job"
    identity=$(sed -n 's/^.*"isoCacheId": "\([a-f0-9-]*\)".*/\1/p' "/etc/bbhyper/vms/$catalog_vm.json")
    test "${#identity}" -eq 36
    grep -q "\"isoCacheId\": \"$identity\"" "/etc/bbhyper/vms/$shared_vm.json"
fi

restart_manager() {
    systemctl restart bbh-manager.service
    for ((waited=0; waited<30; waited++)); do
        if request "$origin/health/ready" >/dev/null 2>&1; then
            return 0
        fi
        sleep 1
    done
    return 1
}
restart_manager
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/restarted"
grep -q '"endpoint":"https://127.0.0.1:9450"' "$temp/restarted"
request -b "$cookiejar" "$origin/api/v1/jobs/$vm" > "$temp/recovered"
grep -q "\"result\":{\"id\":\"$vm\",\"state\":\"$expected\"}" "$temp/recovered"
grep -q '"events":\[{"status":"queued"' "$temp/recovered"
if [[ $start == true ]]; then
    /usr/lib/bbhyper/bbhyper-compute status "$vm" | grep -q '"running":true'
    /usr/lib/bbhyper/bbhyper-compute status "$catalog_vm" | grep -q '"running":true'
fi
printf '\nBBHYPER_VM_JOB_OK state=%s\n' "$expected"
printf 'BBHYPER_CATALOG_VM_OK state=%s\n' "$expected"

eject_job=e4bfeb57-ed7c-4ebe-9ddd-e0678d8a2c6e
eject_api="$origin/api/v1/hosts/$host/vms/$catalog_vm/finish-installation"
eject_request() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$temp/eject" "$1"
}
printf '{"id":"%s","confirmed":%s,"media":{"name":"%s","sha256":"%s","temporary":true}}' \
    "$eject_job" false "$probe_name" "$digest" > "$temp/eject"
if eject_request "$eject_api" > /dev/null 2>&1; then
    echo "Installation confirmation was accepted without consent" >&2
    exit 1
fi

guest_unit="bbhyper-vm@$catalog_vm.service"
guest_has_iso_open() {
    local proc fd file
    for proc in /proc/[0-9]*; do
        if [[ ! "$proc/exe" -ef /usr/bin/qemu-system-x86_64 ]] ||
            ! grep -zFxq "$catalog_vm" "$proc/cmdline" 2>/dev/null; then
            continue
        fi
        for fd in "$proc"/fd/*; do
            file=$(readlink "$fd" 2>/dev/null || true)
            if [[ "$file" == "$cache/$digest.iso" ]]; then
                return 0
            fi
        done
        return 1
    done
    return 2
}
if [[ $start == true ]]; then
    guest_pid=$(systemctl show -p MainPID --value "$guest_unit")
    test "$guest_pid" -gt 0
    guest_has_iso_open
fi
printf '{"id":"%s","confirmed":%s,"media":{"name":"%s","sha256":"%s","temporary":true}}' \
    "$eject_job" true "$probe_name" "$digest" > "$temp/eject"
eject_request "$eject_api" > "$temp/eject-accepted"
grep -q "\"id\":\"$eject_job\"" "$temp/eject-accepted"
wait_job "$eject_job" "$temp/eject-job"
grep -q "\"result\":{\"id\":\"$catalog_vm\",\"state\":\"$expected\"}" "$temp/eject-job"
eject_request "$eject_api" > "$temp/eject-replay"
grep -q "\"id\":\"$eject_job\"" "$temp/eject-replay"
test -s "$cache/$digest.iso"
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/ejected-inventory"
python3 - "$catalog_vm" "$temp/ejected-inventory" <<'PY'
import json
import sys

with open(sys.argv[2]) as source:
    vm, = (row for row in json.load(source)["resources"] if row["externalId"] == sys.argv[1])
assert vm["installationFinished"] is True and "iso" not in vm, vm
PY
if [[ $start == true ]]; then
    test "$(systemctl show -p MainPID --value "$guest_unit")" = "$guest_pid"
    result=0
    guest_has_iso_open || result=$?
    test "$result" = 1
    systemctl restart "$guest_unit"
    for ((waited=0; waited<20; waited++)); do
        if /usr/lib/bbhyper/bbhyper-compute status "$catalog_vm" | grep -q '"running":true'; then
            break
        fi
        sleep 1
    done
    /usr/lib/bbhyper/bbhyper-compute status "$catalog_vm" | grep -q '"running":true'
    result=0
    guest_has_iso_open || result=$?
    test "$result" = 1
fi
printf 'BBHYPER_FINISH_INSTALLATION_OK state=%s\n' "$expected"

if [[ -x $cache_probe ]]; then
    cleanup_deferred() {
        runuser -u postgres -- psql --no-password --tuples-only --no-align --set=ON_ERROR_STOP=1 \
            --dbname=bbhyper --set=job_id="$1" <<'SQL'
SELECT count(*) FROM iso_cleanup_candidates
WHERE job_id=:'job_id' AND disposition='pending' AND available_at>now()+interval '10 seconds';
SQL
    }
    wait_for_deferral() {
        local waited
        for ((waited=0; waited<15; waited++)); do
            if [[ $(cleanup_deferred "$1") == 1 ]]; then
                return 0
            fi
            sleep 1
        done
        return 1
    }
    wait_for_deferral "$eject_job"
    test -s "$cache/$digest.iso"

    restart_manager
    guard_job=a8de8b86-6970-44bc-96f5-59fc3ff36735
    runuser -u postgres -- psql --no-password --set=ON_ERROR_STOP=1 --dbname=bbhyper \
        --set=guard_job="$guard_job" --set=eject_job="$eject_job" --set=digest="$digest" <<'SQL'
INSERT INTO jobs (id, organization_id, actor_id, host_id, kind, status, request)
SELECT :'guard_job', organization_id, actor_id, host_id, 'iso.download', 'recovery_required',
       jsonb_build_object('name', 'CI recovery guard', 'sha256', :'digest')
FROM jobs WHERE id=:'eject_job';
SQL
    final_eject=620f353f-e2f0-4461-ac97-43c59d4a9eb0
    printf '{"id":"%s","confirmed":true,"media":{"name":"%s","sha256":"%s","temporary":true}}' \
        "$final_eject" "$probe_name" "$digest" > "$temp/eject"
    eject_request "$origin/api/v1/hosts/$host/vms/$shared_vm/finish-installation" > "$temp/final-eject"
    wait_job "$final_eject" "$temp/final-job"
    grep -q "\"result\":{\"id\":\"$shared_vm\",\"state\":\"stopped\"}" "$temp/final-job"
    wait_for_deferral "$final_eject"
    test -s "$cache/$digest.iso"
    runuser -u postgres -- psql --no-password --set=ON_ERROR_STOP=1 --dbname=bbhyper \
        --set=guard_job="$guard_job" --set=final_eject="$final_eject" <<'SQL'
UPDATE jobs SET status='failed',finished_at=now() WHERE id=:'guard_job';
UPDATE iso_cleanup_candidates SET available_at=now() WHERE job_id=:'final_eject';
SQL
    for ((waited=0; waited<45; waited++)); do
        request -b "$cookiejar" "$origin/api/v1/jobs/$final_eject" > "$temp/cleanup-job"
        if grep -Fq '"status":"iso_cache_released"' "$temp/cleanup-job"; then
            break
        fi
        sleep 1
    done
    grep -Fq '"status":"iso_cache_released"' "$temp/cleanup-job"
    test ! -e "$cache/$digest.iso"
    test -s "$probe"
    printf 'BBHYPER_ISO_CACHE_CLEANUP_OK vm-and-job-references-protected\n'

    seed_owned_iso
    kept_vm=f97dcea7-504b-432a-ab1e-2ff5fbf0431a
    printf '{"id":"%s","name":"CI pinned catalogue ISO","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":false,"catalogImageId":"%s"}' \
        "$kept_vm" "$image_id" > "$temp/kept-vm"
    create "$temp/kept-vm" > "$temp/kept-accepted"
    wait_job "$kept_vm" "$temp/kept-job"
    keep_job=d02f5221-3951-4412-a51c-821a5dd1fcef
    printf '{"id":"%s","confirmed":true,"keepISO":true,"media":{"name":"%s","sha256":"%s","temporary":true}}' \
        "$keep_job" "$probe_name" "$digest" > "$temp/eject"
    eject_request "$origin/api/v1/hosts/$host/vms/$kept_vm/finish-installation" > "$temp/pin-accepted"
    wait_job "$keep_job" "$temp/pin-job"
    grep -Fq '"status":"iso_cache_pinned"' "$temp/pin-job"
    test -s "$cache/$digest.iso"
    printf 'BBHYPER_ISO_CACHE_PIN_OK\n'
else
    grep -Fq '"status":"iso_cache_retained"' "$temp/eject-job"
fi
if [[ -x $console_probe ]]; then
    metric_cookie=$(awk '$6=="__Host-bbhyper-session" {print $6 "=" $7}' "$cookiejar")
    test -n "$metric_cookie"
    BBHYPER_CI_METRICS_ORIGIN="$origin" BBHYPER_CI_METRICS_CERT="$credentials/tls.crt" \
        BBHYPER_CI_METRICS_VM="$vm" BBHYPER_CI_METRICS_COOKIE="$metric_cookie" \
        "$console_probe" -test.v -test.run '^TestInstalledMetricHistory$'
    unset metric_cookie
    echo BBHYPER_METRIC_HISTORY_OK
fi
if [[ $start == true ]]; then
    test_unit="bbhyper-vm@$vm.service"
    refresh_host_inventory() {
        request -X POST -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" \
            "$origin/api/v1/hosts/$host/refresh"
    }
    wait_vm_running() {
        local attempt
        for ((attempt=0; attempt<12; attempt++)); do
            if /usr/lib/bbhyper/bbhyper-compute status "$vm" | grep -Fq '"running":true'; then return 0; fi
            sleep 1
        done
        return 1
    }
    systemctl stop "$test_unit"
    refresh_host_inventory
    request -b "$cookiejar" "$origin/api/v1/alerts" > "$temp/normal-stop-alerts"
    if grep -o '{[^{}]*}' "$temp/normal-stop-alerts" | grep -F '"kind":"vm.crashed"' | grep -F '"source":"CI VM"' >/dev/null; then
        echo "Clean VM shutdown opened a crash alert" >&2
        exit 1
    fi
    power_job "$vm" start running
    wait_vm_running
    power_job "$vm" pause suspended
    /usr/lib/bbhyper/bbhyper-compute status "$vm" | grep -Fq '"status":"paused"'
    power_job "$vm" resume running
    power_job "$vm" reboot running
    power_job "$vm" force-stop stopped
    test "$(systemctl show -p ActiveState --value "$test_unit")" = inactive
    tracking_url="$origin/api/v1/hosts/$host/vms/$vm/backup-tracking"
    request -b "$cookiejar" "$tracking_url" > "$temp/backup-tracking"
    grep -Fq "\"vmId\":\"$vm\",\"state\":\"unconfigured\"" "$temp/backup-tracking"
    echo BBHYPER_VM_BACKUP_TRACKING_OK
    tracking_disk="/var/lib/bbhyper-guest-$vm/disk.qcow2"
    tracking_repository=/var/lib/bbhyper/bbh-ci-backup-tracking
    tracking_repo_id=$(< /proc/sys/kernel/random/uuid)
    install -d -m 0700 "$tracking_repository"
    /usr/lib/bbhyper/bbhyper-compute backup init --repository "$tracking_repository"
    /usr/lib/bbhyper/bbhyper-compute backup register --repository "$tracking_repository" --id "$tracking_repo_id" --name 'CI tracking repository'
    refresh_host_inventory
    backup_revision=$(request -b "$cookiejar" "$origin/api/v1/hosts/$host/backup-source-vms" | python3 -c \
        'import json,sys; print(next(vm["revision"] for vm in json.load(sys.stdin) if vm["id"] == sys.argv[1]))' "$vm")
    tracking_creation_url="$origin/api/v1/hosts/$host/backup-repositories/$tracking_repo_id/creations"
    check_backup_mode() {
        local id=$1 mode=$2 base=$3
        local status
        printf '{"id":"%s","vmId":"%s","revision":"%s"}' "$id" "$vm" "$backup_revision" > "$temp/tracking-creation"
        status=$(request --no-fail -o "$temp/tracking-creation-job" -w '%{http_code}' \
            -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "@$temp/tracking-creation" "$tracking_creation_url")
        if [[ $status != 202 ]]; then
            printf 'The %s backup request returned HTTP %s.\n' "$mode" "$status" >&2
            python3 -c 'import json,sys; print(json.load(sys.stdin).get("code","missing_api_error_code"))' \
                < "$temp/tracking-creation-job" >&2 || true
            return 1
        fi
        wait_job "$id" "$temp/tracking-creation-job"
        python3 -c 'import json,sys; job=json.load(sys.stdin); result=job["result"]; assert job["kind"] == "backup.create"; assert (result["mode"],result.get("basePointId","")) == tuple(sys.argv[1:]), result' \
            "$mode" "$base" < "$temp/tracking-creation-job"
    }
    initial_backup=$(< /proc/sys/kernel/random/uuid)
    incremental_backup=$(< /proc/sys/kernel/random/uuid)
    qemu-io -f qcow2 -c 'write -P 23 20M 64k' "$tracking_disk"
    check_backup_mode "$initial_backup" full ''
    initial_manifest=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["result"]["manifestSha256"])' < "$temp/tracking-creation-job")
    local_copy_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","destinationRepositoryId":"%s","manifestSha256":"%s"}' "$local_copy_job" "$local_backup_id" "$initial_manifest" > "$temp/local-copy"
    # Hold the detached proxy until the controller sees its durable receipt of dispatch.
    copy_dropin="/run/systemd/system/bbhyper-backup-copy@$local_copy_job.service.d"
    mkdir -p "$copy_dropin"
    printf "%s\n" "[Service]" "ExecStartPre=/usr/bin/timeout 90 /bin/sh -c 'until test -e /run/bbh-ci-copy-release; do sleep 1; done'" > "$copy_dropin/hold.conf"
    systemctl daemon-reload
    local_backup_post "$temp/local-copy" "$tracking_repo_id/points/$initial_backup/copies" > "$temp/local-copy-queued"
    for attempt in {1..40}; do
        request -b "$cookiejar" "$origin/api/v1/jobs/$local_copy_job" > "$temp/copy-pending"
        if grep -Fq '"phase":"backup_copy_on_host"' "$temp/copy-pending"; then break; fi
        sleep 1
    done
    grep -Fq '"phase":"backup_copy_on_host"' "$temp/copy-pending"
    systemctl stop bbh-agent.service
    touch /run/bbh-ci-copy-release
    copy_result="/etc/bbhyper/vms/.backup-copies/$local_copy_job/result.json"
    for attempt in {1..60}; do
        if test -s "$copy_result"; then break; fi
        sleep 1
    done
    python3 -c 'import json,sys; assert json.load(sys.stdin)["state"]=="completed"' < "$copy_result"
    sleep 16
    systemctl start bbh-agent.service
    rm -f "$copy_dropin/hold.conf" /run/bbh-ci-copy-release
    systemctl daemon-reload
    wait_job "$local_copy_job" "$temp/local-copy-completed"
    python3 - "$copy_result" "$temp/local-copy-completed" <<'PY'
import json,sys
local,reported = [json.load(open(path)) for path in sys.argv[1:]]
assert local["receipt"] == reported["result"], (local,reported)
PY
    echo BBHYPER_LOCAL_PROXY_CONTROLLER_RECONNECT_OK
    grep -Fq "\"destinationRepositoryId\":\"$local_backup_id\"" "$temp/local-copy-completed"
    local_verify_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","manifestSha256":"%s"}' "$local_verify_job" "$initial_manifest" > "$temp/local-verify"
    local_backup_post "$temp/local-verify" "$local_backup_id/points/$initial_backup/verifications" > "$temp/local-verify-queued"
    wait_job "$local_verify_job" "$temp/local-verify-completed"
    grep -Fq "\"manifestSha256\":\"$initial_manifest\"" "$temp/local-verify-completed"
    echo BBHYPER_INSTALLED_LOCAL_REPOSITORY_VERIFY_OK
    ip addr add "$backup_node_address/32" scope host dev lo
    backup_node_post '{"action":"enable"}' | grep -q '"serving":true'
    native_copy_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","destinationRepositoryId":"%s","manifestSha256":"%s"}' "$native_copy_job" "$backup_node_id" "$initial_manifest" > "$temp/native-copy"
    local_backup_post "$temp/native-copy" "$tracking_repo_id/points/$initial_backup/copies" > "$temp/native-copy-queued"
    wait_job "$native_copy_job" "$temp/native-copy-completed"
    grep -Fq "\"manifestSha256\":\"$initial_manifest\"" "$temp/native-copy-completed"
    native_archive="/var/lib/bbhyper/backup-node/$backup_node_id/$initial_backup.bbh.age"
    test "$(stat -c '%u:%g %a' "$native_archive")" = '0:0 600'
    grep -qF 'age-encryption.org/v1' < <(head -n 1 "$native_archive")
    native_recovery_repo=$(< /proc/sys/kernel/random/uuid)
    native_recovery_directory=/var/lib/bbhyper/bbh-ci-native-backup-recovery
    install -d -m 0700 "$native_recovery_directory"
    /usr/lib/bbhyper/bbhyper-compute backup init --repository "$native_recovery_directory"
    /usr/lib/bbhyper/bbhyper-compute backup register --repository "$native_recovery_directory" --id "$native_recovery_repo" --name 'CI recovered backup'
    native_recovery_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","destinationRepositoryId":"%s","manifestSha256":"%s"}' "$native_recovery_job" "$native_recovery_repo" "$initial_manifest" > "$temp/native-recovery"
    local_backup_post "$temp/native-recovery" "$backup_node_id/points/$initial_backup/copies" > "$temp/native-recovery-queued"
    wait_job "$native_recovery_job" "$temp/native-recovery-completed"
    grep -Fq "\"destinationRepositoryId\":\"$native_recovery_repo\"" "$temp/native-recovery-completed"
    native_verify_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","manifestSha256":"%s"}' "$native_verify_job" "$initial_manifest" > "$temp/native-recovery-verify"
    local_backup_post "$temp/native-recovery-verify" "$native_recovery_repo/points/$initial_backup/verifications" > "$temp/native-recovery-verify-queued"
    wait_job "$native_verify_job" "$temp/native-recovery-verify-completed"
    grep -Fq "\"manifestSha256\":\"$initial_manifest\"" "$temp/native-recovery-verify-completed"
    backup_node_post '{"action":"disable"}' | grep -q '"serving":false'
    test -s "$native_archive"
    ip addr del "$backup_node_address/32" dev lo
    echo BBHYPER_INSTALLED_NATIVE_BACKUP_RECOVERY_OK
    if [[ -x /usr/lib/bbhyper/bbh-ci-s3-setup ]]; then
        /usr/lib/bbhyper/bbh-ci-s3-setup "$origin" "$cookiejar" "$csrf" "$host" \
            "$tracking_repo_id" "$initial_backup" "$initial_manifest"
    fi
    if [[ -b /dev/disk/by-label/BBH_CI_USB ]]; then
        usb_mount=/mnt/bbhyper-backup-volumes/ci-usb
        install -d -m 0700 "$usb_mount"
        mount -t ext4 -o nosuid,nodev,noexec /dev/disk/by-label/BBH_CI_USB "$usb_mount"
        systemctl restart bbh-agent.service
        refresh_host_inventory
        usb_storage=$(request -b "$cookiejar" "$local_backup_base/local/storage" | python3 -c \
            'import json,sys; print(next(row["id"] for row in json.load(sys.stdin) if row["name"]=="ci-usb" and row.get("externalDrive")))')
        usb_repository=$(< /proc/sys/kernel/random/uuid)
        printf '{"repositoryId":"%s","storageId":"%s","directory":"backups","externalDrive":true}' \
            "$usb_repository" "$usb_storage" > "$temp/usb-repository-test"
        local_backup_post "$temp/usb-repository-test" 'local/test' | grep -q '"probeCleaned":true'
        test ! -e "$usb_mount/backups"
        python3 -c 'import json,sys; item=json.load(sys.stdin); item["name"]="CI USB backup"; print(json.dumps(item))' \
            < "$temp/usb-repository-test" > "$temp/usb-repository-register"
        local_backup_post "$temp/usb-repository-register" local | grep -q '"ready":true'
        usb_copy=$(< /proc/sys/kernel/random/uuid)
        printf '{"id":"%s","destinationRepositoryId":"%s","manifestSha256":"%s"}' "$usb_copy" "$usb_repository" "$initial_manifest" > "$temp/usb-copy"
        local_backup_post "$temp/usb-copy" "$tracking_repo_id/points/$initial_backup/copies" > "$temp/usb-copy-queued"
        wait_job "$usb_copy" "$temp/usb-copy-completed"
        grep -Fq "\"destinationRepositoryId\":\"$usb_repository\"" "$temp/usb-copy-completed"
        check_usb_catalog() {
            request -b "$cookiejar" "$local_backup_base" | python3 -c \
                'import json,sys; row=next(row for row in json.load(sys.stdin)["repositories"] if row["id"]==sys.argv[1]); assert row["externalDrive"] and row["available"] == (sys.argv[2]=="true"), row' \
                "$usb_repository" "$1"
        }
        check_usb_catalog true
        umount "$usb_mount"
        systemctl restart bbh-agent.service
        refresh_host_inventory
        check_usb_catalog false
        test ! -e "$usb_mount/backups"
        mount -t ext4 -o nosuid,nodev,noexec /dev/disk/by-label/BBH_CI_USB "$usb_mount"
        systemctl restart bbh-agent.service
        refresh_host_inventory
        check_usb_catalog true
        usb_verify=$(< /proc/sys/kernel/random/uuid)
        printf '{"id":"%s","manifestSha256":"%s"}' "$usb_verify" "$initial_manifest" > "$temp/usb-verify"
        local_backup_post "$temp/usb-verify" "$usb_repository/points/$initial_backup/verifications" > "$temp/usb-verify-queued"
        wait_job "$usb_verify" "$temp/usb-verify-completed"
        grep -Fq "\"manifestSha256\":\"$initial_manifest\"" "$temp/usb-verify-completed"
        echo BBHYPER_INSTALLED_EXTERNAL_BACKUP_DRIVE_OK
    fi
    qemu-io -f qcow2 -c 'write -P 42 22M 64k' "$tracking_disk"
    check_backup_mode "$incremental_backup" incremental "$initial_backup"
    echo BBHYPER_VM_INCREMENTAL_BACKUP_OK
    tracking_revision=$(request -b "$cookiejar" "$tracking_url" | python3 -c \
        'import json,sys; status=json.load(sys.stdin); assert status["state"] == "tracking"; print(status["resetRevision"])')
    printf '{"revision":"%s","confirmed":true}' "$tracking_revision" > "$temp/backup-tracking-reset"
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "@$temp/backup-tracking-reset" "$tracking_url/reset" > "$temp/backup-tracking-reset-result"
    grep -Fq "\"vmId\":\"$vm\",\"state\":\"unconfigured\"" "$temp/backup-tracking-reset-result"
    test "$(runuser -u postgres -- psql --no-password --dbname=bbhyper -Atc \
        "SELECT count(*) FROM audit_logs WHERE subject_id='$vm' AND action='vm.backup_tracking.reset' AND result='confirmed'")" = 1
    echo BBHYPER_VM_BACKUP_TRACKING_RESET_OK
    power_job "$vm" start running
    echo BBHYPER_VM_POWER_OK
    systemctl kill --kill-whom=main --signal=KILL "$test_unit"
    for ((waited=0; waited<12; waited++)); do
        if systemctl is-failed --quiet "$test_unit"; then break; fi
        sleep 1
    done
    systemctl is-failed --quiet "$test_unit"
    refresh_host_inventory
    request -b "$cookiejar" "$origin/api/v1/alerts" > "$temp/crash-alerts"
    incident=$(grep -o '{[^{}]*}' "$temp/crash-alerts" | grep -F '"kind":"vm.crashed"' |
        grep -F '"source":"CI VM"' | sed -n 's/^{"id":"\([0-9a-f-]*\)".*/\1/p')
    test "${#incident}" -eq 36
    power_job "$vm" start running
    wait_vm_running
    refresh_host_inventory
    request -b "$cookiejar" "$origin/api/v1/alerts?view=history" > "$temp/recovered-alerts"
    grep -o '{[^{}]*}' "$temp/recovered-alerts" | grep -F "\"id\":\"$incident\"" | grep -vq '"resolvedAt":null'
    echo BBHYPER_VM_CRASH_ALERT_OK

    group_generation=$(/usr/lib/bbhyper/bbhyper-compute network list | grep -o '{[^{}]*}' | grep -F '"vlan":203' |
        sed -n 's/.*"generation":"\([0-9a-f]*\)".*/\1/p')
    test "${#group_generation}" -eq 64
    read_vm_inventory() {
        request -b "$cookiejar" "$origin/api/v1/inventory" |
            python3 -c '
import json,sys
vm, = (r for r in json.load(sys.stdin)["resources"]
       if r["kind"] == "vm" and r["hostId"] == sys.argv[1] and r["externalId"] == sys.argv[2])
assert vm["pciReservation"] == {"kind": "none"}, vm.get("pciReservation")
print(json.dumps(vm))
' "$host" "$1"
    }
    read_vm_revision() {
        read_vm_inventory "${1:-$vm}" | python3 -c '
import json,re,sys
revision = json.load(sys.stdin)["configurationRevision"]
assert re.fullmatch("[0-9a-f]{64}", revision)
print(revision)'
    }
    queue_edit() {
        local operation=$1 revision=$2
        request -X PATCH -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$(printf '{"id":"%s","revision":"%s","name":"CI VM edited","vcpus":2,"memoryMiB":192,"networkVlan":203,"networkGeneration":"%s"}' "$operation" "$revision" "$group_generation")" \
            "$origin/api/v1/vms/$vm/configuration" > "$temp/edit-accepted"
    }
    old_revision=$(read_vm_revision)
    test "${#old_revision}" -eq 64
    edit_active=$(< /proc/sys/kernel/random/uuid)
    queue_edit "$edit_active" "$old_revision"
    if wait_job "$edit_active" "$temp/edit-active-job" 2>/dev/null; then
        echo "Edited a running test guest" >&2
        exit 1
    fi
    grep -Fq '"errorCode":"vm_edit_active"' "$temp/edit-active-job"
    test "$(read_vm_revision)" = "$old_revision"
    power_job "$vm" force-stop stopped
    edit_id=$(< /proc/sys/kernel/random/uuid)
    queue_edit "$edit_id" "$old_revision"
    wait_job "$edit_id" "$temp/edit-job"
    revision=$(read_vm_revision)
    test "${#revision}" -eq 64
    test "$revision" != "$old_revision"
    grep -Fq "\"revision\":\"$revision\"" "$temp/edit-job"
    queue_edit "$edit_id" "$old_revision"
    wait_job "$edit_id" "$temp/edit-replayed"
    test "$(read_vm_revision)" = "$revision"
    stale_edit=$(< /proc/sys/kernel/random/uuid)
    queue_edit "$stale_edit" "$old_revision"
    if wait_job "$stale_edit" "$temp/edit-stale-job" 2>/dev/null; then
        echo "A stale edit was accepted" >&2
        exit 1
    fi
    grep -Fq '"errorCode":"vm_revision_changed"' "$temp/edit-stale-job"
    power_job "$vm" start running
    wait_vm_running
    pid=$(pgrep -f "^/usr/bin/qemu-system-x86_64 -name guest=$vm ")
    test "$pid" -gt 1
    tr '\0' '\n' < "/proc/$pid/cmdline" > "$temp/edited-qemu"
    grep -Fxq '192M' "$temp/edited-qemu"
    test "$(grep -Fx -A1 -- '-smp' "$temp/edited-qemu" | tail -1)" = 2
    edited_tap=$(sed -n 's/^tap,id=guestnet,ifname=\([^,]*\),.*/\1/p' "$temp/edited-qemu")
    test -n "$edited_tap"
    test "$(ovs-vsctl get Port "$edited_tap" tag)" = 203
    echo BBHYPER_VM_EDIT_OK

    queue_resize() {
        local operation=$1 size=$2
        request -X POST -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$(printf '{"id":"%s","revision":"%s","diskGiB":%s}' "$operation" "$revision" "$size")" \
            "$origin/api/v1/hosts/$host/vms/$vm/disk-resize" > "$temp/resize-accepted"
    }
    equal_size=$(< /proc/sys/kernel/random/uuid)
    queue_resize "$equal_size" 1
    if wait_job "$equal_size" "$temp/resize-equal-job" 2>/dev/null; then
        echo 'A resize to the current capacity was accepted' >&2
        exit 1
    fi
    if ! grep -Fq '"errorCode":"vm_disk_resize_size"' "$temp/resize-equal-job"; then
        cat "$temp/resize-equal-job" >&2
        exit 1
    fi
    grow=$(< /proc/sys/kernel/random/uuid)
    queue_resize "$grow" 2
    wait_job "$grow" "$temp/resize-job"
    if ! grep -Eq '^[[:space:]]*"diskGiB"[[:space:]]*:[[:space:]]*2[,]?[[:space:]]*$' "/etc/bbhyper/vms/$vm.json"; then
        echo 'The VM definition did not contain the expanded capacity.' >&2
        grep '"diskGiB"' "/etc/bbhyper/vms/$vm.json" >&2 || true
        exit 1
    fi
    new_revision=$(read_vm_revision)
    test "${#new_revision}" -eq 64
    test "$revision" != "$new_revision"
    if ! grep -Eq '"result":\{[^}]*"diskGiB":2([,}])' "$temp/resize-job" ||
        ! grep -Eq "\"result\":\\{[^}]*\"revision\":\"$new_revision\"" "$temp/resize-job"; then
        cat "$temp/resize-job" >&2
        exit 1
    fi
    queue_resize "$grow" 2
    wait_job "$grow" "$temp/resize-replayed"
    test "$(read_vm_revision)" = "$new_revision"
    revision=$new_revision
    echo BBHYPER_VM_DISK_RESIZE_OK

    queue_disk_limits() {
        local operation=$1 expected_revision=$2 read_iops=$3 write_rate=$4
        local payload
        payload=$(printf '{"id":"%s","revision":"%s","diskLimits":{"readIops":%s,"writeBytesPerSecond":%s}}' "$operation" "$expected_revision" "$read_iops" "$write_rate")
        local -a arguments=(
            -X POST -b "$cookiejar"
            -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json'
            --data-binary "$payload" "$origin/api/v1/hosts/$host/vms/$vm/disk-limits"
        )
        request "${arguments[@]}" > "$temp/limits-accepted"
    }
    limit=$(< /proc/sys/kernel/random/uuid)
    queue_disk_limits "$limit" "$revision" 100 10485760
    wait_job "$limit" "$temp/limits-job"
    test "$(pgrep -f "^/usr/bin/qemu-system-x86_64 -name guest=$vm ")" = "$pid"
    grep -Eq '^ *"readIops": 100,?$' "/etc/bbhyper/vms/$vm.json"
    grep -Eq '^ *"writeBytesPerSecond": 10485760,?$' "/etc/bbhyper/vms/$vm.json"
    limits_revision=$(read_vm_revision)
    test "${#limits_revision}" -eq 64
    test "$limits_revision" != "$revision"
    grep -Fq "\"revision\":\"$limits_revision\"" "$temp/limits-job"
    queue_disk_limits "$limit" "$revision" 100 10485760
    wait_job "$limit" "$temp/limits-replayed"
    test "$(read_vm_revision)" = "$limits_revision"
    power_job "$vm" force-stop stopped
    limit_offline=$(< /proc/sys/kernel/random/uuid)
    queue_disk_limits "$limit_offline" "$limits_revision" 175 10485760
    wait_job "$limit_offline" "$temp/limits-offline-job"
    limits_revision=$(read_vm_revision)
    test "${#limits_revision}" -eq 64
    power_job "$vm" start running
    wait_vm_running
    pid=$(pgrep -f "^/usr/bin/qemu-system-x86_64 -name guest=$vm ")
    tr '\0' '\n' < "/proc/$pid/cmdline" > "$temp/limited-qemu"
    grep -Fxq -- '-S' "$temp/limited-qemu"
    clear_limits=$(< /proc/sys/kernel/random/uuid)
    queue_disk_limits "$clear_limits" "$limits_revision" 0 0
    wait_job "$clear_limits" "$temp/limits-cleared-job"
    test "$(pgrep -f "^/usr/bin/qemu-system-x86_64 -name guest=$vm ")" = "$pid"
    ! grep -Fq '"diskLimits"' "/etc/bbhyper/vms/$vm.json"
    revision=$(read_vm_revision)
    test "${#revision}" -eq 64
    echo BBHYPER_VM_DISK_LIMITS_OK

    queue_delete() {
        local guest=$1 operation=$2 expected_revision=$3 display_name=$4 disk_policy=$5
        request -X DELETE -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$(printf '{"id":"%s","revision":"%s","confirmName":"%s","diskPolicy":"%s"}' "$operation" "$expected_revision" "$display_name" "$disk_policy")" \
            "$origin/api/v1/vms/$guest" > "$temp/delete-accepted"
    }

    thin_vm=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","name":"CI thin disk","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":false}' "$thin_vm" > "$temp/thin-vm"
    create "$temp/thin-vm" > "$temp/thin-vm-accepted"
    wait_job "$thin_vm" "$temp/thin-vm-job"
    thin_directory="/var/lib/private/bbhyper-guest-$thin_vm"
    install -d -m 0700 -- "$thin_directory"
    mount -t tmpfs -o size=128k,mode=0700 tmpfs "$thin_directory"
    if power_job "$thin_vm" start running; then
        echo 'A VM started when the test filesystem could not hold its disk metadata.' >&2
        exit 1
    fi
    grep -Fq '"errorCode":"vm_disk_capacity"' "$temp/power-job"
    test ! -e "$thin_directory/disk.qcow2"
    umount "$thin_directory"
    power_job "$thin_vm" start running
    read_vm_inventory "$thin_vm" | python3 -c '
import json,sys
vm=json.load(sys.stdin)
assert vm["totalDisk"] == 1073741824
assert vm["systemDiskDiscard"] is True
assert 0 < vm["diskAllocatedBytes"] < 4194304'
    power_job "$thin_vm" force-stop stopped
    thin_revision=$(read_vm_revision "$thin_vm")
    test "${#thin_revision}" -eq 64
    thin_purge=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$thin_vm" "$thin_purge" "$thin_revision" "CI thin disk" delete
    wait_job "$thin_purge" "$temp/thin-cleanup-job"
    echo BBHYPER_VM_THIN_STORAGE_OK

    external_root=/srv/bbh-ci-iso
    install -d -m 0755 "$external_root" "$external_root/Test images"
    external_path="$external_root/Test images/Fixture installer.iso"
    install -m 0644 "$probe" "$external_path"
    sha256sum "$external_path" > "$temp/external-iso.sha256"
    printf '%s\n' '[{"id":"fixture","name":"Fixture store","directory":"/srv/bbh-ci-iso"}]' > /etc/bbhyper/iso-stores.json
    chmod 0644 /etc/bbhyper/iso-stores.json
    browse_iso() {
        local -a arguments=(-b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json')
        request "${arguments[@]}" --data-binary "$1" "$origin/api/v1/hosts/$host/iso-library"
    }
    browse_iso '{}' > "$temp/external-stores"
    grep -Fq '"id":"fixture","name":"Fixture store","directory":"/srv/bbh-ci-iso","available":true' "$temp/external-stores"
    browse_iso '{"store":"fixture"}' > "$temp/external-folders"
    grep -Fq '"name":"Test images","path":"Test images","directory":true' "$temp/external-folders"
    browse_iso '{"store":"fixture","folder":"Test images","filter":"FIXTURE"}' > "$temp/external-entries"
    grep -Fq '"name":"Fixture installer.iso","path":"Test images/Fixture installer.iso","directory":false' "$temp/external-entries"
    if browse_iso '{"filePath":"/usr/lib/bbhyper/bbh-ci-guest.iso"}' > "$temp/external-denied" 2>/dev/null; then
        echo 'The ISO browser accepted a path outside the authorized stores.' >&2
        exit 1
    fi
    browse_iso "$(printf '{"filePath":"%s"}' "$external_path")" > "$temp/external-file"
    external_revision=$(sed -nE 's/.*"revision":"([0-9a-f]{64})".*/\1/p' "$temp/external-file")
    test "${#external_revision}" -eq 64
    grep -Fq "\"revision\":\"$external_revision\"" "$temp/external-entries"
    external_reference=$(printf '{"store":"fixture","path":"Test images/Fixture installer.iso","revision":"%s"}' "$external_revision")
    browse_iso "$(printf '{"reference":%s}' "$external_reference")" > "$temp/external-confirmed"
    external_vm=$(< /proc/sys/kernel/random/uuid)
    admin_args=(-b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json')
    python3 - "$temp" <<'PY'
import json,secrets,sys
from pathlib import Path
p=Path(sys.argv[1])
login=dict(username="ci-self-service",password=secrets.token_urlsafe(32))
(p/"member-login").write_text(json.dumps(login))
(p/"member-create").write_text(json.dumps(dict(login,roleId="read-only")))
PY
    member_id=$(request "${admin_args[@]}" --data-binary "@$temp/member-create" "$origin/api/v1/identity/users" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
    request -c "$temp/member-cookie" -H "Origin: $origin" -H 'Content-Type: application/json' --data-binary "@$temp/member-login" "$origin/api/v1/login" > /dev/null
    member_csrf=$(request -b "$temp/member-cookie" "$origin/api/v1/session" | python3 -c 'import json,sys; x=json.load(sys.stdin); assert "vms.create" not in x["user"]["permissions"]; print(x["csrfToken"])')
    template_id=$(< /proc/sys/kernel/random/uuid)
    service="$origin/api/v1/self-service"
    python3 - "$host" "$template_id" "$external_reference" > "$temp/member-approval" <<'PY'
import json,sys
quota=dict(vcpus=1,memoryMiB=128,diskGiB=1)
print(json.dumps(dict(quota=quota,templates=[dict(quota,id=sys.argv[2],title="CI Linux",hostId=sys.argv[1],image=json.loads(sys.argv[3]),start=True)])))
PY
    approval=$(request "${admin_args[@]}" -X PUT --data-binary "@$temp/member-approval" "$service/$member_id" | python3 -c 'import json,sys; print(json.load(sys.stdin)["revision"])')
    printf '{"id":"%s","name":"CI external ISO","templateId":"%s","revision":"%s"}' "$external_vm" "$template_id" "$approval" > "$temp/member-order"
    request -b "$temp/member-cookie" -H "Origin: $origin" -H "X-CSRF-Token: $member_csrf" -H 'Content-Type: application/json' --data-binary "@$temp/member-order" "$service" > "$temp/external-accepted"
    wait_job "$external_vm" "$temp/external-job"
    grep -Fq '"state":"running"' "$temp/external-job"
    request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/external-inventory"
    grep -Fq '"externalISO":{"store":"fixture","path":"Test images/Fixture installer.iso"' "$temp/external-inventory"
    external_finish=$(< /proc/sys/kernel/random/uuid)
    external_finish_body=$(printf '{"id":"%s","confirmed":true,"media":{"external":%s}}' "$external_finish" "$external_reference")
    finish_arguments=(-b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json')
    request "${finish_arguments[@]}" --data-binary "$external_finish_body" "$origin/api/v1/hosts/$host/vms/$external_vm/finish-installation" > "$temp/external-finish"
    wait_job "$external_finish" "$temp/external-finish-job"
    grep -Fq '"state":"running"' "$temp/external-finish-job"
    sha256sum --status -c "$temp/external-iso.sha256"
    power_job "$external_vm" force-stop stopped
    external_vm_revision=$(read_vm_revision "$external_vm")
    test "${#external_vm_revision}" -eq 64
    external_delete=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$external_vm" "$external_delete" "$external_vm_revision" "CI external ISO" delete
    wait_job "$external_delete" "$temp/external-delete"
    sha256sum --status -c "$temp/external-iso.sha256"
    request -b "$temp/member-cookie" "$service" | python3 -c 'import json,sys; p=json.load(sys.stdin); assert not p["vms"] and p["used"]==dict(vcpus=0,memoryMiB=0,diskGiB=0),p'
    request "${admin_args[@]}" -X PATCH --data '{"active":false}' "$origin/api/v1/identity/users/$member_id" > /dev/null
    echo BBHYPER_SELF_SERVICE_BOOT_DELETE_OK
    echo BBHYPER_EXTERNAL_ISO_LIBRARY_OK

    upload_id=$(< /proc/sys/kernel/random/uuid)
    upload_name="ci-upload-$upload_id.iso"
    upload_url="$origin/api/v1/hosts/$host/iso-uploads/$upload_id"
    upload_path="/var/lib/bbhyper/content/iso/$upload_name"
    cp -- "$probe" "$temp/upload.iso"
    upload_size=$((4 * 1024 * 1024 + 17 * 2048))
    truncate -s "$upload_size" "$temp/upload.iso"
    read -r upload_digest _ < <(sha256sum "$temp/upload.iso")
    dd if="$temp/upload.iso" of="$temp/upload-first" bs=4M count=1 status=none
    dd if="$temp/upload.iso" of="$temp/upload-tail" bs=4M skip=1 status=none
    upload_begin=$(printf '{"action":"begin","name":"%s","size":%s,"sha256":"%s"}' "$upload_name" "$upload_size" "$upload_digest")
    upload_control() {
        request -X POST -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$1" "$upload_url"
    }
    upload_chunk() {
        request -X PUT -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/octet-stream' \
            -H "Upload-Offset: $1" --data-binary "@$2" "$upload_url"
    }
    if request -b "$cookiejar" -H "Origin: $origin" -H 'Content-Type: application/json' \
        --data-binary "$upload_begin" "$upload_url" > /dev/null 2>&1; then
        echo 'ISO upload accepted a request without CSRF.' >&2
        exit 1
    fi
    upload_control "$upload_begin" > "$temp/upload-ready"
    grep -Fq '"offset":0' "$temp/upload-ready"
    upload_chunk 0 "$temp/upload-first" > "$temp/upload-checkpoint"
    grep -Fq '"offset":4194304' "$temp/upload-checkpoint"
    test ! -e "$upload_path"
    systemctl restart bbh-agent.service
    upload_control "$upload_begin" > "$temp/upload-resumed"
    cmp "$temp/upload-checkpoint" "$temp/upload-resumed"
    upload_chunk 0 "$temp/upload-first" > "$temp/upload-replayed"
    cmp "$temp/upload-checkpoint" "$temp/upload-replayed"
    upload_chunk 4194304 "$temp/upload-tail" > "$temp/upload-sent"
    grep -Fq "\"offset\":$upload_size" "$temp/upload-sent"
    upload_control '{"action":"finish"}' > "$temp/upload-published"
    grep -Fq '"policy":"PERMANENT"' "$temp/upload-published"
    grep -Fq '"verified":true' "$temp/upload-published"
    grep -Fq "\"sha256\":\"$upload_digest\"" "$temp/upload-published"
    cmp "$temp/upload.iso" "$upload_path"

    upload_vm=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","name":"CI uploaded ISO","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":true,"iso":"%s"}' "$upload_vm" "$upload_name" > "$temp/upload-vm"
    create "$temp/upload-vm" > "$temp/upload-vm-accepted"
    wait_job "$upload_vm" "$temp/upload-vm-job"
    grep -Fq '"state":"running"' "$temp/upload-vm-job"
    upload_finish=$(< /proc/sys/kernel/random/uuid)
    upload_finish_body=$(printf '{"id":"%s","confirmed":true,"media":{"name":"%s"}}' "$upload_finish" "$upload_name")
    request "${finish_arguments[@]}" --data-binary "$upload_finish_body" "$origin/api/v1/hosts/$host/vms/$upload_vm/finish-installation" > "$temp/upload-vm-finish"
    wait_job "$upload_finish" "$temp/upload-vm-finished"
    power_job "$upload_vm" force-stop stopped
    upload_vm_revision=$(read_vm_revision "$upload_vm")
    upload_delete=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$upload_vm" "$upload_delete" "$upload_vm_revision" "CI uploaded ISO" delete
    wait_job "$upload_delete" "$temp/upload-vm-deleted"
    cmp "$temp/upload.iso" "$upload_path"
    echo BBHYPER_PERMANENT_ISO_UPLOAD_OK

    delete_active=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$vm" "$delete_active" "$revision" "CI VM edited" keep
    if wait_job "$delete_active" "$temp/delete-active-job" 2>/dev/null; then
        echo "Deleted a running test guest" >&2
        exit 1
    fi
    grep -Fq '"errorCode":"vm_delete_active"' "$temp/delete-active-job"
    power_job "$vm" force-stop stopped
    kept_disk="/var/lib/bbhyper-guest-$vm/disk.qcow2"
    sha256sum "$kept_disk" > "$temp/kept-disk.sha256"
    keep_id=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$vm" "$keep_id" "$revision" "CI VM edited" keep
    wait_job "$keep_id" "$temp/kept-deletion-job"
    grep -Fq '"disk":"retained"' "$temp/kept-deletion-job"
    test ! -e "/etc/bbhyper/vms/$vm.json"
    sha256sum --status -c "$temp/kept-disk.sha256"
    queue_delete "$vm" "$keep_id" "$revision" "CI VM edited" keep
    wait_job "$keep_id" "$temp/kept-deletion-replay"
    sha256sum --status -c "$temp/kept-disk.sha256"

    request -b "$cookiejar" "$origin/api/v1/hosts/$host/storage/recovery-disks" > "$temp/recovery-disks"
    analysis_body=$(python3 - "$temp/recovery-disks" "$vm" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    disk, = (row for row in json.load(handle)["disks"]
             if row["vmId"] == sys.argv[2] and row["name"] == "disk.qcow2")
print(json.dumps({"vmId": disk["vmId"], "revision": disk["revision"]}))
PY
    )
    network_request --data-binary "$analysis_body" \
        "$origin/api/v1/hosts/$host/storage/recovery-disk-analysis" > "$temp/recovery-disk-analysis"
    python3 - "$temp/recovery-disk-analysis" "$analysis_body" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    report = json.load(handle)
assert report["source"] == json.loads(sys.argv[2]), report
assert report["header"] == "standalone" and report["check"] == "consistent", report
PY
    sha256sum --status -c "$temp/kept-disk.sha256"
    echo BBHYPER_INSTALLED_RECOVERY_DISK_ANALYSIS_OK

    partition_vm=$(< /proc/sys/kernel/random/uuid)
    partition_state="/var/lib/bbhyper-guest-$partition_vm"
    install -d -m 0700 "$partition_state"
    python3 - "$temp/recovery-partition.raw" <<'PY'
import struct
import sys
mbr = bytearray(512)
mbr[450] = 0x83
struct.pack_into("<II", mbr, 454, 2048, 4096)
mbr[510:512] = bytes.fromhex("55aa")
with open(sys.argv[1], "wb") as disk:
    disk.write(mbr)
    disk.truncate(8 * 1024 * 1024)
PY
    partition_disk="$partition_state/disk.qcow2"
    qemu-img convert -f raw -O qcow2 "$temp/recovery-partition.raw" "$partition_disk"
    chmod 0600 "$partition_disk"
    chown 65534:65534 "$partition_disk"
    sha256sum "$partition_disk" > "$temp/partition-disk.sha256"
    request -b "$cookiejar" "$origin/api/v1/hosts/$host/storage/recovery-disks" > "$temp/partition-recovery-disks"
    partition_body=$(python3 - "$temp/partition-recovery-disks" "$partition_vm" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    disk, = (row for row in json.load(handle)["disks"] if row["vmId"] == sys.argv[2])
print(json.dumps({"vmId": disk["vmId"], "revision": disk["revision"]}))
PY
    )
    network_request --data-binary "$partition_body" \
        "$origin/api/v1/hosts/$host/storage/recovery-disk-analysis" > "$temp/recovery-partitions"
    python3 - "$temp/recovery-partitions" "$partition_body" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    report = json.load(handle)
assert report["source"] == json.loads(sys.argv[2]), report
assert report["check"] == "consistent", report
assert report["partitions"] == {
    "scheme": "mbr", "state": "readable", "sectorBytes": 512,
    "partitions": [{"number": 1, "startSector": "2048", "sectors": "4096", "type": "0x83"}],
}, report
PY
    sha256sum --status -c "$temp/partition-disk.sha256"
    rm -- "$partition_disk"
    rmdir -- "$partition_state"
    echo BBHYPER_INSTALLED_RECOVERY_PARTITION_ANALYSIS_OK

    file_vm=$(< /proc/sys/kernel/random/uuid)
    file_state="/var/lib/bbhyper-guest-$file_vm"
    install -d -m 0700 "$file_state" "$temp/recovery-tree"
    printf 'Recovered file fixture\n' > "$temp/recovery-tree/proof.txt"
    truncate -s 48M "$temp/recovery-files.raw"
    mkfs.ext4 -F -q -d "$temp/recovery-tree" "$temp/recovery-files.raw"
    file_disk="$file_state/disk.qcow2"
    qemu-img convert -f raw -O qcow2 "$temp/recovery-files.raw" "$file_disk"
    chmod 0600 "$file_disk"
    chown 65534:65534 "$file_disk"
    sha256sum "$file_disk" > "$temp/recovery-file-disk.sha256"
    request -b "$cookiejar" "$origin/api/v1/hosts/$host/storage/recovery-disks" > "$temp/recovery-file-disks"
    file_browse_body=$(python3 - "$temp/recovery-file-disks" "$file_vm" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    disk, = (row for row in json.load(handle)["disks"] if row["vmId"] == sys.argv[2])
print(json.dumps({"action": "filesystems", "source": {"vmId": disk["vmId"], "revision": disk["revision"]}}))
PY
    )
    file_browse_url="$origin/api/v1/hosts/$host/storage/recovery-disk-files"
    network_request --max-time 246 --data-binary "$file_browse_body" "$file_browse_url" > "$temp/recovery-filesystems"
    file_directory_body=$(python3 - "$temp/recovery-filesystems" "$file_browse_body" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    report = json.load(handle)
assert report["action"] == "filesystems", report
filesystem, = report["filesystems"]
assert filesystem["type"] == "ext4", filesystem
print(json.dumps({"action": "directory", "source": json.loads(sys.argv[2])["source"],
                  "device": filesystem["device"], "pathBase64": "Lw=="}))
PY
    )
    network_request --max-time 246 --data-binary "$file_directory_body" "$file_browse_url" > "$temp/recovery-directory"
    python3 - "$temp/recovery-directory" <<'PY'
import json
import sys
with open(sys.argv[1]) as handle:
    report = json.load(handle)
assert report["action"] == "directory" and {"name": "proof.txt"} in report["entries"], report
PY
    file_download_body=$(python3 - "$file_directory_body" <<'PY'
import base64
import json
import sys
body = json.loads(sys.argv[1])
body["action"] = "entry"
body["pathBase64"] = base64.b64encode(b"/proof.txt").decode()
print(json.dumps(body))
PY
    )
    file_download_prepare_url="$origin/api/v1/hosts/$host/storage/recovery-disk-file-export"
    network_request --max-time 200 --data-binary "$file_download_body" "$file_download_prepare_url" > "$temp/recovery-receipt"
    recovered_id=$(python3 - "$temp/recovery-receipt" "$temp/recovery-tree/proof.txt" <<'PY'
import hashlib
import json
from pathlib import Path
import sys
receipt = json.loads(Path(sys.argv[1]).read_text())
expected = Path(sys.argv[2]).read_bytes()
assert receipt["name"] == "proof.txt" and receipt["bytes"] == len(expected), receipt
assert receipt["sha256"] == hashlib.sha256(expected).hexdigest(), receipt
print(receipt["id"])
PY
    )
    file_download_url="$origin/api/v1/recovery-files/$recovered_id"
    request -b "$cookiejar" -D "$temp/recovery-file-headers" "$file_download_url" > "$temp/recovered-file"
    grep -qi '^content-disposition: attachment; filename=proof.txt' "$temp/recovery-file-headers"
    cmp -- "$temp/recovery-tree/proof.txt" "$temp/recovered-file"
    test "$(request -b "$cookiejar" --range 0-8 -o "$temp/recovered-range" -w '%{http_code}' "$file_download_url")" = 206
    cmp -- "$temp/recovered-range" <(head -c 9 "$temp/recovered-file")
    echo BBHYPER_INSTALLED_RECOVERY_FILE_DOWNLOAD_OK
    sha256sum --status -c "$temp/recovery-file-disk.sha256"
    rm -- "$file_disk"
    rmdir -- "$file_state"
    echo BBHYPER_INSTALLED_RECOVERY_FILE_BROWSER_OK

    backup_file_vm=$(< /proc/sys/kernel/random/uuid)
    backup_file_point=$(< /proc/sys/kernel/random/uuid)
    backup_file_data_disk=$(< /proc/sys/kernel/random/uuid)
    backup_file_repository="/var/lib/bbhyper/backups/$local_backup_directory"
    /usr/lib/bbhyper/bbhyper-compute import-vm --id "$backup_file_vm" --name "CI backup file source" \
        --source "$temp/recovery-files.raw" --format raw > "$temp/backup-file-vm"
    network_request -X POST "$origin/api/v1/hosts/$host/refresh" > /dev/null
    backup_file_vm_revision=$(request -b "$cookiejar" "$origin/api/v1/hosts/$host/backup-source-vms" | python3 -c \
        'import json,sys; print(next(row["revision"] for row in json.load(sys.stdin) if row["id"] == sys.argv[1]))' "$backup_file_vm")
    printf '{"id":"%s","revision":"%s","diskGiB":1}' "$backup_file_data_disk" "$backup_file_vm_revision" > "$temp/backup-file-data-attach"
    network_request -X PATCH --data-binary "@$temp/backup-file-data-attach" \
        "$origin/api/v1/hosts/$host/vms/$backup_file_vm/data-disks" > "$temp/backup-file-data-accepted"
    wait_job "$backup_file_data_disk" "$temp/backup-file-data-completed"
    install -d -m 0700 "$temp/backup-data-tree"
    printf 'Recovered from the selected data disk\n' > "$temp/backup-data-tree/proof.txt"
    truncate -s 1G "$temp/backup-data-files.raw"
    mkfs.ext4 -F -q -d "$temp/backup-data-tree" "$temp/backup-data-files.raw"
    backup_file_data_path="/var/lib/private/bbhyper-guest-$backup_file_vm/data-$backup_file_data_disk.qcow2"
    test -f "$backup_file_data_path"
    qemu-img convert -n -f raw -O qcow2 "$temp/backup-data-files.raw" "$backup_file_data_path"
    /usr/lib/bbhyper/bbhyper-compute backup create --repository "$backup_file_repository" --vm-id "$backup_file_vm" \
        --id "$backup_file_point" > "$temp/backup-file-point"
    request -b "$cookiejar" "$origin/api/v1/backup-hosts" | python3 -c \
        'import json,sys; assert any(row["id"] == sys.argv[1] and row.get("fileRecoveryAvailable") for row in json.load(sys.stdin))' "$host"
    backup_file_catalog="$local_backup_base/$local_backup_id/points"
    backup_file_manifest=$(request -b "$cookiejar" "$backup_file_catalog" | python3 -c '
import json
import sys
point = next(row for row in json.load(sys.stdin)["points"] if row["id"] == sys.argv[1] and row["readable"])
assert point["dataDisks"] == [{"id": sys.argv[2], "slot": 1, "sizeGiB": 1}], point
print(point["manifestSha256"])
' "$backup_file_point" "$backup_file_data_disk")
    backup_file_base="$backup_file_catalog/$backup_file_point"
    backup_disk_restore=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","manifestSha256":"%s","diskId":"%s"}' "$backup_disk_restore" "$backup_file_manifest" "$backup_file_data_disk" \
        > "$temp/backup-disk-restore-request"
    network_request --data-binary "@$temp/backup-disk-restore-request" "$backup_file_base/disk-restores" > "$temp/backup-disk-restore-accepted"
    wait_job "$backup_disk_restore" "$temp/backup-disk-restore-completed"
    backup_disk_restore_name="restore-$backup_disk_restore.qcow2"
    request -b "$cookiejar" "$backup_file_base/disk-restores" | python3 -c '
import json
import sys
job, = (job for job in json.load(sys.stdin) if job["id"] == sys.argv[1])
assert job["status"] == "completed" and job["request"]["diskId"] == sys.argv[2], job
assert job["result"]["diskName"] == sys.argv[3] and job["result"]["virtualBytes"] == 2**30, job
' "$backup_disk_restore" "$backup_file_data_disk" "$backup_disk_restore_name"
    qemu-img compare -f raw -F qcow2 "$temp/backup-data-files.raw" "/var/lib/bbhyper/content/disk-import/$backup_disk_restore_name"
    network_request --data-binary "$(printf '{"name":"%s"}' "$backup_disk_restore_name")" \
        "$origin/api/v1/hosts/$host/disk-imports/preview" > "$temp/backup-disk-restore-preview"
    python3 -c '
import json
import sys
source = json.load(sys.stdin)
assert source["name"] == sys.argv[1] and source["virtualBytes"] == 2**30, source
' "$backup_disk_restore_name" < "$temp/backup-disk-restore-preview"
    echo BBHYPER_INSTALLED_BACKUP_DISK_RESTORE_OK
    # Exercise the real nginx -> management -> mTLS agent -> inbox path.
    upload_url="$origin/api/v1/hosts/$host/disk-uploads/$(< /proc/sys/kernel/random/uuid)"
    qemu-img create -q -f qcow2 "$temp/transfer.qcow2" 1G
    upload_bytes=$(stat -c %s "$temp/transfer.qcow2")
    request -X PUT -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" \
        -H 'Content-Type: application/octet-stream' -H 'Upload-Offset: 0' -H 'Upload-Format: qcow2' \
        --data-binary "@$temp/transfer.qcow2" "$upload_url" > "$temp/transfer-result"
    python3 -c 'import json,sys; assert json.load(sys.stdin)["offset"] == int(sys.argv[1])' \
        "$upload_bytes" < "$temp/transfer-result"
    network_request -H 'Upload-Format: qcow2' --data-binary "$(printf '{"action":"finish","size":%s}' "$upload_bytes")" \
        "$upload_url" > "$temp/transfer-name"
    transfer_name=$(python3 -c 'import json,sys,re; n=json.load(sys.stdin)["name"]; assert re.fullmatch(r"upload-[0-9a-f]{64}\.qcow2",n); print(n)' < "$temp/transfer-name")
    cmp "$temp/transfer.qcow2" "/var/lib/bbhyper/content/disk-import/$transfer_name"
    network_request --data-binary "@$temp/transfer-name" "$origin/api/v1/hosts/$host/disk-imports/preview" \
        | python3 -c 'import json,sys; assert json.load(sys.stdin)["virtualBytes"] == 2**30'
    echo BBHYPER_INSTALLED_DISK_UPLOAD_OK
    network_request "$origin/api/v1/hosts/$host/backup-disk-restore-targets" > "$temp/backup-disk-restore-targets"
    disk_storage_choice=${usb_storage:-$local_backup_storage}
    disk_storage_mount=${usb_mount:-/var/lib/bbhyper/backups}
    python3 -c '
import json
import sys
target, = (target for target in json.load(sys.stdin) if target["id"] == sys.argv[1])
assert target["freeBytes"] > 0, target
' "$disk_storage_choice" < "$temp/backup-disk-restore-targets"
    storage_disk_job=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","manifestSha256":"%s","diskId":"%s","storageId":"%s"}' \
        "$storage_disk_job" "$backup_file_manifest" "$backup_file_data_disk" "$disk_storage_choice" > "$temp/backup-storage-restore-request"
    network_request --data-binary "@$temp/backup-storage-restore-request" "$backup_file_base/disk-restores" > "$temp/backup-storage-restore-accepted"
    wait_job "$storage_disk_job" "$temp/backup-storage-restore-completed"
    storage_disk_name="restore-$storage_disk_job.qcow2"
    storage_disk_directory="$disk_storage_mount/.bbhyper-restored-disks"
    request -b "$cookiejar" "$backup_file_base/disk-restores" | python3 -c '
import json
import sys
job, = (job for job in json.load(sys.stdin) if job["id"] == sys.argv[1])
assert job["status"] == "completed" and job["result"]["storageId"] == sys.argv[2], job
assert job["result"]["directory"] == sys.argv[3] and job["result"]["diskName"] == sys.argv[4], job
' "$storage_disk_job" "$disk_storage_choice" "$storage_disk_directory" "$storage_disk_name"
    test "$(stat -c '%u:%a' "$storage_disk_directory/$storage_disk_name")" = 0:600
    test ! -e "/var/lib/bbhyper/content/disk-import/$storage_disk_name"
    qemu-img compare -f raw -F qcow2 "$temp/backup-data-files.raw" "$storage_disk_directory/$storage_disk_name"
    echo BBHYPER_INSTALLED_BACKUP_DISK_RESTORE_TO_STORAGE_OK
    recover_backup_proof() {
        local disk_id=$1 expected=$2 download
        printf '{"manifestSha256":"%s","diskId":"%s","action":"filesystems"}' \
            "$backup_file_manifest" "$disk_id" > "$temp/backup-file-query"
        network_request --max-time 246 --data-binary "@$temp/backup-file-query" "$backup_file_base/files" > "$temp/backup-file-filesystems"
        python3 - "$temp/backup-file-filesystems" "$backup_file_manifest" "$disk_id" > "$temp/backup-file-export" <<'PY'
import base64
import json
import sys
with open(sys.argv[1]) as handle:
    report = json.load(handle)
filesystem, = report["filesystems"]
assert report["action"] == "filesystems" and filesystem["type"] == "ext4", report
print(json.dumps({"action": "entry", "manifestSha256": sys.argv[2], "diskId": sys.argv[3], "device": filesystem["device"],
                  "pathBase64": base64.b64encode(b"/proof.txt").decode()}))
PY
        network_request --max-time 246 --data-binary "@$temp/backup-file-export" "$backup_file_base/file-export" > "$temp/backup-file-receipt"
        download=$(python3 - "$temp/backup-file-receipt" "$expected" <<'PY'
import hashlib
import json
from pathlib import Path
import sys
receipt = json.loads(Path(sys.argv[1]).read_text())
expected = Path(sys.argv[2]).read_bytes()
assert receipt["name"] == "proof.txt" and receipt["bytes"] == len(expected), receipt
assert receipt["sha256"] == hashlib.sha256(expected).hexdigest(), receipt
print(receipt["id"])
PY
        )
        request -b "$cookiejar" "$origin/api/v1/recovery-files/$download" > "$temp/backup-file-restored"
        cmp -- "$expected" "$temp/backup-file-restored"
    }
    recover_backup_proof "" "$temp/recovery-tree/proof.txt"
    recover_backup_proof "$backup_file_data_disk" "$temp/backup-data-tree/proof.txt"
    /usr/lib/bbhyper/bbhyper-compute backup verify --repository "$backup_file_repository" --id "$backup_file_point" \
        --expect-manifest "$backup_file_manifest" > "$temp/backup-file-verified"
    echo BBHYPER_INSTALLED_BACKUP_POINT_FILE_DOWNLOAD_OK
    echo BBHYPER_INSTALLED_BACKUP_DATA_DISK_FILE_DOWNLOAD_OK

    recovery_import_url="$origin/api/v1/hosts/$host/disk-imports"
    recovery_import_body() {
        python3 - "$temp/recovery-disks" "$vm" "$1" "$2" <<'PY'
import json
import re
import sys

file, vm, operation, mode = sys.argv[1:]
with open(file) as handle:
    disk, = (row for row in json.load(handle)["disks"] if row["vmId"] == vm and row["name"] == "disk.qcow2")
assert disk["retired"] and re.fullmatch(r"[a-f0-9]{64}", disk["revision"]), disk
revision = disk["revision"]
if mode == "stale":
    revision = ("1" if revision[0] == "0" else "0") + revision[1:]
print(json.dumps({
    "id": operation, "name": "CI VM recovered", "vcpus": 1, "memoryMiB": 256, "diskBus": "sata",
    "source": {"name": "disk.qcow2", "revision": revision, "virtualBytes": disk["sizeBytes"], "recovery": {"vmId": vm}},
}))
PY
    }
    rejected_recovery=$(< /proc/sys/kernel/random/uuid)
    rejected_recovery_body=$(recovery_import_body "$rejected_recovery" stale)
    network_request --data-binary "$rejected_recovery_body" "$recovery_import_url" > /dev/null
    if wait_job "$rejected_recovery" "$temp/rejected-recovery" 2>/dev/null; then
        echo 'A stale disk revision created a recovered VM.' >&2
        exit 1
    fi
    grep -Fq '"errorCode":"vm_import_changed"' "$temp/rejected-recovery"
    test ! -e "/etc/bbhyper/vms/$rejected_recovery.json"
    recovered_vm=$(< /proc/sys/kernel/random/uuid)
    recovery_body=$(recovery_import_body "$recovered_vm" current)
    network_request --data-binary "$recovery_body" "$recovery_import_url" > /dev/null
    wait_job "$recovered_vm" "$temp/recovered-vm-job"
    grep -Fq "\"vmId\":\"$recovered_vm\"" "$temp/recovered-vm-job"
    test "$(systemctl show -p ActiveState --value "bbhyper-vm@$recovered_vm.service")" = inactive
    python3 - "$recovered_vm" <<'PY'
import json
import sys
with open("/etc/bbhyper/vms/" + sys.argv[1] + ".json") as handle:
    vm = json.load(handle)
assert vm["name"] == "CI VM recovered" and not vm.get("networkVlan") and not vm.get("additionalNetworkAdapters"), vm
PY
    qemu-img compare -q -f qcow2 -F qcow2 "$kept_disk" "/var/lib/private/bbhyper-guest-$recovered_vm/disk.qcow2"
    network_request --data-binary "$recovery_body" "$recovery_import_url" > /dev/null
    wait_job "$recovered_vm" "$temp/recovered-vm-replay"
    cmp "$temp/recovered-vm-job" "$temp/recovered-vm-replay"
    sha256sum --status -c "$temp/kept-disk.sha256"
    echo BBHYPER_INSTALLED_RECOVERY_DISK_IMPORT_OK

    purge_vm=$(< /proc/sys/kernel/random/uuid)
    manual_library="$store/bbh-ci-delete-keep.iso"
    install -m 0644 "$probe" "$manual_library"
    sha256sum "$manual_library" > "$temp/manual-library.sha256"
    printf '{"id":"%s","name":"CI VM purge","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":true,"iso":"bbh-ci-delete-keep.iso"}' \
        "$purge_vm" > "$temp/purge-vm"
    create "$temp/purge-vm" > "$temp/purge-vm-accepted"
    wait_job "$purge_vm" "$temp/purge-vm-job"
    purge_disk="/var/lib/bbhyper-guest-$purge_vm/disk.qcow2"
    test -s "$purge_disk"
    purge_unit="bbhyper-vm@$purge_vm.service"
    systemctl kill --kill-whom=main --signal=KILL "$purge_unit"
    for ((waited=0; waited<12; waited++)); do
        if systemctl is-failed --quiet "$purge_unit"; then break; fi
        sleep 1
    done
    systemctl is-failed --quiet "$purge_unit"
    purge_revision=$(read_vm_revision "$purge_vm")
    test "${#purge_revision}" -eq 64
    purge_id=$(< /proc/sys/kernel/random/uuid)
    queue_delete "$purge_vm" "$purge_id" "$purge_revision" "CI VM purge" delete
    wait_job "$purge_id" "$temp/purge-job"
    grep -Fq '"disk":"removed"' "$temp/purge-job"
    test ! -e "/etc/bbhyper/vms/$purge_vm.json"
    test ! -e "$purge_disk"
    test "$(systemctl show -p ActiveState --value "$purge_unit")" = inactive
    sha256sum --status -c "$temp/manual-library.sha256"
    request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/after-delete"
    if grep -Fq "\"externalId\":\"$purge_vm\"" "$temp/after-delete" || grep -Fq "\"externalId\":\"$vm\"" "$temp/after-delete"; then
        echo "Deleted guest remained in the inventory" >&2
        exit 1
    fi
    echo BBHYPER_VM_DELETE_OK
fi
if ((graphical_failure != 0)); then
    exit 1
fi

restart_request() {
    request -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' "$@"
}
boot=$(< /proc/sys/kernel/random/boot_id)
request -b "$cookiejar" "$origin/api/v1/inventory" > "$temp/pre-restart-inventory"
grep -Fq "\"hostRestartBootId\":\"$boot\"" "$temp/pre-restart-inventory"
systemctl stop 'bbhyper-vm@*.service' 'bbhyper-container@*.service'
systemd-run --quiet --collect --unit=bbh-ci-restart-blocker --property=Type=exec --property=RuntimeMaxSec=90s \
    /usr/bin/qemu-system-x86_64 -S -display none -nic none -machine accel=tcg -m 32
blocked_restart=$(< /proc/sys/kernel/random/uuid)
restart_url="$origin/api/v1/hosts/$host/restart"
printf '{"operationId":"%s","bootId":"%s","confirmed":true}' "$blocked_restart" "$boot" > "$temp/blocked-restart"
restart_request --data-binary "@$temp/blocked-restart" "$restart_url" > "$temp/accepted-blocked-restart"
for ((waited=0; waited<40; waited++)); do
    request -b "$cookiejar" "$origin/api/v1/jobs/$blocked_restart" > "$temp/blocked-restart-job"
    if grep -Fq '"status":"failed"' "$temp/blocked-restart-job"; then break; fi
    sleep 1
done
grep -Fq '"errorCode":"host_restart_workloads_active"' "$temp/blocked-restart-job"
test "$(< /proc/sys/kernel/random/boot_id)" = "$boot"
test ! -e /run/bbh-update-reboot
systemctl stop bbh-ci-restart-blocker.service
echo BBHYPER_HOST_RESTART_GUEST_GUARD_OK

install -d -m 0700 "$restart_probe"
install -m 0600 "$cookiejar" "$restart_probe/session"
if [[ -c /dev/kvm && -f $store/bbh-ci-graphical.iso ]]; then
    encrypted_reboot create
    # Put one dependency on the separate CI disk and keep the other two on
    # the default library. No real device is accepted by the CiStore setup.
    boot_media='"iso":"bbh-ci-graphical.iso"'
    if [[ -b $ci_disk ]]; then
        selected_iso="$store/bbh-ci-graphical.iso"
        selected_name="ci-restart-$storage_id.iso"
        selected_path="/mnt/bbhyper-backup-volumes/CiStore/.bbhyper-iso/$selected_name"
        selected_size=$(stat -c %s "$selected_iso")
        read -r selected_digest _ < <(sha256sum "$selected_iso")
        selected_url="$origin/api/v1/hosts/$host/iso-uploads/$(< /proc/sys/kernel/random/uuid)"
        selected_args=(-b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf")
        selected_begin=$(printf '{"action":"begin","name":"%s","size":%s,"sha256":"%s","storageId":"%s"}' "$selected_name" "$selected_size" "$selected_digest" "$storage_id")
        selected_control() {
            request "${selected_args[@]}" -H 'Content-Type: application/json' --data-binary "$1" "$selected_url"
        }
        selected_control "$selected_begin" > "$temp/selected-ready"
        grep -Fq '"offset":0' "$temp/selected-ready"
        for ((pos=0; pos<selected_size; pos+=4194304)); do
            dd if="$selected_iso" of="$temp/selected-chunk" bs=4M skip="$((pos/4194304))" count=1 status=none
            request -X PUT "${selected_args[@]}" -H 'Content-Type: application/octet-stream' \
                -H "Upload-Offset: $pos" -H "Upload-Storage: $storage_id" \
                --data-binary "@$temp/selected-chunk" "$selected_url" > "$temp/selected-sent"
            if ((pos == 0)); then
                selected_control "$selected_begin" > "$temp/selected-resumed"
                cmp "$temp/selected-sent" "$temp/selected-resumed"
            fi
        done
        selected_control "$(printf '{"action":"finish","storageId":"%s"}' "$storage_id")" > "$temp/selected-receipt"
        grep -Fq "\"storageId\":\"$storage_id\"" "$temp/selected-receipt"
        grep -Fq '"verified":true' "$temp/selected-receipt"
        cmp "$selected_iso" "$selected_path"
        if [[ -x $cache_probe ]]; then
            BBHYPER_CI_SELECTED_STORE="$storage_id" BBHYPER_CI_ISO_PROBE="$selected_path" \
                "$cache_probe" -test.run '^TestInstalledSelectedISOSources$' -test.v -test.timeout 2m
            echo BBHYPER_SELECTED_ISO_SOURCES_OK
        fi
        test ! -e "$store/$selected_name"
        printf '%s  %s\n' "$selected_digest" "$selected_path" > "$restart_probe/datastore.sha256"
        boot_media=$(printf '"iso":"%s","isoStorageId":"%s"' "$selected_name" "$storage_id")
    fi
    dependency='[]'
    delay=8
    for index in 0 1 2; do
        id=$(< /proc/sys/kernel/random/uuid)
        name="CI VM lifecycle $index"
        printf '{"id":"%s","name":"%s","vcpus":1,"memoryMiB":384,"diskGiB":1,"start":false,%s}' \
            "$id" "$name" "$boot_media" > "$temp/auto-vm"
        boot_media='"iso":"bbh-ci-graphical.iso"'
        create "$temp/auto-vm" > "$temp/auto-created"
        wait_job "$id" "$temp/auto-create-job"
        revision=$(/usr/lib/bbhyper/bbhyper-compute definition-revision "$id")
        operation=$(< /proc/sys/kernel/random/uuid)
        request -X PATCH -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
            --data-binary "$(printf '{"id":"%s","revision":"%s","name":"%s","vcpus":1,"memoryMiB":384,"networkVlan":0,"startPolicy":{"autostart":true,"delaySeconds":%s,"dependencies":%s}}' "$operation" "$revision" "$name" "$delay" "$dependency")" \
            "$origin/api/v1/hosts/$host/vms/$id/configuration" > "$temp/auto-configured"
        wait_job "$operation" "$temp/auto-configure-job"
        test "$(systemctl show -p ActiveState --value "bbhyper-vm@$id.service")" = inactive
        printf '%s\n' "$id" >> "$restart_probe/ordered-vms"
        dependency="[\"$id\"]"
        delay=0
    done
elif [[ -c /dev/kvm ]]; then
    auto_vm=$(< /proc/sys/kernel/random/uuid)
    printf '{"id":"%s","name":"CI VM autostart","vcpus":1,"memoryMiB":128,"diskGiB":1,"start":false}' "$auto_vm" > "$temp/auto-vm"
    create "$temp/auto-vm" > "$temp/auto-created"
    wait_job "$auto_vm" "$temp/auto-create-job"
    revision=$(/usr/lib/bbhyper/bbhyper-compute definition-revision "$auto_vm")
    operation=$(< /proc/sys/kernel/random/uuid)
    request -X PATCH -b "$cookiejar" -H "Origin: $origin" -H "X-CSRF-Token: $csrf" -H 'Content-Type: application/json' \
        --data-binary "$(printf '{"id":"%s","revision":"%s","name":"CI VM autostart","vcpus":1,"memoryMiB":128,"networkVlan":0,"startPolicy":{"autostart":true,"delaySeconds":8}}' "$operation" "$revision")" \
        "$origin/api/v1/hosts/$host/vms/$auto_vm/configuration" > "$temp/auto-configured"
    wait_job "$operation" "$temp/auto-configure-job"
    test "$(systemctl show -p ActiveState --value "bbhyper-vm@$auto_vm.service")" = inactive
    printf '%s\n' "$auto_vm" > "$restart_probe/autostart-vm"
fi
operation=$(< /proc/sys/kernel/random/uuid)
printf '%s\n' "$boot" > "$restart_probe/previous-boot"
printf '%s\n' "$host" > "$restart_probe/host"
printf '%s\n' "$operation" > "$restart_probe/operation"
printf '{"operationId":"%s","bootId":"%s","confirmed":true}' "$operation" "$boot" > "$restart_probe/request"
restart_request --data-binary "@$restart_probe/request" "$restart_url" > "$temp/accepted-restart"
grep -Fq "\"id\":\"$operation\"" "$temp/accepted-restart"
echo BBHYPER_HOST_RESTART_QUEUED
