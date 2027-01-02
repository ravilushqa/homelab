#!/bin/bash
set -euo pipefail
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=provider -keyout /etc/asterisk/key.pem -out /etc/asterisk/cert.pem 2>/dev/null
cp /test/provider/*.conf /etc/asterisk/
exec asterisk -f -n -vvv
