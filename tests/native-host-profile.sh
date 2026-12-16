#!/bin/bash
set -euo pipefail
tmp=$(mktemp -d)
unit=bbh-profile-test-$$.service
cleanup(){
 systemctl stop "$unit" || true
 rm -f "/run/systemd/system/$unit"
 systemctl daemon-reload
 rm -rf "$tmp"
}
trap cleanup EXIT
printf '[Service]\nExecStart=/bin/sleep 120\n' > "/run/systemd/system/$unit"
systemctl daemon-reload
export PROFILE_UNIT=$unit PROFILE_STATE=$tmp/state
python3 - <<'PY'
import os,runpy
from pathlib import Path
p=runpy.run_path("backend/cmd/bbhyper-compute/profile.py")
state=Path(os.environ["PROFILE_STATE"])
unit=os.environ["PROFILE_UNIT"]
spec={"revision":1,"services":{unit:"active"}}
def apply():
    p["reconcile"](spec,p["digest"](spec,p["compare"](spec)),state)
apply()
p["run"]("systemctl","stop",unit)
assert p["compare"](spec)==[["services",unit,"inactive","active"]]
try:
    p["reconcile"](spec,"expired",state)
except ValueError:
    pass
else:
    raise RuntimeError("stale approval accepted")
assert p["compare"](spec)
apply()
assert not p["compare"](spec)
PY
