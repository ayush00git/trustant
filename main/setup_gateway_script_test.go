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
	"regexp"
	"strings"
	"testing"
)

const gwToken = "fmu1-s3cret-token"

// gwBox runs setup-gateway.sh and its helpers with every external command
// stubbed. Files under /etc and /usr/local land in the box; manifests piped to
// kubectl apply are appended to applied.
type gwBox struct{ *sslBox }

func newGWBox(t *testing.T) gwBox {
	t.Helper()
	for _, tool := range []string{"bash", "jq", "awk", "sed"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not available", tool)
		}
	}
	b := gwBox{&sslBox{t: t, dir: t.TempDir()}}
	stubs := map[string]string{
		"sudo":      `[ "$1" = -n ] && shift; exec "$@"`,
		"openssl":   `case "$1" in rand) echo newtoken ;; *) exit ${CERT_EXPIRED:-0} ;; esac`,
		"iptables":  `[[ "$*" != *" -C "* ]] || exit 1; exit ${FIREWALL_BROKEN:-0}`,
		"ip6tables": `[[ "$*" != *" -C "* ]] || exit 1`,
		"sshd":      `echo "port 2222"`,
		"ss":        `exit 0`,
		"certbot":   `[ -z "$NEW_CERT" ] || echo renewed >"$BOX/etc/letsencrypt/live/try.trustant.ai/fullchain.pem"`,
		"systemctl": `exit 0`,
		"crontab": `if [ "$1" = -l ]; then
  [ -z "$CRON_BROKEN" ] || { echo "permission denied" >&2; exit 1; }
  [ -f "$BOX/cron" ] || { echo "no crontab for root" >&2; exit 1; }
  cat "$BOX/cron"
else cat >"$BOX/cron.new"; mv "$BOX/cron.new" "$BOX/cron"; fi`,
		"curl": `case "$*" in
  *healthz*) exit 0 ;;
esac
cat >>"$BOX/curl.stdin"
case "$*" in
  *Identity/get*) echo '{"methodResponses":[["Identity/get",{"list":[{"email":"noreply@trustant.ai"},{"email":"*@example.org"}]},"0"]]}' ;;
  *) [ -n "$FM_REFUSED" ] || echo "{\"apiUrl\":\"https://api.fastmail.com/jmap/api/\",\"accounts\":{\"a\":{\"isReadOnly\":${FM_READONLY:-false}}},\"primaryAccounts\":{\"urn:ietf:params:jmap:mail\":\"a\",\"urn:ietf:params:jmap:submission\":\"a\"}}" ;;
esac`,
		"k3s": `shift
case "$*" in
  "images list -q") cat "$BOX/images" ;;
  "images rm"*) ;;
  *"create secret tls"*) echo tls-secret; sha256sum <"$BOX/etc/letsencrypt/live/try.trustant.ai/fullchain.pem" >"$BOX/tls.sum" ;;
  *"get secret trugw-tls"*) [ ! -f "$BOX/tls.sum" ] || base64 -w0 "$BOX/etc/letsencrypt/live/try.trustant.ai/$(cat "$BOX/tls.file" 2>/dev/null || echo fullchain.pem)" ;;
  *"create secret generic"*) cat >"$BOX/provisioning" ;;
  *"get secret openserverless-user"*jsonpath*) base64 -w0 "$BOX/provisioning" ;;
  *"get secret openserverless-user"*) [ -f "$BOX/provisioning" ] ;;
  *"get services"*) echo "{\"items\":[{\"metadata\":{\"namespace\":\"a\",\"name\":\"${SVC:-x}\"},\"spec\":{\"type\":\"ClusterIP\"}}]}" ;;
  *"get ingress"*) echo "{\"items\":[{\"metadata\":{\"namespace\":\"openserverless\",\"name\":\"trulicense-proxy\"},\"spec\":{\"rules\":[{\"host\":\"${TAKEN:-other.org}\"}]}}]}" ;;
  *helmchartconfig*) [ -z "$HELM" ] || echo "$HELM" ;;
  "get nodes") exit ${NO_K3S:-0} ;;
  *"get service openserverless-system-api"*) exit ${NO_API:-0} ;;
  *"get nodes -o json"*) echo '{"items":[{"status":{"addresses":[{"type":"InternalIP","address":"1.2.3.4"},{"type":"Hostname","address":"n"}]}}]}' ;;
  *"get deployments"*) echo '{"items":[{"spec":{"template":{"spec":{"containers":[{"image":"ghcr.io/trustant/trustant:k3s_inuse"}]}}}}]}' ;;
  *"apply"*) cat >>"$BOX/applied"; echo --- >>"$BOX/applied" ;;
esac`,
	}
	for name, body := range stubs {
		b.write("bin/"+name, "#!/bin/bash\necho \""+name+" $*\" >>\"$BOX/calls\"\n"+body+"\n")
	}
	b.write("etc/letsencrypt/live/try.trustant.ai/fullchain.pem", "cert\n")
	b.write("etc/letsencrypt/live/try.trustant.ai/privkey.pem", "key\n")
	b.write("dist/k3s-trustant.txt", "ghcr.io/trustant/trustant:k3s_new\n")
	b.write("dist/k3s-trugw.txt", "localhost/trugw:k3s_new\n")
	b.write("images", "ghcr.io/trustant/trustant:k3s_new\nlocalhost/trugw:k3s_new\nlocalhost/trugw:k3s_old\n"+
		"ghcr.io/trustant/trustant:k3s_inuse\nghcr.io/trustant/trustant:trustant_v1\n")
	b.env = append(os.Environ(), "BOX="+b.dir, "PATH="+b.dir+"/bin:"+os.Getenv("PATH"),
		"TRUGW_ROOT="+b.dir, "TRUGW_DIST="+b.dir+"/dist", "SSH_CONNECTION=5.6.7.8 999 1.2.3.4 2022")
	return b
}

