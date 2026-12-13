#!/bin/bash
# Copyright 2025-2026 Nuvolaris Inc
#
# This program is free software: you can redistribute it and/or modify
# it under the terms of the GNU Affero General Public License as published
# by the Free Software Foundation, either version 3 of the License, or
# (at your option) any later version.
#
# This program is distributed in the hope that it will be useful,
# but WITHOUT ANY WARRANTY; without even the implied warranty of
# MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
# GNU Affero General Public License for more details.
#
# You should have received a copy of the GNU Affero General Public License
# along with this program.  If not, see <https://www.gnu.org/licenses/>.

# setup-ssl.sh — DNS entries and a wildcard certificate for a public host,
# through Cloudflare (see spec/309-setup-ssl.md):
#   1. check the parameters and that this is Ubuntu 22.04+
#   2. install certbot and its Cloudflare plugin
#   3. create the A records <host> and *.<host> when missing
#   4. get one certificate for both with the DNS-01 challenge
#   5. renew it from root's crontab
# Safe to run again. It does not install the certificate in any web server.

set -euo pipefail

API=https://api.cloudflare.com/client/v4

fail() { echo "ERROR: $*" >&2; exit 1; }
warn() { echo "WARNING: $*" >&2; }

usage() {
  cat >&2 <<USAGE
ERROR: $1

Usage:   ./util/setup-ssl.sh <ip> <host> <cloudflare-token> <email>
Example: ./util/setup-ssl.sh 1.2.3.4 try.trustant.ai xxxx you@example.com

  <ip>                public IPv4 address the host points to
  <host>              host name; *.<host> is covered too
  <cloudflare-token>  API token with Zone:Read and DNS:Edit on the domain
  <email>             address for the Let's Encrypt account
USAGE
  exit 1
}

