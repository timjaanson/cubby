#!/bin/sh
# Runs the JS client checks against a fresh local server:
#   kv.test.mjs   kv.js end to end: private spaces, invites, owners, watch
#   live.test.mjs kv.js with live: true, over the WebSocket
#   pulse.test.mjs pulses, over HTTP and live
#   presence.test.mjs last wills and presence, over live and HTTP
#   inbox.test.mjs to/, inbox/ and bans
#   devices.test.mjs pairing codes, accept, sign out
#   spaces.test.mjs visitor().spaces() and db.batch()
#   qr.test.mjs   share.js's QR encoder, decoded back with jsQR
#   enroll.test.mjs only creators create: guests, invites, #enroll=, #pair=; db.claim()
# Needs Go, Node 20+ and npm. Nothing here goes into the binary.
set -eu
cd "$(dirname "$0")"
[ -d node_modules/jsqr ] || npm install --silent --no-audit --no-fund
tmp=$(mktemp -d)
pid= pid2=
trap 'kill $pid $pid2 2>/dev/null; rm -rf "$tmp"' EXIT
(cd ../.. && go build -o "$tmp/cubby" .)
port=28990
# Every check makes its own visitors, more than the default limit per address,
# and they start spaces without invites, so this server lets anyone.
# enroll.test.mjs gets one with the default, on the port below (28991 is
# for the browser checks).
printf '[server]\ncreate = "anyone"\n[limits]\nvisitors_per_ip_per_hour = 1000\n' > "$tmp/cubby.toml"
"$tmp/cubby" serve --listen $port --data "$tmp/data" --config "$tmp/cubby.toml" --quiet &
pid=$!
sleep 1
S=http://localhost:$port
curl -fsS $S/kv.js > "$tmp/kv.mjs"
sed 's#from "./kv.js"#from "./kv.mjs"#' ../../web/share.js > "$tmp/share.mjs"
S=$S MOD="$tmp/kv.mjs" node kv.test.mjs
S=$S MOD="$tmp/kv.mjs" node live.test.mjs
S=$S MOD="$tmp/kv.mjs" node pulse.test.mjs
S=$S MOD="$tmp/kv.mjs" node presence.test.mjs
S=$S MOD="$tmp/kv.mjs" node inbox.test.mjs
S=$S MOD="$tmp/kv.mjs" node devices.test.mjs
S=$S MOD="$tmp/kv.mjs" node spaces.test.mjs
MOD="$tmp/share.mjs" node qr.test.mjs
printf '[limits]\nvisitors_per_ip_per_hour = 1000\n' > "$tmp/invite.toml"
"$tmp/cubby" serve --listen $((port - 1)) --data "$tmp/data2" --config "$tmp/invite.toml" --quiet &
pid2=$!
sleep 1
code=$("$tmp/cubby" admin enroll --data "$tmp/data2" 2>/dev/null)
code2=$("$tmp/cubby" admin enroll --data "$tmp/data2" 2>/dev/null)
S=http://localhost:$((port - 1)) CODE=$code CODE2=$code2 MOD="$tmp/kv.mjs" node enroll.test.mjs