func (b gwBox) script(path string, args ...string) (string, bool) {
	cmd := exec.Command("bash", append([]string{path}, args...)...)
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	return string(out), err == nil
}

func (b gwBox) setup(args ...string) (string, bool) {
	// The helpers the script installs fix their own PATH: let the stubs win.
	return b.script(gwScript(b, "../util/setup-gateway.sh"), append([]string{"--skip-build"}, args...)...)
}

// gwScript copies the repo files the script needs in the box, with the fixed
// PATH of the root helpers replaced.
func gwScript(b gwBox, path string) string {
	b.t.Helper()
	for _, name := range []string{"util/setup-gateway.sh", "util/gateway/firewall", "util/gateway/renew-cert",
		"cmd/trugw/k8s/gateway.yaml", "cmd/trugw/k8s/proxy.yaml"} {
		content, err := os.ReadFile("../" + name)
		if err != nil {
			b.t.Fatal(err)
		}
		text := regexp.MustCompile(`(?m)^export PATH=.*$`).ReplaceAllString(string(content), "")
		b.write("repo/"+name, strings.ReplaceAll(text, `LIVE="/etc`, `LIVE="$BOX/etc`))
	}
	return filepath.Join(b.dir, "repo", strings.TrimPrefix(path, "../"))
}

var gwArgs = []string{"try.trustant.ai", gwToken, "noreply@trustant.ai"}

