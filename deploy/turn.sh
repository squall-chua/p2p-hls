#!/bin/sh
# Starts coturn. Used by compose.yml (--profile turn).
set -eu
: "${TURN_PASSWORD:?set TURN_PASSWORD in .env}"

# Cloud VMs usually only have a private address; peers must be given the public one.
# hostname -I lists the primary address first.
private=$(hostname -I | awk '{print $1}')
public=$(detect-external-ip) # honours REAL_EXTERNAL_IP

# Users must not reach your LAN through the relay, so private ranges are denied.
# The one exception is this server itself: two relayed peers talk via its address.
exec turnserver \
	--listening-port=3478 --listening-ip="$private" --relay-ip="$private" \
	--external-ip="$public/$private" \
	--realm="$DOMAIN" --lt-cred-mech --user="$TURN_USER:$TURN_PASSWORD" \
	--fingerprint --no-tls --no-tcp-relay --no-multicast-peers --log-file=stdout \
	--allowed-peer-ip="$private" \
	--denied-peer-ip=0.0.0.0-0.255.255.255 \
	--denied-peer-ip=10.0.0.0-10.255.255.255 \
	--denied-peer-ip=100.64.0.0-100.127.255.255 \
	--denied-peer-ip=127.0.0.0-127.255.255.255 \
	--denied-peer-ip=169.254.0.0-169.254.255.255 \
	--denied-peer-ip=172.16.0.0-172.31.255.255 \
	--denied-peer-ip=192.168.0.0-192.168.255.255 \
	--denied-peer-ip=::1 \
	--denied-peer-ip=fc00::-fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff \
	--denied-peer-ip=fe80::-febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff
