import argparse
import contextlib
import json
import os
from pathlib import Path
import re
import socket
import subprocess
import time
import uuid


def wait_for(description, check, timeout=30):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = check()
        if value:
            return value
        time.sleep(0.02)
    raise TimeoutError(description)


class QMP:
    def __init__(self, path):
        self.socket = socket.socket(socket.AF_UNIX)
        self.socket.settimeout(4)
        self.socket.connect(str(path))
        self.reader = self.socket.makefile("rb")
        assert "QMP" in json.loads(self.reader.readline())
        self.run("qmp_capabilities")

    def close(self):
        self.reader.close()
        self.socket.close()

    def run(self, command, **arguments):
        request = {"execute": command, "arguments": arguments}
        self.socket.sendall((json.dumps(request) + "\n").encode())
        while True:
            reply = json.loads(self.reader.readline())
            if "error" in reply:
                raise RuntimeError(f"{command}: {reply['error']}")
            if "return" in reply:
                return reply["return"]


def writes(serial):
    if not serial.exists():
        return []
    return [int(number) for number in re.findall(rb"BBH_WRITE (\d+)\r?\n", serial.read_bytes())]


def migration_state(qmp):
    result = qmp.run("query-migrate")
    if result.get("status") == "failed":
        raise RuntimeError(result)
    return result


def assert_disk_integrity(image, latest):
    with image.open("rb") as disk:
        sequences = []
        for slot in range(64):
            data = disk.read(4096)
            sequence = int(data[:20])
            sequences.append(sequence)
            expected = f"{sequence:020}".encode() + b"\0" + bytes([sequence & 0xFF]) * (4096 - 21)
            assert sequence % 64 == slot and data == expected, f"disk content differs at sequence {sequence}"
        # A stopped guest may have persisted the next write before reporting it.
        newest = max(sequences)
        assert newest in (latest, latest + 1)
        assert sorted(sequences) == list(range(newest - 63, newest + 1))