func TestSetupGatewayInstalls(t *testing.T) {
	b := newGWBox(t)
	b.write("cron", "0 1 * * * backup\n17 3 * * * /usr/bin/certbot renew --quiet --cert-name try.trustant.ai # trustant-ssl try.trustant.ai\n")
	out, ok := b.setup(gwArgs...)
	if !ok {
		t.Fatalf("failed:\n%s", out)
	}
	first := b.read("applied")
	if strings.Contains(out, gwToken) || strings.Contains(b.read("calls"), gwToken) {
		t.Fatal("the token must never be printed or be a command argument")
	}
	if !strings.Contains(b.read("curl.stdin"), "Authorization: Bearer "+gwToken) {
		t.Fatal("the token must reach curl through stdin")
	}
	info, err := os.Stat(filepath.Join(b.dir, "etc/trustant/gateway.env"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("settings must have mode 0600: %v %v", info, err)
	}
	for _, want := range []string{"image: localhost/trugw:k3s_new", `value: "ghcr.io/trustant/trustant:k3s_new"`,
		"100.64.0.0/10, 1.2.3.4/32]", "externalTrafficPolicy: Local", "server_name try.trustant.ai;",
		`(?<app>[a-z0-9-]+)\.try\.trustant\.ai$"`, `"PROVISIONING_TOKEN": "newtoken"`} {
		if !strings.Contains(first, want) {
			t.Errorf("missing %q in the manifests", want)
		}
	}
	if left := regexp.MustCompile(`__[A-Z_]+__`).FindString(first); left != "" {
		t.Errorf("%s was not replaced", left)
	}
	want := "0 1 * * * backup\n17 3 * * * /usr/local/sbin/trustant-renew-cert try.trustant.ai # trustant-ssl try.trustant.ai\n"
	if got := b.read("cron"); got != want {
		t.Errorf("crontab:\n%s\nwant:\n%s", got, want)
	}
	calls := b.read("calls")
	if strings.Index(calls, "-j DROP") < 0 || strings.Index(calls, "-j DROP") > strings.Index(calls, "deployment/trugw-proxy") {
		t.Error("the firewall must come before the proxy")
	}
	if !strings.Contains(calls, "images rm localhost/trugw:k3s_old") || strings.Count(calls, "\nk3s ctr images rm") != 1 {
		t.Error("only our own unused images must be removed")
	}

	// Again with the saved settings, one added by hand: the token is reused
	// and nothing else changes.
	b.write("etc/trustant/gateway.env", b.read("etc/trustant/gateway.env")+"MAX_PODS=5\n")
	os.Remove(filepath.Join(b.dir, "applied"))
	if out, ok = b.setup("try.trustant.ai"); !ok {
		t.Fatalf("second run failed:\n%s", out)
	}
	second := b.read("applied")
	if !strings.Contains(second, `"MAX_PODS": "5"`) || !strings.Contains(second, gwToken) || !strings.Contains(b.read("etc/trustant/gateway.env"), "MAX_PODS=5") {
		t.Error("the saved settings must be kept and used")
	}
	if b.read("cron") != want || strings.Count(b.read("calls"), "\nk3s kubectl -n openserverless create secret generic") != 1 {
		t.Error("the second run must keep the crontab and the provisioning token")
	}
}

func TestSetupGatewayStops(t *testing.T) {
	for want, c := range map[string]struct {
		env  string
		args []string
	}{
		"missing <domain>":                           {args: nil},
		"missing <sender>":                           {args: gwArgs[:2]},
		"missing <fastmail-token> and <sender>":      {args: gwArgs[:1]}, // no terminal
		"invalid <domain>":                           {args: []string{"a b"}},
		"invalid <sender>":                           {args: []string{gwArgs[0], gwToken, "nobody"}},
		"with ./start.sh -i":                         {env: "NO_K3S=1", args: gwArgs},
		"OpenServerless is not installed":            {env: "NO_API=1", args: gwArgs},
		"no certificate":                             {args: []string{"other.trustant.ai", gwToken, gwArgs[2]}},
		"has expired":                                {env: "CERT_EXPIRED=1", args: gwArgs},
		"the Trustant UI is installed":               {env: "SVC=trustant-svc", args: gwArgs},
		"already published by the ingress openserve": {env: "TAKEN=*.try.trustant.ai", args: gwArgs},
		"does not accept the token":                  {env: "FM_REFUSED=1", args: gwArgs},
		"needs write access":                         {env: "FM_READONLY=true", args: gwArgs},
		"is not an identity":                         {args: []string{gwArgs[0], gwToken, "a@elsewhere.org"}},
		"firewall could not be installed":            {env: "FIREWALL_BROKEN=1", args: gwArgs},
	} {
		b := newGWBox(t)
		b.env = append(b.env, c.env)
		out, ok := b.setup(c.args...)
		if ok || !strings.Contains(out, want) || strings.Contains(out, gwToken) {
			t.Errorf("%s: ok=%v output:\n%s", want, ok, out)
		}
		if b.read("applied") != "" {
			t.Errorf("%s: manifests were applied", want)
		}
		if saved := b.read("etc/trustant/gateway.env"); saved != "" && !strings.Contains(want, "firewall") {
			t.Errorf("%s: an unchecked token was saved", want)
		}
	}
	b := newGWBox(t)
	b.write("cron", "0 1 * * * backup\n")
	b.env = append(b.env, "CRON_BROKEN=1")
	if out, ok := b.setup(gwArgs...); ok || b.read("cron") != "0 1 * * * backup\n" {
		t.Errorf("crontab lost: %s", out)
	}
	b = newGWBox(t)
	b.env = append(b.env, `HELM={"metadata":{"name":"traefik"}}`)
	if out, ok := b.setup(gwArgs...); !ok || !strings.Contains(out, "left alone") || strings.Contains(b.read("applied"), "HelmChartConfig") {
		t.Errorf("somebody else's Traefik settings must be kept:\n%s", out)
	}
}

func TestGatewayFirewallKeepsSSH(t *testing.T) {
	b := newGWBox(t)
	gwScript(b, "")
	if out, ok := b.script(b.dir+"/repo/util/gateway/firewall", "30022"); !ok {
		t.Fatal(out)
	}
	for _, ipt := range []string{"iptables", "ip6tables"} {
		var rules []string
		for _, l := range strings.Split(b.read("calls"), "\n") {
			if strings.HasPrefix(l, ipt+" ") {
				rules = append(rules, l)
			}
		}
		all := strings.Join(rules, "\n")
		drop := strings.Index(all, "-j DROP")
		for _, port := range []string{"22", "2222", "30022"} { // default, sshd's, the session's
			if i := strings.Index(all, "--dport "+port+" -j RETURN"); i < 0 || i > drop {
				t.Errorf("%s: SSH port %s must be let through before the drop:\n%s", ipt, port, all)
			}
		}
		if !strings.Contains(all, "--syn -m multiport --dports 80,6443,10250,30000:32767 -j DROP") || strings.Contains(all, "443,") && !strings.Contains(all, "6443,") {
			t.Errorf("%s: wrong ports:\n%s", ipt, all)
		}
	}
}

func TestRenewCertRestartsOnlyOnChange(t *testing.T) {
	b := newGWBox(t)
	gwScript(b, "")
	renew := b.dir + "/repo/util/gateway/renew-cert"
	if out, ok := b.script(renew, "try.trustant.ai", "--no-renew"); !ok || strings.Contains(b.read("calls"), "rollout restart") || strings.Contains(b.read("calls"), "certbot") {
		t.Fatalf("first installation: %s\n%s", out, b.read("calls"))
	}
	if out, ok := b.script(renew, "try.trustant.ai"); !ok || strings.Contains(b.read("calls"), "rollout restart") ||
		strings.Count(b.read("calls"), "create secret tls") != 1 || !strings.Contains(b.read("calls"), "certbot renew") {
		t.Fatalf("unchanged certificate: %s\n%s", out, b.read("calls"))
	}
	b.write("etc/letsencrypt/live/try.trustant.ai/old.pem", "cert\n")
	b.write("tls.file", "old.pem") // what the secret still holds
	b.env = append(b.env, "NEW_CERT=1")
	if out, ok := b.script(renew, "try.trustant.ai"); !ok || strings.Count(b.read("calls"), "create secret tls") != 2 ||
		!strings.Contains(b.read("calls"), "rollout restart deployment/trugw deployment/trugw-proxy") {
		t.Fatalf("new certificate: %s\n%s", out, b.read("calls"))
	}
}

// build.sh --k3s serves the gateway only: no tag, commit, opsroot or deploy.
func TestBuildK3sTouchesNothingElse(t *testing.T) {
	content, err := os.ReadFile("../util/build.sh")
	if err != nil {
		t.Fatal(err)
	}
	_, mode, ok := strings.Cut(string(content), "\n--k3s)\n")
	if !ok {
		t.Fatal("no --k3s mode")
	}
	mode, _, _ = strings.Cut(mode, ";;")
	if !strings.Contains(mode, "load_k3s") || !strings.Contains(mode, "exit 0") {
		t.Error("--k3s must load the image and stop")
	}
	for _, bad := range []string{"make_tag", "git ", "ops_main", "OPSROOT", "redeploy"} {
		if strings.Contains(mode, bad) {
			t.Errorf("--k3s must not use %s", bad)
		}
	}
	runtime, _ := os.ReadFile("../image/runtime.sh")
	if !strings.Contains(string(runtime), "io.cri-containerd.pinned=pinned") {
		t.Error("loaded images must be pinned")
	}
}
