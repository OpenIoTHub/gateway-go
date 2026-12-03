#!/usr/bin/env bash

echo postinstall.sh
# The service runs as "nobody" and must be able to write its config back
# (gateway UUID and login tokens); otherwise every restart needs a new binding.
chown -R nobody /etc/gateway-go 2>/dev/null || true
systemctl daemon-reload || true
systemctl enable gateway-go || true
# restart rather than start, so that an upgrade picks up the new binary
systemctl restart gateway-go || true
