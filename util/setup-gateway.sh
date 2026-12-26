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

# setup-gateway.sh — install the public MCP gateway on this k3s server (see
# spec/311-trugw-gateway.md). First install the cluster with ./start.sh -i and
# get the certificate with util/setup-ssl.sh. Then this script does:
#   1. check k3s, the certificate, Fastmail and that nothing is in the way
#   2. build the Trustant and trugw images and load them in k3s
#   3. close the cluster's ports to the outside
#   4. install the secrets, the gateway and the proxy
#   5. renew the certificate from root's crontab
# Safe to run again: what did not change is not restarted.

set -euo pipefail
cd "$(dirname "$0")/.." # repo root

# Overridden by the tests only.
ROOT="${TRUGW_ROOT:-}"
SETTINGS="$ROOT/etc/trustant/gateway.env"
SBIN="$ROOT/usr/local/sbin"
FASTMAIL=https://api.fastmail.com/jmap/session

fail() { echo "ERROR: $*" >&2; exit 1; }
warn() { echo "WARNING: $*" >&2; }

usage() {
  cat >&2 <<USAGE
ERROR: $1

Usage:   ./util/setup-gateway.sh <domain> [<fastmail-token> <sender>] [--skip-build]
Example: ./util/setup-gateway.sh try.trustant.ai xxxx noreply@trustant.ai

  <domain>          public host name; its certificate comes from util/setup-ssl.sh
  <fastmail-token>  Fastmail API token with Email and Email submission
  <sender>          address the mail is sent from, an identity of that account
  --skip-build      use the images of the last build

Before it, on this server:
  ./start.sh -i           installs Trustant Serverless (k3s and OpenServerless), jq, Go and trumcp
  ./util/setup-ssl.sh     creates the DNS records and the certificate

The token and the sender are saved in /etc/trustant/gateway.env and asked for
when they are neither given nor saved.
USAGE
  exit 1
}

# ------------------------------------------------------------------ parameters

SKIP_BUILD=false ARGS=()
for arg in "$@"; do
  case "$arg" in
    --skip-build) SKIP_BUILD=true ;;
    -*) usage "unknown option" ;;
    *) ARGS+=("$arg") ;;
  esac
