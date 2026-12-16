#!/usr/bin/python
"""Manage a BBHyper VM storage policy on the automation controller."""
import json
from ansible.module_utils.basic import AnsibleModule


def main():
    module = AnsibleModule(argument_spec={
        "policy_id": {"type": "str", "required": True},
        "name": {"type": "str"},
        "state": {"type": "str", "choices": ["present", "absent"], "default": "present"},
        "media": {"type": "str", "choices": ["any", "solid-state"], "default": "any"},
        "minimum_free_gib": {"type": "int", "default": 0},
        "vdev_failures": {"type": "int", "default": 0},
        "pool_guids": {"type": "list", "elements": "str", "default": []},
        "automatic_balancing": {"type": "bool", "default": False},
    }, required_if=[("state", "present", ["name"])], supports_check_mode=True)
    p = module.params
    data = {"id": p["policy_id"], "name": p["name"] or "",
            "automaticBalancing": p["automatic_balancing"],
            "requirements": {"media": p["media"], "vdevFailures": p["vdev_failures"],
                             "minimumFreeGiB": p["minimum_free_gib"], "poolGuids": p["pool_guids"]}}
    op = p["state"]
    if module.check_mode:
        op = "check-absent" if op == "absent" else "check"
    cli = module.get_bin_path("bbhyper-automation", required=True)
    rc, out, err = module.run_command([cli, "policy", op], data=json.dumps(data))
    if rc:
        module.fail_json(msg=err.strip())
    module.exit_json(**json.loads(out))


if __name__ == "__main__":
    main()
