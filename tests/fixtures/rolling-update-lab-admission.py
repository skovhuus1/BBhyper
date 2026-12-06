"""Verify the disposable lab's N+1 policy with a real VM-start request."""

import json
import os
from pathlib import Path
import runpy
import shlex
from urllib.parse import urlsplit
from uuid import UUID, uuid4


lab = runpy.run_path(str(Path(__file__).with_name("rolling-update-lab-enroll.py")))
require = lab["require"]


def build_budgets(hosts, addresses, memory, vcpus):
    budgets = []
    for host, address in zip(hosts, addresses, strict=True):
        cpu, memory_kib = map(int, lab["ssh"](address, """nproc --all; awk '/^MemTotal:/ {print $2}' /proc/meminfo""").splitlines())
        require(cpu >= 2 * vcpus and memory_kib // 1024 >= 2 * memory + 512,
                f"The available capacity on {address} does not cover the VM and its reserve")
        budgets.append({"nodeId": host.identity["nodeId"], "available": {"vcpus": vcpus, "memoryMiB": memory},
                        "guestLimit": {"vcpus": 2 * vcpus, "memoryMiB": 2 * memory}})
    require(len(budgets) == 2 and len({budget["nodeId"] for budget in budgets}) == 2,
            "The N+1 lab requires two distinct compute hosts")
    return budgets


def set_admission(controller, cluster, expected, budgets):
    operation = str(uuid4())
    plan = {"failures": 1, "hosts": budgets}
    compute = "/usr/lib/bbhyper/bbhyper-compute"
    command = ["sudo", "-n", compute, "cluster-ha"]
    response = json.loads(lab["ssh"](controller, shlex.join([
        *command, "set-admission", "--cluster", cluster, "--operation", operation, "--expect-generation", str(expected),
    ]), input=json.dumps(plan) + "\n"))
    # Quorum persists host budgets in node ID order. Keep the fixture's
    # source/target order separate from the canonical admission receipt.
    canonical_plan = {"failures": plan["failures"], "hosts": sorted(budgets, key=lambda budget: budget["nodeId"])}
    require(response == {"clusterId": cluster, "generation": expected + 1, "operationId": operation, "plan": canonical_plan},
            "Quorum did not confirm the requested HA admission policy")
    observed = json.loads(lab["ssh"](controller, shlex.join([*command, "admission", cluster])))
    report = observed["report"]
    require(observed["admission"] == response and observed["quorumRevision"] > 0
            and report["covered"] and report["checkedScenarios"] == 3,
            "Quorum did not confirm N+1 for the two compute hosts")


def prove_reserve_and_start(api, hosts, addresses, request):
    controller = urlsplit(os.environ["BBHYPER_LAB_ORIGIN"]).hostname
    require(controller == "10.77.34.2", "The reserve test must use the disposable management server")
    require(lab["ssh"](controller, "sudo -n cat /etc/bbhyper/rolling-lab-role") == "all-in-one",
            "Expected the disposable management installation")
    cluster = str(UUID(os.environ["BBHYPER_LAB_CLUSTER_ID"]))
    source = hosts[0]
    budgets = build_budgets(hosts, addresses, request["memoryMiB"], request["vcpus"])
    restricted, peer = budgets
    smaller = {**restricted, "guestLimit": {**restricted["guestLimit"], "memoryMiB": restricted["guestLimit"]["memoryMiB"] - 1}}
    set_admission(controller, cluster, 0, [smaller, peer])
    power = {"id": str(uuid4()), "action": "start"}
    rejected = api.await_job(api.queue(source.path + "/power", power, "vm.power", source.id), 80, expected="failed")
    require(rejected["errorCode"] == "vm_ha_reserve", "Start VM was not rejected by the insufficient HA reserve")
    set_admission(controller, cluster, 1, budgets)
    power = {"id": str(uuid4()), "action": "start"}
    api.await_job(api.queue(source.path + "/power", power, "vm.power", source.id), 80)
    print("BBHYPER_ROLLING_LAB_HA_RESERVE_OK", source.vm, flush=True)
