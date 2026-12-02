#!/bin/bash
set -euo pipefail
umask 077

if [[ $# != 6 ]]; then
    echo "Usage: check-upgrade-plan.sh INSTALLED_UPDATER INSTALLED_VERSION CANDIDATE_DIR CANDIDATE_VERSION CHANNEL PUBLIC_KEY" >&2
    exit 2
fi

updater=$(realpath -- "$1")
installed_version=$2
candidate=$(realpath -- "$3")
candidate_version=$4
channel=$5
public_key=$(realpath -- "$6")

work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT
install -d "$work/system/etc/bbhyper" "$work/system/usr/lib"
printf 'ID=debian\nVERSION_CODENAME=trixie\n' > "$work/system/usr/lib/os-release"
printf 'BBHyper %s\n' "$installed_version" > "$work/system/etc/bbhyper/version"

"$updater" plan-node --system-root "$work/system" --directory "$candidate" \
    --public-key "$public_key" --channel "$channel" > "$work/plan.json"
python3 - "$work/plan.json" "$candidate/release-manifest.json" "$installed_version" "$candidate_version" "$channel" <<'PYTHON'
import hashlib
import json
import sys
from pathlib import Path

plan = json.loads(Path(sys.argv[1]).read_bytes())
raw_manifest = Path(sys.argv[2]).read_bytes()
installed, version, channel = sys.argv[3:]
expected = (installed, version, channel, hashlib.sha256(raw_manifest).hexdigest())
observed = (plan["installedVersion"], plan["manifest"]["version"], plan["manifest"]["channel"], plan["id"])
if observed != expected:
    sys.exit("The installed updater planned a different release or system version.")
if not any(file["path"] == "etc/bbhyper/version" and file["action"] == "replace" for file in plan["files"]):
    sys.exit("The installed updater did not plan the version change.")
print(f"Verified the signed upgrade plan from {installed} to {version} with the installed updater.")
PYTHON
