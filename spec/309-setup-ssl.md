# setup-ssl.sh: wildcard certificate through Cloudflare

## Context

A Trustant server on a public host needs HTTPS for `try.trustant.ai` and for the
names under it (`trustant.`, `truacp.`, `vite.`, one per app). The repo has
nothing for this today. One command must create the DNS entries, get the
certificate and keep it renewed. A wildcard requires the DNS-01 challenge.

```
./setup-ssl.sh <ip> <host> <cloudflare-token> <email>
./setup-ssl.sh 1.2.3.4 try.trustant.ai xxxx you@example.com
```

## Files

- `setup-ssl.sh` (new, repo root, next to `setup.sh`; executable, AGPL header)
- `main/setup_ssl_script_test.go` (new)
- `spec/<issue>-setup-ssl.md` (this plan), plus one line in `AGENTS.md` "Common commands"

## Script steps

1. **Parameters.** Any of the 4 missing: print `ERROR: missing <name>` and the
   synopsis with the example, exit 1. The same for a malformed IPv4, host or
   email, or for extra arguments. Nothing is touched before this passes.
2. **Ubuntu check.** Source `/etc/os-release` (`OS_RELEASE` override for tests,
   as in `run.sh`). Require `ID=ubuntu`, 22.04 or later: the Cloudflare library
   in 20.04 is too old for API tokens.
3. **Install** with `sudo apt-get`: `certbot python3-certbot-dns-cloudflare curl jq cron`.
4. **Find the zone.** Query `GET /zones?name=` on the host, then drop one leading
   label at a time (`try.trustant.ai`, then `trustant.ai`). None found: error
   naming the permissions the token needs (Zone:Read and DNS:Edit).
5. **DNS entries**, for `<host>` and `*.<host>`:
   - no A/AAAA/CNAME record: create an A record to `<ip>`, `proxied: false`, automatic TTL;
   - already there: leave it alone, and warn if it does not point to `<ip>`.
   - Any API error prints Cloudflare's message and exits 1.
6. **Credentials.** Write the token to `/etc/letsencrypt/cloudflare/<host>.ini`,
   root-owned, mode 0600 from creation. Renewal needs it there.
7. **Certificate.** `sudo certbot certonly --dns-cloudflare` with that file,
   `--dns-cloudflare-propagation-seconds 30 --cert-name <host> -d <host> -d '*.<host>'
   -m <email> --agree-tos --non-interactive --keep-until-expiring`.
8. **Crontab.** Add one daily line to root's crontab, replacing an earlier one
   for the same host and keeping all other lines:
   `17 3 * * * /usr/bin/certbot renew --quiet --cert-name <host> # trustant-ssl <host>`.
   Certbot renews only when expiry is near.
9. Print the paths: `/etc/letsencrypt/live/<host>/{fullchain,privkey}.pem`.

Running it again is safe. The token goes to `curl` through stdin (`-K -`), never
in its arguments, and is never printed.

## Out of scope

The script only obtains and renews the certificate. It does not install it in
k3s/Traefik or restart any service; a renewed certificate is therefore not
reloaded by whatever uses it. That can be a later `--deploy-hook`.

## Verification

- `bash -n setup-ssl.sh` (and `shellcheck` if available).
- Go tests run the script with stub `sudo`, `curl`, `certbot` and `crontab` on `PATH`:
  - 0 to 3 parameters, and malformed ones: error, synopsis, exit 1, no stub called;
  - non-Ubuntu `OS_RELEASE`: refused;
  - both records missing: two creations; both present: none, with a warning on a different IP;
  - unknown zone or API error: exit 1 before certbot;
  - second run: one crontab line, unrelated lines kept; token absent from the output.
- `cd main && go test -run TestSetupSSL ./...`
- Real run by the user, with a real token: `dig +short x.try.trustant.ai`,
  `sudo certbot certificates`, `sudo certbot renew --dry-run`, `sudo crontab -l`.

## Implementation notes

Done as planned, with these details:

- `apt-get` is skipped when every package is already installed.
- If root's crontab cannot be read for any reason other than not existing, the
  script stops instead of overwriting it.
- A token with characters other than letters, digits, `_` and `-` is refused.
- Tested with stubbed commands only; the run with a real token is still to do.