IP="${1:-}" HOST="${2:-}" TOKEN="${3:-}" EMAIL="${4:-}"
[[ -n "$IP" ]]    || usage "missing <ip>"
[[ -n "$HOST" ]]  || usage "missing <host>"
[[ -n "$TOKEN" ]] || usage "missing <cloudflare-token>"
[[ -n "$EMAIL" ]] || usage "missing <email>"
[[ $# -eq 4 ]]    || usage "too many parameters"

octet='(25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])'
label='[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
HOST="${HOST,,}"
[[ "$IP" =~ ^$octet(\.$octet){3}$ ]]        || usage "invalid <ip>: $IP"
[[ "$HOST" =~ ^$label(\.$label)+$ ]]        || usage "invalid <host>: $HOST"
[[ "$TOKEN" =~ ^[A-Za-z0-9_-]+$ ]]          || usage "invalid <cloudflare-token>"
[[ "$EMAIL" =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$ ]] || usage "invalid <email>: $EMAIL"

# 20.04 ships a python3-cloudflare too old for API tokens.
(
  . "${OS_RELEASE:-/etc/os-release}" 2>/dev/null || exit 1
  [[ "${ID:-}" == ubuntu && "${VERSION_ID%%.*}" -ge 22 ]]
) || fail "setup-ssl.sh requires Ubuntu 22.04 or later"

PACKAGES=(certbot python3-certbot-dns-cloudflare curl jq cron)
if ! dpkg -s "${PACKAGES[@]}" &>/dev/null; then
  echo "Installing ${PACKAGES[*]}"
  sudo apt-get update -q || fail "apt-get update failed"
  sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -q "${PACKAGES[@]}" \
    || fail "apt-get install failed"
fi

# cf <path> [curl args...]: call the Cloudflare API and print the JSON answer.
# The token goes through stdin, so it never shows up in curl's arguments.
cf() {
  local path="$1" out; shift
  out="$(curl -sS --max-time 30 -K - "$@" "$API$path" <<<"header = \"Authorization: Bearer $TOKEN\"")" \
    || fail "cannot reach the Cloudflare API"
  if ! jq -e '.success == true' <<<"$out" &>/dev/null; then
    fail "Cloudflare: $(jq -r '[.errors[]? | "\(.message) (\(.code))"] | join(", ")' <<<"$out" 2>/dev/null || echo "unexpected answer")"
  fi
  printf '%s\n' "$out"
}

# The zone is the longest suffix of the host that Cloudflare knows.
ZONE="$HOST" ZONE_ID=""
while [[ "$ZONE" == *.* ]]; do
  answer="$(cf /zones -G --data-urlencode "name=$ZONE")" || exit 1
  ZONE_ID="$(jq -r '.result[0].id // empty' <<<"$answer")"
  [[ -z "$ZONE_ID" ]] || break
  ZONE="${ZONE#*.}"
done
[[ -n "$ZONE_ID" ]] || fail "no Cloudflare zone found for $HOST: the token needs Zone:Read and DNS:Edit on its domain"
echo "Cloudflare zone: $ZONE"

# ensure_record <name>: create the A record unless the name already has an
# address. An existing record is never changed.
ensure_record() {
  local name="$1" answer found content
  answer="$(cf "/zones/$ZONE_ID/dns_records" -G --data-urlencode "name=$name" --data-urlencode per_page=100)" || exit 1
  found="$(jq -r '.result[] | select(.type == "A" or .type == "AAAA" or .type == "CNAME") | .content' <<<"$answer")"
  if [[ -z "$found" ]]; then
    cf "/zones/$ZONE_ID/dns_records" -X POST -H 'Content-Type: application/json' \
      --data "$(jq -nc --arg name "$name" --arg ip "$IP" \
        '{type: "A", name: $name, content: $ip, ttl: 1, proxied: false}')" >/dev/null || exit 1
    echo "Created $name -> $IP"
    return
  fi
  while read -r content; do
    if [[ "$content" == "$IP" ]]; then
      echo "Already there: $name -> $IP"
    else
      warn "$name already points to $content, not to $IP: left unchanged"
    fi
  done <<<"$found"
}
ensure_record "$HOST"
ensure_record "*.$HOST"

# certbot reads the token from here at every renewal.
CREDENTIALS="/etc/letsencrypt/cloudflare/$HOST.ini"
printf 'dns_cloudflare_api_token = %s\n' "$TOKEN" \
  | sudo sh -c 'umask 077; mkdir -p "$(dirname "$1")" && cat >"$1.tmp" && mv -f "$1.tmp" "$1"' sh "$CREDENTIALS" \
  || fail "cannot write $CREDENTIALS"

sudo certbot certonly --dns-cloudflare \
  --dns-cloudflare-credentials "$CREDENTIALS" \
  --dns-cloudflare-propagation-seconds 30 \
  --cert-name "$HOST" -d "$HOST" -d "*.$HOST" \
  -m "$EMAIL" --agree-tos --non-interactive --keep-until-expiring \
  || fail "certbot could not get the certificate"

# Replace our own line for this host, keep every other one. "No crontab" is the
# only failure of `crontab -l` that may be read as empty: anything else would
# wipe root's crontab.
MARK="# trustant-ssl $HOST"
if ! current="$(sudo env LC_ALL=C crontab -l 2>&1)"; then
  [[ "$current" == *"no crontab for"* ]] || fail "cannot read root's crontab: $current"
  current=""
fi
{
  [[ -z "$current" ]] || awk -v mark="$MARK" \
    'length($0) < length(mark) || substr($0, length($0) - length(mark) + 1) != mark' <<<"$current"
  echo "17 3 * * * /usr/bin/certbot renew --quiet --cert-name $HOST $MARK"
} | sudo crontab - || fail "cannot update root's crontab"

cat <<DONE

Certificate for $HOST and *.$HOST:
  /etc/letsencrypt/live/$HOST/fullchain.pem
  /etc/letsencrypt/live/$HOST/privkey.pem
Renewal: checked every day at 03:17 from root's crontab (sudo crontab -l)
DONE
