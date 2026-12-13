// Copyright 2025-2026 Nuvolaris Inc
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published
// by the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sslToken = "s3cret-token"

// sslBox runs setup-ssl.sh with every external command stubbed. Each stub logs
// its arguments to calls; files under /etc/letsencrypt land in the box.
type sslBox struct {
	t   *testing.T
	dir string
	env []string
}

func newSSLBox(t *testing.T) *sslBox {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "awk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	b := &sslBox{t: t, dir: t.TempDir()}
	b.write("os-release", "ID=ubuntu\nVERSION_ID=\"24.04\"\n")
	stubs := map[string]string{
		"dpkg":    `exit 1`,
		"apt-get": `exit 0`,
		"certbot": `exit 0`,
		"sudo": `args=(); for a in "$@"; do args+=("${a//\/etc\/letsencrypt/$BOX/le}"); done
exec "${args[@]}"`,
		"crontab": `if [ "$1" = -l ]; then
  [ -z "$CRON_BROKEN" ] || { echo "permission denied" >&2; exit 1; }
  [ -f "$BOX/cron" ] || { echo "no crontab for root" >&2; exit 1; }
  cat "$BOX/cron"
else cat >"$BOX/cron.new"; mv "$BOX/cron.new" "$BOX/cron"; fi`,
		"curl": `cat >>"$BOX/curl.stdin"
case "$*" in
  *"-X POST"*) echo '{"success":true,"result":{}}' ;;
  *"name=$CF_ZONE "*/zones) echo '{"success":true,"result":[{"id":"z1"}]}' ;;
  */zones) if [ -n "$CF_ERROR" ]; then echo '{"success":false,"errors":[{"code":1000,"message":"Invalid API Token"}]}'
    else echo '{"success":true,"result":[]}'; fi ;;
  *) echo "{\"success\":true,\"result\":[$RECORDS]}" ;;
esac`,
	}
	for name, body := range stubs {
		b.write("bin/"+name, "#!/bin/bash\necho \""+name+" $*\" >>\"$BOX/calls\"\n"+body+"\n")
	}
	b.env = append(os.Environ(), "BOX="+b.dir, "PATH="+b.dir+"/bin:"+os.Getenv("PATH"),
		"OS_RELEASE="+b.dir+"/os-release", "CF_ZONE=trustant.ai", "RECORDS=", "CF_ERROR=", "CRON_BROKEN=")
	return b
}

