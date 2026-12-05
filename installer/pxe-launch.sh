# Sourced from the installer when BBHyper is started from a prepared PXE tree.
pxe_url=
pxe_sha=
pxe_mac=
for arg in $(cat /proc/cmdline); do
    case "$arg" in
        bbhyper.pxe-url=*) pxe_url=${arg#*=} ;;
        bbhyper.pxe-sha256=*) pxe_sha=${arg#*=} ;;
        bbhyper.pxe-mac=*) pxe_mac=${arg#*=} ;;
    esac
done
[ -n "$pxe_url" ] || return 0

if ! /usr/lib/bbhyper-installer/pxe-media "$pxe_url" "$pxe_sha" "$pxe_mac"; then
    printf 'BBHYPER_PXE_INSTALLER_MEDIA_FAILED\n' >&2
    printf 'BBHyper could not verify or attach the PXE installation source.\n' >&2
    # Continue to the installer media prompt without an attached ISO.
fi
unset pxe_url pxe_sha pxe_mac