def run(scratch, scenario):
    disk = scratch / "disk.raw"
    vm = str(uuid.uuid4())
    operation = str(uuid.uuid4())
    with disk.open("wb") as handle:
        handle.truncate(8 * 1024 * 1024)

    with contextlib.ExitStack() as stack:
        def start(role, label=None):
            label = label or role
            qmp_socket = scratch / f"{label}.qmp"
            serial = scratch / f"{label}.serial"
            log = stack.enter_context((scratch / f"{label}.log").open("w"))
            command = [
                "qemu-system-x86_64", "-nodefaults", "-machine", "pc-q35-10.0,accel=kvm",
                "-cpu", "qemu64,vmx=off,svm=off", "-smp", "2", "-m", "192", "-display", "none", "-no-reboot",
                "-kernel", str(scratch.parent / "vmlinuz"), "-initrd", str(scratch.parent / "workload.img"),
                "-append", "rdinit=/init console=ttyS0 panic=-1 quiet", "-serial", f"file:{serial}",
                "-qmp", f"unix:{qmp_socket},server=on,wait=off",
                "-drive", f"if=none,id=guest-disk,file={disk},format=raw,cache=none",
                "-device", "virtio-blk-pci,drive=guest-disk,id=virtio-disk",
            ]
            if role == "target":
                command = ["/usr/bin/env", "BBHYPER_TEST_MIGRATION_QEMU_ARGUMENTS=" + json.dumps(command[1:]),
                           os.environ["BBHYPER_TEST_MIGRATION_MONITOR"], "-test.run=^TestNativeQMPIncomingLaunch$"]
            namespace = os.environ[f"BBH_MIG_{role.upper()}_NAMESPACE"]
            command = ["ip", "netns", "exec", namespace, *command]
            suffix = "-retry" if label == "retry-target" else ""
            unit = f"bbh-migration-{role}-{vm}{suffix}.service"
            command = ["systemd-run", "--quiet", "--wait", "--pipe", "--unit", unit, *command]
            process = subprocess.Popen(command, stdout=log, stderr=log)

            def cleanup():
                if process.poll() is None:
                    subprocess.run(["systemctl", "stop", unit], check=False, timeout=10,
                                   stdout=log, stderr=log)
                if process.poll() is None:
                    process.terminate()
                    try:
                        process.wait(timeout=3)
                    except subprocess.TimeoutExpired:
                        process.kill()
                        process.wait()

            stack.callback(cleanup)

            def ready():
                if process.poll() is not None:
                    raise RuntimeError(f"{role} failed: {log.name}\n{Path(log.name).read_text()}")
                return qmp_socket.exists()

            wait_for(f"{role} QMP startup", ready)
            invocation = subprocess.check_output(["systemctl", "show", "--value", "--property=InvocationID", unit],
                                                 text=True, timeout=5).strip()
            return process, qmp_socket, serial, unit, invocation

        source_process, source_socket, source_serial, source_unit, source_invocation = start("source")
        wait_for("source guest writing", lambda: len(writes(source_serial)) >= 68, 60)
        target_process, target_socket, target_serial, target_unit, target_invocation = start("target")

        def run_unit_step(test_name, unit, invocation, monitor, action, **extra):
            environment = dict(os.environ)
            environment.update(
                BBHYPER_TEST_MIGRATION_UNIT_ACTION=action,
                BBHYPER_TEST_MIGRATION_UNIT_VM=vm,
                BBHYPER_TEST_MIGRATION_UNIT_OPERATION=operation,
                BBHYPER_TEST_MIGRATION_UNIT_NAME=unit,
                BBHYPER_TEST_MIGRATION_UNIT_INVOCATION=invocation,
                BBHYPER_TEST_MIGRATION_UNIT_JOURNAL=str(scratch),
                BBHYPER_TEST_MIGRATION_UNIT_MONITOR=str(monitor),
                **extra,
            )
            subprocess.run([os.environ["BBHYPER_TEST_MIGRATION_MONITOR"], f"-test.run=^{test_name}$"],
                           env=environment, timeout=15, check=True)

        def fence_source(action):
            run_unit_step("TestNativeLiveMigrationSourceFenceProcess", source_unit, source_invocation,
                          source_socket, action)

        def prepare_source(action):
            run_unit_step("TestNativeLiveMigrationPrepareSource", source_unit, source_invocation,
                          source_socket, action)

        def cancel_source(action):
            run_unit_step("TestNativeLiveMigrationSourceCancellation", source_unit, source_invocation,
                          source_socket, action)

        def cutover_source(action):
            run_unit_step("TestNativeLiveMigrationSourceCutover", source_unit, source_invocation,
                          source_socket, action)

        def activate_target(action):
            run_unit_step("TestNativeLiveMigrationDestinationActivation", target_unit, target_invocation,
                          target_socket, action)

        before = writes(source_serial)[-1]
        prepare_source("prepare")
        print("BBH_MIGRATION_SOURCE_INVOCATION_CONFIRMED", flush=True)
        fence_source("before-completion")
        activate_target("before-completion")
        wait_for("source still runs before the cutover", lambda: writes(source_serial)[-1] > before)
        if scenario == "discard":
            cutover_source("not-ready")
            cancel_source("without-transfer")
            before_discard = writes(source_serial)[-1]
            run_unit_step("TestNativeLiveMigrationDestinationDiscard", target_unit, target_invocation,
                          target_socket, "discard")
            target_process.wait(timeout=5)
            wait_for("source keeps writing after receiver cleanup", lambda: writes(source_serial)[-1] > before_discard)
            assert not writes(target_serial)
            print("BBH_MIGRATION_CANCEL_DESTINATION_DISCARDED", flush=True)
            return

        def start_endpoint(side, descriptor, monitor, credentials, destination="", *, unit="", bundle=""):
            environment = dict(os.environ)
            environment.update(
                BBHYPER_TEST_QMP_MIGRATION_FD=str(descriptor),
                BBHYPER_TEST_QMP_MIGRATION_ROLE=side,
                BBHYPER_TEST_QMP_MIGRATION_OPERATION=operation,
                BBHYPER_TEST_QMP_MIGRATION_MONITOR=str(monitor),
                BBHYPER_TEST_QMP_MIGRATION_UNIT=unit,
                BBHYPER_TEST_QMP_MIGRATION_BUNDLE=str(bundle),
                BBHYPER_TEST_QMP_MIGRATION_CREDS=str(credentials),
                BBHYPER_TEST_QMP_MIGRATION_NAME=destination,
            )
            subprocess.run([os.environ["BBHYPER_TEST_MIGRATION_MONITOR"],
                            "-test.run=^TestNativeQMPMigrationEndpoint$"],
                           env=environment, pass_fds=(descriptor,), timeout=15, check=True)

        def direct_endpoint(side, unit, monitor, bundle, ipv6):
            environment = dict(os.environ)
            environment.update(
                BBHYPER_TEST_MIGRATION_PEER_BUNDLE=str(bundle),
                BBHYPER_TEST_MIGRATION_IPV6="1" if ipv6 else "0",
                BBHYPER_TEST_QMP_MIGRATION_UNIT=unit,
                BBHYPER_TEST_QMP_MIGRATION_MONITOR=str(monitor),
            )
            namespace = os.environ[f"BBH_MIG_PEER_{side.upper()}_NAMESPACE"]
            return subprocess.Popen(["ip", "netns", "exec", namespace, os.environ["BBHYPER_TEST_MIGRATION_MONITOR"],
                                     "-test.run=^TestNativeLiveMigrationPeerTransport$"], env=environment)

        def connect_direct(target_monitor, target_unit, credentials, *, ipv6=False):
            receiver = direct_endpoint("target", target_unit, target_monitor, credentials / "server.json", ipv6)
            try:
                def offer_ready():
                    if receiver.poll() is not None:
                        raise RuntimeError("receiver exited before creating its offer")
                    return (credentials / "peer-offer.json").exists()

                wait_for("direct TCP receiver offer", offer_ready, 5)
                sender = direct_endpoint("source", source_unit, source_socket, credentials / "client.json", ipv6)
                try:
                    assert sender.wait(timeout=20) == 0
                    assert receiver.wait(timeout=20) == 0
                finally:
                    if sender.poll() is None:
                        sender.kill()
                        sender.wait()
            finally:
                if receiver.poll() is None:
                    receiver.kill()
                    receiver.wait()
            print(f"BBH_MIGRATION_DIRECT_TCP_PEER_AUTHENTICATED IPv{6 if ipv6 else 4}", flush=True)

        def connect(target_monitor, target_unit, target_invocation, fault="", *, replacement=False):
            run_unit_step("TestNativeLiveMigrationTLSCredentials", source_unit, source_invocation, source_socket,
                          "issue-tls", BBHYPER_TEST_MIGRATION_TARGET_INVOCATION=target_invocation,
                          BBHYPER_TEST_MIGRATION_TARGET_UNIT=target_unit, BBHYPER_TEST_MIGRATION_TARGET_MONITOR=str(target_monitor),
                          BBHYPER_TEST_MIGRATION_WRONG_AUTHORITY="1" if fault == "wrong-ca" else "0",
                          BBHYPER_TEST_MIGRATION_CREDENTIAL_PERMISSIONS="1" if scenario == "commit" else "0",
                          BBHYPER_TEST_MIGRATION_TLS_REPLACEMENT="1" if replacement else "0")
            print("BBH_MIGRATION_TLS_KEYS_BOUND_TO_HOST_PROCESSES", flush=True)
            credentials = scratch / f"tls-{target_invocation}"
            if scenario == "commit":
                connect_direct(target_monitor, target_unit, credentials)
                return
            if scenario == "wrong-ca" and replacement:
                connect_direct(target_monitor, target_unit, credentials, ipv6=True)
                return
            name = "wrong-target" if fault == "wrong-name" else (credentials / "target-name").read_text()
            client = "other-client" if fault == "wrong-ca" else "client"
            # Both endpoints are connected outside the guests' namespaces.
            with socket.create_server(("127.0.0.1", 0)) as listener:
                with socket.create_connection(listener.getsockname(), timeout=4) as outgoing:
                    incoming, _ = listener.accept()
                    with incoming:
                        start_endpoint("target", incoming.fileno(), target_monitor, credentials / "server",
                                       unit=target_unit, bundle=credentials / "server.json")
                        start_endpoint("source", outgoing.fileno(), source_socket, credentials / client, name,
                                       unit=source_unit, bundle="" if fault else credentials / "client.json")
            if not fault:
                print("BBH_MIGRATION_RESERVED_STREAM_ATTACHED", flush=True)

        tls_fault = scenario if scenario in ("wrong-name", "wrong-ca") else ""
        connect(target_socket, target_unit, target_invocation, tls_fault)
        source = QMP(source_socket)
        stack.callback(source.close)
        if tls_fault:
            failure = wait_for("TLS identity must fail before switchover", lambda: observed_failure(source))
            assert "certificate" in failure.lower(), failure
            if tls_fault == "wrong-name":
                assert "wrong-target" in failure.lower(), failure
            previous = writes(source_serial)[-1]
            wait_for("source keeps writing after TLS rejection", lambda: writes(source_serial)[-1] > previous)
            assert not writes(target_serial)
            print(f"BBH_MIGRATION_TLS_IDENTITY_REJECTED {tls_fault} {failure}", flush=True)
            source.close()
            cutover_source("transfer-failed")
            subprocess.run(["systemctl", "stop", target_unit], check=True, timeout=10)
            target_process, target_socket, target_serial, target_unit, target_invocation = start("target", "retry-target")
            connect(target_socket, target_unit, target_invocation, replacement=True)
            source = QMP(source_socket)
            stack.callback(source.close)
        target = QMP(target_socket)
        stack.callback(target.close)
        wait_for("migration reaches pre-switchover", lambda: migration_state(source).get("status") == "pre-switchover")
        assert not source.run("query-status")["running"]
        assert not target.run("query-status")["running"]
        source.close()
        prepare_source("replay-at-cutover")
        print("BBH_MIGRATION_SOURCE_PREPARATION_REPLAY", flush=True)
        source = QMP(source_socket)
        stack.callback(source.close)
        cutover_start = time.monotonic()
        source_latest = writes(source_serial)[-1]
        if scenario == "cancel":
            source.close()
            cancel_source("wrong-invocation")
            cancel_source("wrong-operation")
            source = QMP(source_socket)
            stack.callback(source.close)
            assert migration_state(source).get("status") == "pre-switchover"
            source.close()
            cancel_source("cancel")
            source = QMP(source_socket)
            stack.callback(source.close)
            assert migration_state(source).get("status") == "cancelled"
            wait_for("cancelled source resumes writing", lambda: writes(source_serial)[-1] > source_latest)
            assert not writes(target_serial)
            print(f"BBH_MIGRATION_CANCEL_SOURCE_WRITES {source_latest} {writes(source_serial)[-1]}", flush=True)
            source.run("quit")
            source.close()
            assert source_process.wait(timeout=5) == 0
            cancel_source("replay")
            print("BBH_MIGRATION_SOURCE_CANCELLATION_REPLAY", flush=True)
            run_unit_step("TestNativeLiveMigrationTLSCleanup", source_unit, source_invocation, source_socket, "clean-tls")
            print("BBH_MIGRATION_TLS_KEYS_REMOVED", flush=True)
            return

        source.close()
        cutover_source("wrong-invocation")
        cutover_source("wrong-operation")
        cutover_source("ready")
        source = QMP(source_socket)
        stack.callback(source.close)
        assert migration_state(source).get("status") == "pre-switchover"
        source.close()
        cutover_source("continue")
        cutover_source("confirm-without-receipt")
        cutover_source("not-ready")
        source = QMP(source_socket)
        stack.callback(source.close)
        assert migration_state(source).get("status") == "completed"
        wait_for("target completed", lambda: migration_state(target).get("status") == "completed")
        assert source.run("query-status")["status"] == "postmigrate"
        assert not target.run("query-status")["running"]
        assert not writes(target_serial)
        assert_disk_integrity(disk, source_latest)
        source.close()
        cancel_source("after-cutover")
        fence_source("wrong-invocation")
        fence_source("wrong-operation")
        assert source_process.poll() is None
        fence_source("fence")
        assert source_process.wait(timeout=5) == 0
        cutover_source("replay-after-stop")
        print("BBH_MIGRATION_SOURCE_CUTOVER_REPLAY", flush=True)
        target.close()
        activate_target("wrong-invocation")
        activate_target("wrong-operation")
        assert not writes(target_serial)
        activate_target("activate")
        target = QMP(target_socket)
        stack.callback(target.close)
        first_destination = wait_for("destination first write", lambda: writes(target_serial))[0]
        elapsed_ms = round((time.monotonic() - cutover_start) * 1000)
        assert first_destination == source_latest + 1
        wait_for("destination sustained writes", lambda: len(writes(target_serial)) >= 16)
        target.run("stop")
        target.close()
        activate_target("replay")
        target = QMP(target_socket)
        stack.callback(target.close)
        assert not target.run("query-status")["running"]
        destination_writes = writes(target_serial)
        assert destination_writes == list(range(first_destination, destination_writes[-1] + 1))
        assert len(writes(source_serial)) == source_latest
        target.run("quit")
        assert target_process.wait(timeout=5) == 0
        activate_target("replay")
        print("BBH_MIGRATION_DESTINATION_ACTIVATION_REPLAY", flush=True)
        assert_disk_integrity(disk, destination_writes[-1])
        fence_source("replay")
        print("BBH_MIGRATION_SOURCE_EXIT_FENCE_REPLAY", flush=True)
        run_unit_step("TestNativeLiveMigrationTLSCleanup", source_unit, source_invocation, source_socket, "clean-tls")
        print("BBH_MIGRATION_TLS_KEYS_REMOVED", flush=True)
        if tls_fault:
            print("BBH_MIGRATION_TLS_RETRY_SAME_SOURCE", flush=True)
        print(f"BBH_MIGRATION_SHARED_DISK_INTEGRITY tls {source_latest} {first_destination} {destination_writes[-1]} {elapsed_ms}ms", flush=True)


def observed_failure(qmp):
    state = qmp.run("query-migrate")
    if state.get("status") == "failed":
        return state.get("error-desc", "Unknown QEMU migration failure")
    if state.get("status") in ("completed", "pre-switchover"):
        raise RuntimeError(f"TLS unexpectedly accepted the destination identity: {state}")
    return False


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("scratch", type=Path)
    parser.add_argument("scenario", choices=["cancel", "commit", "discard", "wrong-name", "wrong-ca"])
    args = parser.parse_args()
    if os.stat(args.scratch).st_mode & 0o077:
        raise RuntimeError("Private scratch directory required")
    run(args.scratch, args.scenario)
