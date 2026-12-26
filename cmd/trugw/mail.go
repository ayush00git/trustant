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

// mail.go sends mail through Fastmail's JMAP API: an API token does not work
// for SMTP.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"strings"
	"time"
)

type Mail struct {
	To, Subject, Text, HTML string
}

type Mailer interface {
	Send(ctx context.Context, m Mail) error
}

const (
	fastmailSession = "https://api.fastmail.com/jmap/session"
	jmapCore        = "urn:ietf:params:jmap:core"
	jmapMail        = "urn:ietf:params:jmap:mail"
	jmapSubmission  = "urn:ietf:params:jmap:submission"
)

type fastmail struct {
	token, from string
	sessionURL  string
	client      *http.Client
}

func newFastmail(token, from, sessionURL string) *fastmail {
	return &fastmail{token: token, from: from, sessionURL: sessionURL, client: &http.Client{Timeout: 30 * time.Second}}
}

func (f *fastmail) do(ctx context.Context, method, url string, body, out any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+f.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fastmail: HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// call runs JMAP method calls and returns the arguments of each answer.
func (f *fastmail) call(ctx context.Context, api string, calls ...[]any) ([]json.RawMessage, error) {
	var resp struct {
		MethodResponses [][]json.RawMessage `json:"methodResponses"`
	}
	err := f.do(ctx, http.MethodPost, api, obj{"using": []string{jmapCore, jmapMail, jmapSubmission}, "methodCalls": calls}, &resp)
	if err != nil {
		return nil, err
	}
	var out []json.RawMessage
	for _, r := range resp.MethodResponses {
		var name string
		if len(r) < 2 || json.Unmarshal(r[0], &name) != nil {
			return nil, errors.New("fastmail: malformed answer")
		}
		if name == "error" {
			return nil, fmt.Errorf("fastmail: %s", r[1])
		}
		out = append(out, r[1])
	}
	if len(out) < len(calls) {
		return nil, errors.New("fastmail: missing answers")
	}
	return out, nil
}

type jmapTarget struct{ api, mailAccount, submitAccount, drafts, identity string }

// lookup finds the account, the Drafts mailbox and the sender's identity.
func (f *fastmail) lookup(ctx context.Context) (t jmapTarget, err error) {
	var session struct {
		APIURL          string            `json:"apiUrl"`
		PrimaryAccounts map[string]string `json:"primaryAccounts"`
	}
	if err = f.do(ctx, http.MethodGet, f.sessionURL, nil, &session); err != nil {
		return t, err
	}
	t.api, t.mailAccount, t.submitAccount = session.APIURL, session.PrimaryAccounts[jmapMail], session.PrimaryAccounts[jmapSubmission]
	if t.api == "" || t.mailAccount == "" || t.submitAccount == "" {
		return t, errors.New("fastmail: the token needs the Email and Email submission permissions")
	}
	answers, err := f.call(ctx, t.api,
		[]any{"Mailbox/query", obj{"accountId": t.mailAccount, "filter": obj{"role": "drafts"}}, "0"},
		[]any{"Identity/get", obj{"accountId": t.submitAccount}, "1"})
	if err != nil {
		return t, err
	}
	var boxes struct{ IDs []string }
	var identities struct{ List []struct{ ID, Email string } }
	if json.Unmarshal(answers[0], &boxes) != nil || json.Unmarshal(answers[1], &identities) != nil || len(boxes.IDs) == 0 {
		return t, errors.New("fastmail: no Drafts mailbox")
	}
	t.drafts = boxes.IDs[0]
	_, domain, _ := strings.Cut(f.from, "@")
	for _, i := range identities.List {
		if strings.EqualFold(i.Email, f.from) {
			t.identity = i.ID
			return t, nil
		}
		if strings.EqualFold(i.Email, "*@"+domain) {
			t.identity = i.ID
		}
	}
	if t.identity == "" {
		return t, fmt.Errorf("fastmail: %s is not an identity of this account", f.from)
	}
	return t, nil
}

func (f *fastmail) Send(ctx context.Context, m Mail) error {
	t, err := f.lookup(ctx)
	if err != nil {
		return err
	}
	email := obj{
		"mailboxIds": obj{t.drafts: true}, "keywords": obj{"$draft": true, "$seen": true},
		"from": []obj{{"name": "Trustant", "email": f.from}}, "to": []obj{{"email": m.To}}, "subject": m.Subject,
		"bodyValues": obj{"t": obj{"value": m.Text}, "h": obj{"value": m.HTML}},
		"textBody":   []obj{{"partId": "t", "type": "text/plain"}}, "htmlBody": []obj{{"partId": "h", "type": "text/html"}},
	}
	// The message is destroyed once sent: it holds a live link.
	answers, err := f.call(ctx, t.api,
		[]any{"Email/set", obj{"accountId": t.mailAccount, "create": obj{"m": email}}, "0"},
		[]any{"EmailSubmission/set", obj{"accountId": t.submitAccount,
			"create":                obj{"s": obj{"emailId": "#m", "identityId": t.identity}},
			"onSuccessDestroyEmail": []string{"#s"}}, "1"})
	if err != nil {
		return err
	}
	for _, a := range answers[:2] {
		var r struct {
			Created    map[string]json.RawMessage
			NotCreated map[string]struct{ Type, Description string }
		}
		if err := json.Unmarshal(a, &r); err != nil {
			return err
		}
		for _, e := range r.NotCreated {
			return fmt.Errorf("fastmail: not sent: %s %s", e.Type, e.Description)
		}
		if len(r.Created) == 0 {
			return errors.New("fastmail: not sent")
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

const whenFormat = "2 January 2006 at 15:04 UTC"

// linkMail is text and HTML of a mail with one button; after are the
// paragraphs below it.
func linkMail(to, subject, intro, button, link string, after ...string) Mail {
	text := intro + "\n\n" + button + ":\n" + link + "\n"
	h := `<div style="font-family:sans-serif;max-width:520px;line-height:1.5;color:#17202a"><p>` + html.EscapeString(intro) +
		`</p><p><a href="` + html.EscapeString(link) + `" style="display:inline-block;background:#1f5eff;color:#fff;padding:10px 18px;border-radius:6px;text-decoration:none">` +
		html.EscapeString(button) + `</a></p>`
	for _, p := range after {
		text += "\n" + p + "\n"
		escaped := strings.ReplaceAll(html.EscapeString(p), "https://trustant.ai", `<a href="https://trustant.ai">https://trustant.ai</a>`)
		h += "<p>" + escaped + "</p>"
	}
	return Mail{To: to, Subject: subject, Text: text, HTML: h + "</div>"}
}

func activationMail(cfg Config, a Account, secret string) Mail {
	return linkMail(a.Email, "Activate your Trustant account",
		"Welcome to Trustant. Your user name is "+a.Name+". Activate your account to start building your application.",
		"Activate my account", cfg.BaseURL+"/activate?token="+secret,
		"Applications on this server are for test purposes only and are removed after one day. Yours will be removed on "+
			a.Removal.UTC().Format(whenFormat)+".",
		"To build unlimited apps, get your own local Trustant and the server software at https://trustant.ai",
		"If you did not create this account, ignore this email.")
}

func resetMail(cfg Config, a Account, secret string) Mail {
	return linkMail(a.Email, "Choose a new Trustant password",
		"Somebody, hopefully you, asked to change the password of the Trustant account "+a.Name+".",
		"Choose a new password", cfg.BaseURL+"/reset?token="+secret,
		"The link is valid for one hour. If it was not you, ignore this email: your password does not change.")
}

// registrationNotice tells the operator about a new account: no link, no password.
func registrationNotice(cfg Config, a Account) Mail {
	text := fmt.Sprintf("New registration on %s\n\nUser name: %s\nEmail: %s\nRegistered: %s\nApplication: %s\nRemoval: %s\n",
		cfg.Domain, a.Name, a.Email, a.Created.UTC().Format(whenFormat), cfg.appURL(a.Name), a.Removal.UTC().Format(whenFormat))
	return Mail{To: cfg.MailNotify, Subject: "New Trustant registration: " + a.Name, Text: text,
		HTML: `<pre style="font-family:sans-serif">` + html.EscapeString(text) + "</pre>"}
}
