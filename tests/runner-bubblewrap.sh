#!/bin/bash
set -euo pipefail

# Diskværktøjet kører med VM-diskens uprivilegerede ejer.
probe=(sudo -u nobody /usr/bin/bwrap --unshare-user --disable-userns --unshare-net
  --cap-drop ALL --ro-bind /usr /usr --symlink usr/lib /lib
  --symlink usr/lib64 /lib64 --remount-ro / -- /usr/bin/true)
if ! "${probe[@]}"; then
  sudo apparmor_parser -r <<'PROFILE'
abi <abi/4.0>,
profile bwrap /usr/bin/bwrap flags=(unconfined) {
  userns,
}
PROFILE
  "${probe[@]}"
fi
