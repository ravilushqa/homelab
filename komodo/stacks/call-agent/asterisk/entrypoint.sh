#!/bin/bash
# Renders the config templates with the secrets from the environment. Nothing is echoed.
set -euo pipefail
: "${AMI_SECRET:?}" "${TELEKOM_NUMBER:?}"
# Without a password, sign in as the line itself: Telekom identifies its own
# access line and ignores what is sent with this user name.
if [ -z "${TELEKOM_PASSWORD:-}" ]; then
  TELEKOM_AUTH_USER=anonymous@t-online.de
  TELEKOM_PASSWORD=anonymous
fi
export TELEKOM_PASSWORD TELEKOM_AUTH_USER="${TELEKOM_AUTH_USER:-$TELEKOM_NUMBER}"
export TELEKOM_SERVER="${TELEKOM_SERVER:-tel.t-online.de}"
export TELEKOM_VERIFY_TLS="${TELEKOM_VERIFY_TLS:-yes}"
# ";" starts a comment in Asterisk config files
for v in AMI_SECRET TELEKOM_NUMBER TELEKOM_PASSWORD TELEKOM_AUTH_USER; do
  export "$v=${!v//;/\\;}"
done
vars='$AMI_SECRET $TELEKOM_NUMBER $TELEKOM_PASSWORD $TELEKOM_AUTH_USER $TELEKOM_SERVER $TELEKOM_VERIFY_TLS'
umask 077
mkdir -p /var/run/asterisk
for f in /etc/asterisk-templates/*.conf; do
  envsubst "$vars" < "$f" > "/etc/asterisk/$(basename "$f")"
done
chown -R asterisk:asterisk /etc/asterisk /var/run/asterisk /var/lib/asterisk /var/log/asterisk /var/spool/asterisk 2>/dev/null || true
exec asterisk -f -n -U asterisk -G asterisk
