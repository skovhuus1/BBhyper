#!/usr/bin/env python3
"""Use real Linux routes in isolated network namespaces."""

import argparse
import contextlib
from importlib.machinery import SourceFileLoader
from importlib.util import module_from_spec, spec_from_loader
import os
from pathlib import Path
import signal
import subprocess
import tempfile
import time
import unittest
from unittest.mock import patch


path = Path(__file__).resolve().parents[1] / "host-os/rootfs/usr/lib/bbhyper/bbhyper-management-gateway"
loader = SourceFileLoader("bbhyper_management_gateway", str(path))
spec = spec_from_loader(loader.name, loader)
gateway = module_from_spec(spec)
loader.exec_module(gateway)


class GatewayWatchdog(unittest.TestCase):
    old_gateway = "192.0.2.1"
    bad_gateway = "192.0.2.99"
    other_gateway = "192.0.2.3"
    fixture = b"auto bbhm0\niface bbhm0 inet static\n    address 192.0.2.2/24\n    gateway 192.0.2.1\n"

    def setUp(self):
        if os.geteuid() != 0:
            self.skipTest("requires isolated Linux namespaces and root")
        temp = self.enterContext(tempfile.TemporaryDirectory())
        root = Path(temp)
        self.enterContext(patch.multiple(gateway, ROOT=root / "journal", INTERFACES=root / "interfaces", DEADLINE=2))
        self.addCleanup(self.restore_route)
        gateway.INTERFACES.write_bytes(self.fixture)
        self.original_command = gateway.command
        self.enterContext(patch.object(gateway, "command", side_effect=self.command))
        self.timer_active = True
        self.set_gateway(self.old_gateway)
        self.before = gateway.read_route()

    def restore_route(self):
        self.set_gateway(self.old_gateway)

    def command(self, *args):
        if args == ("/usr/bin/systemctl", "is-active", "--quiet", gateway.TIMER):
            if not self.timer_active:
                raise subprocess.CalledProcessError(3, args)
            return ""
        if args == ("/usr/bin/systemctl", "is-active", "--quiet", "networking.service"):
            return ""
        return self.original_command(*args)

    def set_gateway(self, address):
        subprocess.run(["ip", "-4", "route", "replace", "default", "via", address, "dev", "bbhm0", "proto", "static"],
                       check=True, timeout=5)

    def call(self, operation, **args):
        return gateway.manage(argparse.Namespace(action=operation, **args))

    def stage(self, address):
        plan = self.call("preview", gateway=address)
        self.assertEqual(self.call("status")["status"], "idle")
        return self.call("apply", gateway=address, revision=plan["revision"])

    def reachable(self):
        return subprocess.run(["ping", "-n", "-c", "1", "-W", "1", "198.51.100.10"], stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL, stdin=subprocess.DEVNULL, timeout=3).returncode == 0

    def test_deadline_restores_connectivity_after_client_exit(self):
        self.assertTrue(self.reachable())
        revision = self.call("preview", gateway=self.bad_gateway)["revision"]
        read, write = os.pipe()
        pid = os.fork()
        if pid == 0:
            os.close(read)
            try:
                state = self.call("apply", gateway=self.bad_gateway, revision=revision)
                os.write(write, state["status"].encode("ascii"))
                signal.pause()
            finally:
                os._exit(1)
        os.close(write)
        try:
            with os.fdopen(read, "rb") as client:
                self.assertEqual(client.read(len("pending")), b"pending")
        finally:
            with contextlib.suppress(ProcessLookupError):
                os.kill(pid, signal.SIGKILL)
            os.waitpid(pid, 0)
        self.assertTrue((gateway.ROOT / "pending").exists())
        self.assertFalse(self.reachable())
        self.assertEqual(gateway.INTERFACES.read_bytes(), self.fixture)
        time.sleep(2.1)
        self.assertEqual(self.call("watchdog")["status"], "rolled_back")
        self.assertFalse((gateway.ROOT / "pending").exists())
        self.assertEqual(gateway.read_route(), self.before)
        self.assertTrue(self.reachable())
        print("BBHYPER_MANAGEMENT_GATEWAY_LINK_RECOVERED", flush=True)

    def test_confirmation_persists_only_after_matching_operation(self):
        state = self.stage(self.other_gateway)
        self.assertTrue(self.reachable())
        with self.assertRaises(ValueError):
            self.call("confirm", id="wrong-operation")
        self.assertEqual(gateway.INTERFACES.read_bytes(), self.fixture)
        self.assertEqual(self.call("confirm", id=state["id"])["status"], "confirmed")
        self.assertIn(b"gateway 192.0.2.3", gateway.INTERFACES.read_bytes())
        self.assertEqual(self.call("confirm", id=state["id"])["status"], "confirmed")
        with patch.object(gateway, "boot_id", return_value="new-boot"):
            self.assertEqual(self.call("watchdog")["status"], "confirmed")
        self.assertEqual(gateway.read_route()["gateway"], self.other_gateway)

    def test_timer_is_required_and_stale_preview_cannot_change_route(self):
        plan = self.call("preview", gateway=self.bad_gateway)
        self.timer_active = False
        with self.assertRaises(subprocess.CalledProcessError):
            self.call("apply", gateway=self.bad_gateway, revision=plan["revision"])
        self.timer_active = True
        gateway.INTERFACES.write_bytes(self.fixture + b"# changed after preview\n")
        with self.assertRaisesRegex(ValueError, "Preview the change again"):
            self.call("apply", gateway=self.bad_gateway, revision=plan["revision"])
        self.assertEqual(gateway.read_route(), self.before)
        self.assertEqual(self.call("status")["status"], "idle")

    def test_pending_boot_uses_original_configuration(self):
        state = self.stage(self.other_gateway)
        self.set_gateway(self.old_gateway)
        with patch.object(gateway, "boot_id", return_value="new-boot"):
            self.assertEqual(self.call("watchdog")["status"], "rolled_back")
        self.assertEqual(gateway.INTERFACES.read_bytes(), self.fixture)
        self.assertEqual(gateway.read_route(), self.before)
        with self.assertRaises(ValueError):
            self.call("confirm", id=state["id"])

    def test_concurrent_route_change_is_not_overwritten(self):
        state = self.stage(self.bad_gateway)
        self.set_gateway(self.other_gateway)
        observed = self.call("rollback", id=state["id"])
        self.assertEqual(observed["status"], "needs_review")
        self.assertEqual(observed["reason"], "route_changed")
        self.assertEqual(gateway.read_route()["gateway"], self.other_gateway)
        self.set_gateway(self.old_gateway)
        self.assertEqual(self.call("rollback", id=state["id"])["status"], "rolled_back")


if __name__ == "__main__":
    unittest.main(verbosity=2)