done
[[ ${#ARGS[@]} -ge 1 ]] || usage "missing <domain>"
[[ ${#ARGS[@]} -ne 2 ]] || usage "missing <sender>"
[[ ${#ARGS[@]} -le 3 ]] || usage "too many parameters"
DOMAIN="${ARGS[0],,}" TOKEN="${ARGS[1]:-}" SENDER="${ARGS[2]:-}"
label='[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?'
[[ "$DOMAIN" =~ ^$label(\.$label)+$ ]] || usage "invalid <domain>: $DOMAIN"

sudo -n true 2>/dev/null || sudo true || fail "sudo is needed"
kube() { sudo k3s kubectl "$@"; }

saved="$(sudo cat "$SETTINGS" 2>/dev/null || true)"
setting() { sed -n "s/^$1=//p" <<<"$saved" | tail -1; }
[[ -n "$TOKEN" ]] || { TOKEN="$(setting FASTMAIL_TOKEN)"; SENDER="$(setting MAIL_FROM)"; }
if [[ -z "$TOKEN" || -z "$SENDER" ]]; then
  [[ -t 0 ]] || usage "missing <fastmail-token> and <sender>"
  read -rsp "Fastmail API token (not shown): " TOKEN; echo
  read -rp "Sender address: " SENDER
fi
[[ "$TOKEN" =~ ^[A-Za-z0-9_.:+/=-]+$ ]] || usage "invalid <fastmail-token>"
[[ "$SENDER" =~ ^[^[:space:]@\"\\]+@[^[:space:]@\"\\]+\.[^[:space:]@\"\\]+$ ]] || usage "invalid <sender>: $SENDER"

# ---------------------------------------------------------------------- checks

for tool in curl jq openssl iptables crontab; do
  sudo sh -c "command -v $tool" >/dev/null || fail "$tool is not installed"
done
kube get nodes >/dev/null 2>&1 || fail "k3s is not running on this machine: install Trustant Serverless with ./start.sh -i"
kube -n openserverless get service openserverless-system-api >/dev/null 2>&1 \
  || fail "OpenServerless is not installed in this cluster: install Trustant Serverless with ./start.sh -i"
LIVE="$ROOT/etc/letsencrypt/live/$DOMAIN"
sudo test -s "$LIVE/fullchain.pem" && sudo test -s "$LIVE/privkey.pem" \
  || fail "no certificate for $DOMAIN: run ./util/setup-ssl.sh first"
sudo openssl x509 -in "$LIVE/fullchain.pem" -noout -checkend 0 >/dev/null \
  || fail "the certificate for $DOMAIN has expired: run ./util/setup-ssl.sh"

services="$(kube get services -A -o json)"
if jq -e '.items[] | select(.metadata.name == "trustant-svc")' <<<"$services" >/dev/null; then
  fail "the Trustant UI is installed in this cluster: port 443 would expose it. Remove it first"
fi
taken="$(kube get ingress -A -o json | jq -r --arg d "$DOMAIN" \
  '.items[] | select(.metadata.namespace != "trustant-gateway")
   | select(any(.spec.rules[]?; .host == $d or .host == "*." + $d))
   | "\(.metadata.namespace)/\(.metadata.name)"')"
[[ -z "$taken" ]] || fail "$DOMAIN is already published by the ingress $taken"
[[ ! -e "$ROOT/etc/systemd/system/k3s.service.d/blockports.conf" ]] \
  || fail "the k3s drop-in blockports.conf closes port 443: remove it first"

# The token goes to curl through stdin, so it never shows up in its arguments.
fm() { curl -sS --max-time 30 -K - "$@" <<<"header = \"Authorization: Bearer $TOKEN\""; }
echo "Checking Fastmail"
session="$(fm "$FASTMAIL")" || fail "cannot reach Fastmail"
jq -e .apiUrl <<<"$session" &>/dev/null || fail "Fastmail does not accept the token"
mail=urn:ietf:params:jmap:mail submission=urn:ietf:params:jmap:submission
jq -e --arg m $mail --arg s $submission \
  '.primaryAccounts[$m] as $a | $a and .primaryAccounts[$s] and (.accounts[$a].isReadOnly != true)' \
  <<<"$session" &>/dev/null || fail "the Fastmail token needs write access to Email and Email submission"
identities="$(fm -X POST -H 'Content-Type: application/json' --data "$(jq -c --arg s $submission \
  '{using: ["urn:ietf:params:jmap:core", $s], methodCalls: [["Identity/get", {accountId: .primaryAccounts[$s]}, "0"]]}' \
  <<<"$session")" "$(jq -r .apiUrl <<<"$session")")" || fail "cannot reach Fastmail"
jq -e --arg from "${SENDER,,}" \
  'any(.methodResponses[0][1].list[]?.email | ascii_downcase; . == $from or . == "*@" + ($from | split("@")[1]))' \
  <<<"$identities" &>/dev/null || fail "$SENDER is not an identity of this Fastmail account"

# root_file <path> <mode>: write stdin there, owned by root, in one step.
root_file() {
  sudo sh -c 'umask 077; mkdir -p "$(dirname "$1")" && cat >"$1.tmp" && chmod "$2" "$1.tmp" && mv -f "$1.tmp" "$1"' sh "$1" "$2"
}

# Other settings of the gateway (MAIL_NOTIFY, LIFETIME, MAX_ACCOUNTS...) may be
# added to the file by hand: they are kept.
others="$(grep -vE '^(FASTMAIL_TOKEN|MAIL_FROM)=' <<<"$saved" || true)"
{
  printf 'FASTMAIL_TOKEN=%s\nMAIL_FROM=%s\n' "$TOKEN" "$SENDER"
  [[ -z "$others" ]] || printf '%s\n' "$others"
} | root_file "$SETTINGS" 600 || fail "cannot write $SETTINGS"
sudo chmod 755 "$(dirname "$SETTINGS")"

# ---------------------------------------------------------------------- images

DIST="${TRUGW_DIST:-dist}"
if ! $SKIP_BUILD; then
  ./util/build.sh --k3s
  # shellcheck source=image/runtime.sh
  . ./image/runtime.sh
  detect_runtime
  gateway="localhost/trugw:k3s_$(date +%y.%j.%H%M%S)"
  echo "Building $gateway"
  "${RUNTIME_CMD[@]}" build --tag "$gateway" cmd/trugw
  load_k3s "$gateway"
  echo "$gateway" >"$DIST/k3s-trugw.txt"
fi
USER_IMAGE="$(cat "$DIST/k3s-trustant.txt" 2>/dev/null || true)"
GATEWAY_IMAGE="$(cat "$DIST/k3s-trugw.txt" 2>/dev/null || true)"
[[ -n "$USER_IMAGE" && -n "$GATEWAY_IMAGE" ]] || fail "no images yet: run without --skip-build"
for image in "$USER_IMAGE" "$GATEWAY_IMAGE"; do
  sudo k3s ctr images list -q | grep -Fxq "$image" || fail "$image is not in k3s: run without --skip-build"
done

# -------------------------------------------------------------------- firewall

# Before the proxy, so that nothing is published while the cluster is open. The
# session's own port is let through too, in case sshd hides behind a redirect.
echo "Closing ports 80, 6443, 10250, 30000-32767 and 8472/udp (SSH and 443 stay open)"
root_file "$SBIN/trustant-firewall" 755 <util/gateway/firewall
read -r _ _ _ ssh_port <<<"${SSH_CONNECTION:-}" || true
sudo "$SBIN/trustant-firewall" ${ssh_port:+"$ssh_port"} || fail "the firewall could not be installed"
root_file "$ROOT/etc/systemd/system/k3s.service.d/trustant-gateway.conf" 644 <<DROPIN
# Installed by util/setup-gateway.sh: no k3s without the firewall.
[Service]
ExecStartPre=/usr/local/sbin/trustant-firewall${ssh_port:+ $ssh_port}
DROPIN
sudo systemctl daemon-reload || fail "systemctl daemon-reload failed"
other="$(jq -r '.items[] | select(.spec.type == "LoadBalancer" and .metadata.name != "traefik")
  | "\(.metadata.namespace)/\(.metadata.name) on port \(.spec.ports | map(.port | tostring) | join(", "))"' <<<"$services")"
[[ -z "$other" ]] || warn "still reachable from outside, not touched: $other"

# ------------------------------------------------------------------- manifests

# Traefik must see the callers' addresses, or the sign-up limit per address
# cannot work. k3s reapplies its own chart, hence a HelmChartConfig.
config="$(kube -n kube-system get helmchartconfig traefik --ignore-not-found -o json)"
if [[ -z "$config" ]] || jq -e '.metadata.labels["trustant.ai/gateway"]' <<<"$config" >/dev/null; then
  kube apply -f - >/dev/null <<'YAML'
apiVersion: helm.cattle.io/v1
kind: HelmChartConfig
metadata:
  name: traefik
  namespace: kube-system
  labels: {trustant.ai/gateway: "true"}
spec:
  valuesContent: |-
    service:
      spec:
        externalTrafficPolicy: Local
YAML
else
  warn "Traefik has its own HelmChartConfig, left alone: set service.spec.externalTrafficPolicy to Local in it, or the sign-up limit counts everybody together"
fi

# An existing token may already be in somebody's hands: never replaced.
TOKEN_SECRET=openserverless-user-provisioning-token
if ! kube -n openserverless get secret $TOKEN_SECRET >/dev/null 2>&1; then
  openssl rand -hex 32 | tr -d '\n' \
    | kube -n openserverless create secret generic $TOKEN_SECRET --from-file=token=/dev/stdin >/dev/null
  echo "Created the provisioning token"
fi
provisioning="$(kube -n openserverless get secret $TOKEN_SECRET -o 'jsonpath={.data.token}' | base64 -d)"
[[ -n "$provisioning" ]] || fail "the secret $TOKEN_SECRET has no token"

# The secret is every KEY=value of the settings plus the provisioning token.
secret="$(sudo cat "$SETTINGS" | PROVISIONING="$provisioning" jq -Rn '
  [inputs | select(test("^[A-Z_]+=.")) | capture("^(?<key>[A-Z_]+)=(?<value>.*)$")] | from_entries
  | {apiVersion: "v1", kind: "Secret", metadata: {name: "trugw", namespace: "trustant-gateway"},
     stringData: (. + {PROVISIONING_TOKEN: env.PROVISIONING})}')"
node_cidrs="$(kube get nodes -o json | jq -r '[.items[].status.addresses[]
  | select(.type == "InternalIP" or .type == "ExternalIP") | .address | select(test("^[0-9.]+$")) + "/32"] | unique | join(", ")')"
[[ -n "$node_cidrs" ]] || fail "the node has no IPv4 address"

sum() { sha256sum | cut -c1-16; }
render() {
  sed -e '/^#/d' -e "s|__DOMAIN__|$DOMAIN|g" -e "s|__DOMAIN_RE__|${DOMAIN//./\\\\.}|g" \
    -e "s|__NODE_CIDRS__|$node_cidrs|g" -e "s|__USER_IMAGE__|$USER_IMAGE|g" \
    -e "s|__GATEWAY_IMAGE__|$GATEWAY_IMAGE|g" -e "s|__SETTINGS_SUM__|$(sum <<<"$secret")|g" \
    -e "s|__PROXY_SUM__|$(sed -n '/^data:/,/^---/p' cmd/trugw/k8s/proxy.yaml | sum)|g" "$1"
}

echo "Installing the gateway"
kube create namespace trustant-gateway --dry-run=client -o yaml | kube apply -f - >/dev/null
kube apply --server-side --force-conflicts -f - <<<"$secret" >/dev/null
render cmd/trugw/k8s/gateway.yaml | kube apply -f - >/dev/null
kube -n trustant-gateway rollout status deployment/trugw --timeout=180s \
  || fail "the gateway does not start: sudo k3s kubectl -n trustant-gateway logs deployment/trugw"

echo "Installing the certificate and its renewal"
root_file "$SBIN/trustant-renew-cert" 755 <util/gateway/renew-cert
sudo "$SBIN/trustant-renew-cert" "$DOMAIN" --no-renew || fail "the certificate could not be installed"

# Replace our own line for this host, keep every other one. "No crontab" is the
# only failure of `crontab -l` that may be read as empty: anything else would
# wipe root's crontab.
MARK="# trustant-ssl $DOMAIN"
if ! current="$(sudo env LC_ALL=C crontab -l 2>&1)"; then
  [[ "$current" == *"no crontab for"* ]] || fail "cannot read root's crontab: $current"
  current=""
fi
{
  [[ -z "$current" ]] || awk -v mark="$MARK" \
    'length($0) < length(mark) || substr($0, length($0) - length(mark) + 1) != mark' <<<"$current"
  echo "17 3 * * * /usr/local/sbin/trustant-renew-cert $DOMAIN $MARK"
} | sudo crontab - || fail "cannot update root's crontab"

echo "Publishing https://$DOMAIN"
render cmd/trugw/k8s/proxy.yaml | kube apply -f - >/dev/null
kube -n trustant-gateway rollout status deployment/trugw-proxy --timeout=180s || fail "the proxy does not start"

# Our older images, unless an application still runs on them.
used="$(kube get deployments -A -o json | jq -r '.items[].spec.template.spec.containers[].image')"
sudo k3s ctr images list -q | grep -E '/(trustant|trugw):k3s_' | while read -r image; do
  [[ "$image" == "$USER_IMAGE" || "$image" == "$GATEWAY_IMAGE" ]] || grep -Fxq "$image" <<<"$used" \
    || { echo "Removing the old image $image"; sudo k3s ctr images rm "$image" >/dev/null; }
done

node="${node_cidrs%%/*}"
for _ in $(seq 30); do
  if curl -fsS --max-time 5 --resolve "$DOMAIN:443:$node" "https://$DOMAIN/healthz" 2>/dev/null; then
    echo
    echo "The gateway answers at https://$DOMAIN (MCP: https://$DOMAIN/mcp)"
    exit 0
  fi
  sleep 2
done
fail "installed, but https://$DOMAIN/healthz does not answer"
