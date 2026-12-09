#!/usr/bin/env bash
# One command to run the 3-node federation demo on a desktop:
#   ./deploy/federation/up.sh          # nodes on 127.0.0.1 only
#   ./deploy/federation/up.sh --lan    # also reachable from the LAN (plain HTTP)
#
# 1. Creates .env from .env.example on first run and fills every empty
#    secret with a random value (existing values are never changed).
# 2. Builds and starts the stack, waiting until all nodes are healthy.
# 3. Registers the full peer mesh at runtime: each node presents its own
#    federation key to its peers, and each peer holds only that key's hash.
#    Keys stay in .env (gitignored), never in node*.toml (#6032).
# 4. Prints the console URLs.
#
# Safe to re-run: the peer registration is an upsert.
set -euo pipefail

compose=(docker compose -f docker-compose.yml)
exposure="this machine only"
case "${1:-}" in
"") ;;
--lan)
    compose+=(-f docker-compose.lan.yml)
    exposure="this machine and the LAN (plain HTTP; use this machine's IP)"
    ;;
*) echo "usage: $0 [--lan]" >&2; exit 2 ;;
esac

cd "$(dirname "$0")"
# .env and .env.tmp hold secrets: create them owner-only from the start.
umask 077
command -v docker >/dev/null || { echo "up.sh: docker is required" >&2; exit 1; }
command -v curl >/dev/null || { echo "up.sh: curl is required" >&2; exit 1; }

[[ -f .env ]] || cp .env.example .env

# fill_secret NAME: give NAME a random value in .env unless it already has one.
fill_secret() {
    if grep -Eq "^$1=.+" .env; then
        return
    fi
    local value
    value=$(head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')
    if grep -Eq "^$1=" .env; then
        # Rewrite through a temp file: BSD and GNU sed -i differ.
        sed "s|^$1=.*|$1=$value|" .env >.env.tmp && mv .env.tmp .env
    else
        printf '%s=%s\n' "$1" "$value" >>.env
    fi
}
for n in 1 2 3; do
    fill_secret "MEMORA_NODE${n}_API_KEY"
    fill_secret "MEMORA_NODE${n}_FEDERATION_KEY"
done
chmod 600 .env

set -a
# shellcheck disable=SC1091
. ./.env
set +a

"${compose[@]}" up -d --build --wait

# Node IDs and compose-network URLs, matching node*.toml.
node_id() { echo "1d0e5a01-6c1b-4a7e-9f20-00000000000$1"; }
port() { echo "777$1"; }
var() { eval "echo \"\${$1}\""; }

# post_peer PORT API_KEY BODY: upsert a peer on the node at PORT. The key and
# body reach curl as a config on stdin (printf is a shell builtin), so no
# secret appears in any process's argv.
post_peer() {
    printf 'header = "Authorization: Bearer %s"\nheader = "Content-Type: application/json"\ndata-binary = "%s"\n' \
        "$2" "${3//\"/\\\"}" |
        curl -fsS -o /dev/null -X POST --config - "http://127.0.0.1:$1/v1/federation/peers"
}

# Node i calls peer j presenting its own federation key, and accepts j's
# calls by holding j's federation key (stored as a hash).
for i in 1 2 3; do
    for j in 1 2 3; do
        [[ $i == "$j" ]] && continue
        body=$(printf '{"node_id":"%s","name":"node%s","url":"http://memora-node%s:7777","api_key":"%s","inbound_key":"%s"}' \
            "$(node_id "$j")" "$j" "$j" "$(var "MEMORA_NODE${i}_FEDERATION_KEY")" "$(var "MEMORA_NODE${j}_FEDERATION_KEY")")
        post_peer "$(port "$i")" "$(var "MEMORA_NODE${i}_API_KEY")" "$body" ||
            { echo "up.sh: registering node$j as a peer of node$i failed" >&2; exit 1; }
    done
done

cat <<EOF

Federation demo is up; every node peers with the other two.
Reachable from: $exposure

  Console                      Log in with (from deploy/federation/.env)
  http://127.0.0.1:7771/ui/    MEMORA_NODE1_API_KEY
  http://127.0.0.1:7772/ui/    MEMORA_NODE2_API_KEY
  http://127.0.0.1:7773/ui/    MEMORA_NODE3_API_KEY

Show a node's console key:   grep NODE1_API_KEY deploy/federation/.env
Each console's Federation page lists that node's peers.

Try a federated search: add a memory on node1's console, then ask node2,
which also searches node1 and node3:
  set -a; . deploy/federation/.env; set +a
  printf 'header = "Authorization: Bearer %s"\\n' "\$MEMORA_NODE2_API_KEY" |
    curl -s --config - http://127.0.0.1:7772/v1/search -H 'Content-Type: application/json' \\
    -d '{"query":"<words from it>","mode":"keyword","federated":true}'
(The key goes to curl on stdin, so it never shows in ps or your shell history.)

Stop:  docker compose -f deploy/federation/docker-compose.yml down   (add -v to wipe data)
EOF
