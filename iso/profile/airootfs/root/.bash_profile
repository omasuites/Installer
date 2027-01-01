# Autologin on tty1 lands in the installer. Other ttys get a plain shell.
if [ "$(tty)" = /dev/tty1 ] && [ -z "${FRISTAD_SESSION:-}" ]; then
    export FRISTAD_SESSION=1
    exec /usr/local/bin/fristad-session
fi