func (b *sslBox) write(name, content string) {
	b.t.Helper()
	path := filepath.Join(b.dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *sslBox) read(name string) string {
	content, _ := os.ReadFile(filepath.Join(b.dir, name))
	return string(content)
}

func (b *sslBox) run(args ...string) (string, bool) {
	cmd := exec.Command("bash", append([]string{"../util/setup-ssl.sh"}, args...)...)
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

var sslArgs = []string{"1.2.3.4", "try.trustant.ai", sslToken, "you@example.com"}

func TestSetupSSLRejectsBadParameters(t *testing.T) {
	for want, args := range map[string][]string{
		"missing <ip>":               {},
		"missing <host>":             sslArgs[:1],
		"missing <cloudflare-token>": sslArgs[:2],
		"missing <email>":            sslArgs[:3],
		"too many parameters":        append(append([]string{}, sslArgs...), "x"),
		"invalid <ip>":               {"1.2.3.400", sslArgs[1], sslToken, sslArgs[3]},
		"invalid <host>":             {sslArgs[0], "*.trustant.ai", sslToken, sslArgs[3]},
		"invalid <cloudflare-token>": {sslArgs[0], sslArgs[1], "a\"b", sslArgs[3]},
		"invalid <email>":            {sslArgs[0], sslArgs[1], sslToken, "nobody"},
	} {
		b := newSSLBox(t)
		out, ok := b.run(args...)
		if ok || !strings.Contains(out, "ERROR: "+want) || !strings.Contains(out, "Usage:") {
			t.Errorf("%s: ok=%v output:\n%s", want, ok, out)
		}
		if calls := b.read("calls"); calls != "" {
			t.Errorf("%s: commands ran before the parameters were valid:\n%s", want, calls)
		}
	}
}

func TestSetupSSLRequiresUbuntu(t *testing.T) {
	for _, release := range []string{"ID=debian\nVERSION_ID=12\n", "ID=ubuntu\nVERSION_ID=20.04\n"} {
		b := newSSLBox(t)
		b.write("os-release", release)
		if out, ok := b.run(sslArgs...); ok || !strings.Contains(out, "requires Ubuntu") || b.read("calls") != "" {
			t.Errorf("%q must be refused before running anything:\n%s", release, out)
		}
	}
}

func TestSetupSSLCreatesRecordsAndCertificate(t *testing.T) {
	b := newSSLBox(t)
	b.write("cron", "0 1 * * * backup\n5 5 * * * other # trustant-ssl retry.try.trustant.ai\n")
	for i := 0; i < 2; i++ {
		out, ok := b.run(sslArgs...)
		if !ok {
			t.Fatalf("run %d failed:\n%s", i, out)
		}
		if strings.Contains(out, sslToken) {
			t.Fatal("the token must never be printed")
		}
	}
	calls := b.read("calls")
	if strings.Contains(calls, sslToken) {
		t.Fatal("the token must never be a command argument")
	}
	if !strings.Contains(b.read("curl.stdin"), "Authorization: Bearer "+sslToken) {
		t.Fatal("the token must reach curl through stdin")
	}
	for _, want := range []string{
		`{"type":"A","name":"try.trustant.ai","content":"1.2.3.4","ttl":1,"proxied":false}`,
		`{"type":"A","name":"*.try.trustant.ai","content":"1.2.3.4","ttl":1,"proxied":false}`,
		"-d try.trustant.ai -d *.try.trustant.ai -m you@example.com",
		"python3-certbot-dns-cloudflare",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("missing %q in:\n%s", want, calls)
		}
	}
	info, err := os.Stat(filepath.Join(b.dir, "le/cloudflare/try.trustant.ai.ini"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("credentials must exist with mode 0600: %v %v", info, err)
	}
	want := "0 1 * * * backup\n5 5 * * * other # trustant-ssl retry.try.trustant.ai\n" +
		"17 3 * * * /usr/bin/certbot renew --quiet --cert-name try.trustant.ai # trustant-ssl try.trustant.ai\n"
	if got := b.read("cron"); got != want {
		t.Errorf("crontab:\n%s\nwant:\n%s", got, want)
	}
}

func TestSetupSSLKeepsExistingRecords(t *testing.T) {
	b := newSSLBox(t)
	b.env = append(b.env, `RECORDS={"type":"TXT","content":"x"},{"type":"A","content":"9.9.9.9"}`)
	out, ok := b.run(sslArgs...)
	if !ok || !strings.Contains(out, "already points to 9.9.9.9") {
		t.Errorf("expected a warning about the other address:\n%s", out)
	}
	if strings.Contains(b.read("calls"), "POST") {
		t.Error("an existing record must not be touched")
	}
}

func TestSetupSSLStopsOnErrors(t *testing.T) {
	for env, want := range map[string]string{
		"CF_ZONE=other.org": "no Cloudflare zone found",
		"CF_ERROR=1":        "Invalid API Token (1000)",
	} {
		b := newSSLBox(t)
		b.env = append(b.env, env)
		out, ok := b.run(sslArgs...)
		if ok || !strings.Contains(out, want) || strings.Contains(b.read("calls"), "certbot certonly") {
			t.Errorf("%s: ok=%v output:\n%s", env, ok, out)
		}
	}
	// An unreadable crontab must not be replaced by an empty one.
	b := newSSLBox(t)
	b.write("cron", "0 1 * * * backup\n")
	b.env = append(b.env, "CRON_BROKEN=1")
	if out, ok := b.run(sslArgs...); ok || b.read("cron") != "0 1 * * * backup\n" {
		t.Errorf("crontab lost: %s", out)
	}
}
