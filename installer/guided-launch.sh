# Sourced by the installer after the console and frontend are initialized.
case " $(cat /proc/cmdline) " in
    *" bbhyper.guided=1 "*) ;;
    *) return 0 ;;
esac

BBHYPER_SETUP_DIR=/run/bbhyper-installer
export BBHYPER_SETUP_DIR
mkdir -p -m 0700 "$BBHYPER_SETUP_DIR"
if [ ! -f "$BBHYPER_SETUP_DIR/guided" ]; then
    export FRONTEND_BACKGROUND=dark
    LC_CTYPE=C.UTF-8 debconf -o d-i /usr/lib/bbhyper-installer/wizard
    test -s "$BBHYPER_SETUP_DIR/answers"
    debconf-set-selections "$BBHYPER_SETUP_DIR/answers"
    rm -f -- "$BBHYPER_SETUP_DIR/answers"
    touch "$BBHYPER_SETUP_DIR/guided"
fi
