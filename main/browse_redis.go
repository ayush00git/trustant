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

// Redis browser tools (spec/23-browsers.md). A minimal RESP2 client with a
// fixed command allowlist: every key the browser touches is scoped to the
// app's prefix, the same rule as image/redis-mcp (validate_prefix,
// scope_value). The view shows keys without the prefix.

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	browseRedisScanCount = 200
	// Pages one redis_scan goes through until it has browseRedisPage keys: the
	// keys of other apps leave most pages empty.
	browseRedisScanRounds = 100
	browseRedisPage       = 200
	browseRedisValueMax   = 256 << 10
	browseRedisReplyMax   = 8 << 20
)

// browseRedisCommands is every command the browser may send.
var browseRedisCommands = map[string]bool{
	"AUTH": true, "SCAN": true, "TYPE": true, "PTTL": true, "STRLEN": true, "GETRANGE": true,
	"HLEN": true, "HSCAN": true, "LLEN": true, "LRANGE": true, "SCARD": true, "SSCAN": true,
	"ZCARD": true, "ZRANGE": true, "XLEN": true, "XRANGE": true,
	"SET": true, "DEL": true, "EXPIRE": true, "PERSIST": true,
}

// browseRedisAdminCommands is every command the administrator connection may
// send: it only lists keys, see redisListKeys.
var browseRedisAdminCommands = map[string]bool{"AUTH": true, "SCAN": true}

// browseRedisAdminPassword reads the Redis administrator's password from the
// cluster. Read for each use, never stored, logged or returned. A variable so
// that tests can replace it.
var browseRedisAdminPassword = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "ops", "util", "kubeget", "wsk/controller", ".spec.redis.default.password").Output()
	if err != nil {
		return "", err
	}
	pw := strings.TrimSpace(string(out))
	if pw == "" {
		return "", errors.New("the cluster has no Redis administrator password")
	}
	return pw, nil
}

// browseRedisAddrOverride lets tests point the client at a fake server.
var browseRedisAddrOverride string

func validRedisPrefix(prefix string) error {
	if prefix == "" || !strings.HasSuffix(prefix, ":") {
		return errors.New("the app's Redis prefix must be non-empty and end with ':'")
	}
	for _, r := range prefix {
		if strings.ContainsRune("*?[]\\", r) || r < 0x20 {
			return errors.New("the app's Redis prefix contains unsupported characters")
		}
	}
	return nil
}

// scopeRedisKey puts a key under the prefix. The view always sends keys as it
// shows them, without the prefix, so the prefix is always added: a stored key
// that itself starts with the prefix text still round-trips exactly.
func scopeRedisKey(prefix, key string) (string, error) {
	if key == "" {
		return "", errors.New("a key is required")
	}
	return prefix + key, nil
}

type redisError string

func (e redisError) Error() string { return "Redis: " + string(e) }

type redisConn struct {
	c net.Conn
	r *bufio.Reader
	// allow is the set of commands this connection may send.
	allow map[string]bool
	// budget, when > 0, caps the bulk bytes kept from the replies still to
	// be read: each element keeps at most browseRedisValueMax bytes and the
	// whole reply at most budget, the rest is read and dropped. cut records
	// that something was truncated. Set it before reading a key's value.
	budget int
	cut    bool
}

// redisTrunc is a bulk string cut short by the reply budget.
type redisTrunc struct {
	data []byte
	size int
}

func dialRedis(ctx context.Context, cfg *opsConfig) (*redisConn, string, error) {
	if cfg.Redis.Service == "" || cfg.Redis.Port == 0 {
		return nil, "", errors.New("Redis is not enabled for this app")
	}
	prefix := cfg.Redis.Prefix
	if err := validRedisPrefix(prefix); err != nil {
		return nil, "", err
	}
	var auth []string
	if cfg.Redis.Password != "" {
		auth = []string{"AUTH", cfg.Redis.Password}
		if user := redisUsername(cfg); user != "" {
			auth = []string{"AUTH", user, cfg.Redis.Password}
		}
	}
	rc, err := connectRedis(ctx, cfg, browseRedisCommands, auth)
	if err != nil {
		return nil, "", err
	}
	return rc, prefix, nil
}

// dialRedisAdmin connects as the administrator, to list keys only.
func dialRedisAdmin(ctx context.Context, cfg *opsConfig) (*redisConn, error) {
	pw, err := browseRedisAdminPassword(ctx)
	if err != nil {
		return nil, err
	}
	return connectRedis(ctx, cfg, browseRedisAdminCommands, []string{"AUTH", "default", pw})
}

func connectRedis(ctx context.Context, cfg *opsConfig, allow map[string]bool, auth []string) (*redisConn, error) {
	addr := browseRedisAddrOverride
	if addr == "" {
		addr = net.JoinHostPort(cfg.Redis.Service, strconv.Itoa(cfg.Redis.Port))
	}
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
	}
	rc := &redisConn{c: c, r: bufio.NewReader(c), allow: allow}
	if len(auth) > 0 {
		if _, err := rc.do(auth...); err != nil {
			c.Close()
			return nil, err
		}
	}
	return rc, nil
}

func (rc *redisConn) Close() error { return rc.c.Close() }

func (rc *redisConn) send(args ...string) error {
	if len(args) == 0 || !rc.allow[strings.ToUpper(args[0])] {
		return fmt.Errorf("command %q is not allowed in the browser", args[:min(1, len(args))])
	}
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	_, err := io.WriteString(rc.c, b.String())
	return err
}

func (rc *redisConn) do(args ...string) (any, error) {
	if err := rc.send(args...); err != nil {
		return nil, err
	}
	return rc.read(0)
}

// pipeline sends every command, then reads every reply. A per-command error
// is returned as a redisError value in the slice.
func (rc *redisConn) pipeline(cmds [][]string) ([]any, error) {
	for _, c := range cmds {
		if err := rc.send(c...); err != nil {
			return nil, err
		}
	}
	out := make([]any, len(cmds))
	for i := range cmds {
		v, err := rc.read(0)
		var re redisError
		if errors.As(err, &re) {
			out[i] = re
			continue
		}
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func (rc *redisConn) line() (string, error) {
	s, err := rc.r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(s, "\r\n"), nil
}

// read parses one RESP2 reply: string, int64, []byte (bulk), []any, or nil.
func (rc *redisConn) read(depth int) (any, error) {
	if depth > 8 {
		return nil, errors.New("Redis reply nested too deep")
	}
	l, err := rc.line()
	if err != nil {
		return nil, err
	}
	if l == "" {
		return nil, errors.New("empty Redis reply")
	}
	switch l[0] {
	case '+':
		return l[1:], nil
	case '-':
		return nil, redisError(l[1:])
	case ':':
		return strconv.ParseInt(l[1:], 10, 64)
	case '$':
		n, err := strconv.Atoi(l[1:])
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		if rc.budget > 0 && (n > browseRedisValueMax || n > rc.budget) {
			keep := min(n, browseRedisValueMax, rc.budget)
			buf := make([]byte, keep)
			if _, err := io.ReadFull(rc.r, buf); err != nil {
				return nil, err
			}
			if _, err := io.CopyN(io.Discard, rc.r, int64(n-keep+2)); err != nil {
				return nil, err
			}
			rc.budget -= keep
			if rc.budget == 0 {
				rc.budget = -1 // spent: every further element keeps nothing
			}
			rc.cut = true
			return redisTrunc{data: buf, size: n}, nil
		}
		if rc.budget < 0 {
			if _, err := io.CopyN(io.Discard, rc.r, int64(n+2)); err != nil {
				return nil, err
			}
			rc.cut = true
			return redisTrunc{size: n}, nil
		}
		if n > browseRedisReplyMax {
			return nil, errors.New("Redis value too large")
		}
		if rc.budget > 0 {
			rc.budget -= n
			if rc.budget == 0 {
				rc.budget = -1
			}
		}
		buf := make([]byte, n+2)
		if _, err := io.ReadFull(rc.r, buf); err != nil {
			return nil, err
		}
		return buf[:n], nil
	case '*':
		n, err := strconv.Atoi(l[1:])
		if err != nil {
			return nil, err
		}
		if n < 0 {
			return nil, nil
		}
		if n > 1<<20 {
			return nil, errors.New("Redis reply too long")
		}
		arr := make([]any, n)
		for i := range arr {
			if arr[i], err = rc.read(depth + 1); err != nil {
				var re redisError
				if !errors.As(err, &re) {
					return nil, err
				}
				arr[i] = re
			}
		}
		return arr, nil
	}
	return nil, fmt.Errorf("unexpected Redis reply %q", l)
}

func redisStr(v any) string {
	switch t := v.(type) {
	case []byte:
		return string(t)
	case string:
		return t
	case int64:
		return strconv.FormatInt(t, 10)
	case redisTrunc:
		// What the reply budget kept: an entry ID or a field name past the
		// budget must not collapse to "" and collide with its siblings.
		return string(t.data) + "…"
	}
	return ""
}

func redisInt(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case []byte:
		n, _ := strconv.ParseInt(string(t), 10, 64)
		return n
	}
	return 0
}

// redisDisplay makes a value JSON-safe: UTF-8 text as is, anything else as
// base64 with a marker.
func redisDisplay(v any) any {
	if t, ok := v.(redisTrunc); ok {
		b := t.data
		for len(b) > 0 && !utf8.Valid(b) && len(t.data)-len(b) < utf8.UTFMax {
			b = b[:len(b)-1] // a cut may split the last rune
		}
		if utf8.Valid(b) {
			return fmt.Sprintf("%s… [truncated, %d bytes]", b, t.size)
		}
		return map[string]any{"base64": base64.StdEncoding.EncodeToString(t.data), "truncated": true, "size": t.size}
	}
	b, ok := v.([]byte)
	if !ok {
		if s, ok := v.(string); ok {
			return s
		}
		return v
	}
	if utf8.Valid(b) {
		return string(b)
	}
	return map[string]any{"base64": base64.StdEncoding.EncodeToString(b)}
}

type redisScanArgs struct {
	Pattern string `json:"pattern,omitempty" jsonschema:"glob pattern on the key, without the app prefix; default *"`
	Cursor  string `json:"cursor,omitempty" jsonschema:"cursor of the previous page; empty or 0 to start"`
}

type redisKeyArgs struct {
	Key    string `json:"key" jsonschema:"the key, without the app prefix"`
	Offset int    `json:"offset,omitempty" jsonschema:"first element (lists, sorted sets)"`
	Cursor string `json:"cursor,omitempty" jsonschema:"cursor (hashes, sets)"`
}

type redisSetArgs struct {
	Key   string `json:"key" jsonschema:"the key, without the app prefix"`
	Value string `json:"value" jsonschema:"string value"`
	TTL   int64  `json:"ttl,omitempty" jsonschema:"expiry in seconds; 0 keeps no expiry"`
	NX    bool   `json:"nx,omitempty" jsonschema:"only create the key: fail if it already exists"`
}

type redisExpireArgs struct {
	Key string `json:"key" jsonschema:"the key, without the app prefix"`
	TTL int64  `json:"ttl" jsonschema:"expiry in seconds; 0 or less removes the expiry"`
}

// redisInfo tells the view the app's prefix without connecting, so it can show
// it also when Redis does not answer.
func redisInfo(_ context.Context, cfg *opsConfig, _ struct{}) (map[string]any, error) {
	if err := validRedisPrefix(cfg.Redis.Prefix); err != nil {
		return nil, err
	}
	return map[string]any{"prefix": cfg.Redis.Prefix}, nil
}

var errRedisNoListing = errors.New("Listing keys is not available: this Redis does not let an app list keys, and Trustant could not use the administrator account.")

func isRedisNoPerm(err error) bool {
	var re redisError
	return errors.As(err, &re) && strings.HasPrefix(string(re), "NOPERM")
}

// redisScanPage runs one SCAN MATCH and returns the next cursor and the keys.
func redisScanPage(rc *redisConn, cursor, match string) (string, []any, error) {
	v, err := rc.do("SCAN", cursor, "MATCH", match, "COUNT", strconv.Itoa(browseRedisScanCount))
	if err != nil {
		return "", nil, err
	}
	arr, ok := v.([]any)
	if !ok || len(arr) != 2 {
		return "", nil, errors.New("unexpected SCAN reply")
	}
	keys, _ := arr[1].([]any)
	return redisStr(arr[0]), keys, nil
}

// redisListKeys lists the keys that match prefix+pattern. OpenServerless
// refuses SCAN to an app's user, because Redis does not limit SCAN to the keys
// a user may access. Only then the administrator lists them: the match always
// starts with the app's prefix, and a key outside it is dropped.
func redisListKeys(ctx context.Context, cfg *opsConfig, rc *redisConn, prefix, pattern, cursor string) (string, []string, error) {
	// MATCH is anchored at the start, so the literal prefix (validated free of
	// glob characters) keeps the scan inside the app's keys.
	match := prefix + pattern
	next, page, err := redisScanPage(rc, cursor, match)
	if isRedisNoPerm(err) {
		admin, aerr := dialRedisAdmin(ctx, cfg)
		if aerr != nil {
			log.Printf("redis browser: no administrator access to list keys: %v", aerr)
			return "", nil, errRedisNoListing
		}
		defer admin.Close()
		rc = admin
		next, page, err = redisScanPage(rc, cursor, match)
	}
	var keys []string
	seen := map[string]bool{} // SCAN may return a key twice
	for round := 1; ; round++ {
		if err != nil {
			return "", nil, err
		}
		for _, k := range page {
			key := redisStr(k)
			if strings.HasPrefix(key, prefix) && !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
		if next == "0" || len(keys) >= browseRedisPage || round >= browseRedisScanRounds {
			return next, keys, nil
		}
		next, page, err = redisScanPage(rc, next, match)
	}
}

func redisScan(ctx context.Context, cfg *opsConfig, a redisScanArgs) (map[string]any, error) {
	rc, prefix, err := dialRedis(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	pattern := a.Pattern
	if pattern == "" {
		pattern = "*"
	}
	cursor := a.Cursor
	if cursor == "" {
		cursor = "0"
	}
	if _, err := strconv.ParseUint(cursor, 10, 64); err != nil {
		return nil, errors.New("invalid cursor")
	}
	next, keys, err := redisListKeys(ctx, cfg, rc, prefix, pattern, cursor)
	if errors.Is(err, errRedisNoListing) {
		return map[string]any{"prefix": prefix, "pattern": pattern, "keys": []map[string]any{}, "cursor": "0", "done": true, "listing_error": err.Error()}, nil
	}
	if err != nil {
		return nil, err
	}
	var cmds [][]string
	for _, key := range keys {
		cmds = append(cmds, []string{"TYPE", key}, []string{"PTTL", key})
	}
	replies, err := rc.pipeline(cmds)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(keys))
	for i, key := range keys {
		items = append(items, map[string]any{
			"key":    strings.TrimPrefix(key, prefix),
			"type":   redisStr(replies[2*i]),
			"ttl_ms": redisInt(replies[2*i+1]),
		})
	}
	out := map[string]any{"prefix": prefix, "pattern": pattern, "keys": items, "cursor": next}
	if next == "0" {
		out["done"] = true
	}
	return out, nil
}

func redisGet(ctx context.Context, cfg *opsConfig, a redisKeyArgs) (map[string]any, error) {
	rc, prefix, err := dialRedis(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	key, err := scopeRedisKey(prefix, a.Key)
	if err != nil {
		return nil, err
	}
	meta, err := rc.pipeline([][]string{{"TYPE", key}, {"PTTL", key}})
	if err != nil {
		return nil, err
	}
	typ := redisStr(meta[0])
	out := map[string]any{"key": strings.TrimPrefix(key, prefix), "type": typ, "ttl_ms": redisInt(meta[1])}
	// Cap what one key can pull into memory: elements are cut, not failed.
	rc.budget = browseRedisReplyMax
	defer func() {
		if rc.cut && typ != "string" {
			out["elements_truncated"] = true
		}
	}()
	offset := a.Offset
	if offset < 0 {
		offset = 0
	}
	cursor := a.Cursor
	if cursor == "" {
		cursor = "0"
	}
	if _, err := strconv.ParseUint(cursor, 10, 64); err != nil {
		return nil, errors.New("invalid cursor")
	}
	page := strconv.Itoa(browseRedisPage)
	switch typ {
	case "none":
		return nil, fmt.Errorf("key %q does not exist", out["key"])
	case "string":
		r, err := rc.pipeline([][]string{{"STRLEN", key}, {"GETRANGE", key, "0", strconv.Itoa(browseRedisValueMax - 1)}})
		if err != nil {
			return nil, err
		}
		n := redisInt(r[0])
		out["length"] = n
		out["value"] = redisDisplay(r[1])
		out["truncated"] = n > browseRedisValueMax
	case "hash":
		r, err := rc.pipeline([][]string{{"HLEN", key}, {"HSCAN", key, cursor, "COUNT", page}})
		if err != nil {
			return nil, err
		}
		out["length"] = redisInt(r[0])
		next, fields := redisScanReply(r[1])
		entries := make([]map[string]any, 0, len(fields)/2)
		for i := 0; i+1 < len(fields); i += 2 {
			entries = append(entries, map[string]any{"field": redisDisplay(fields[i]), "value": redisDisplay(fields[i+1])})
		}
		out["entries"], out["cursor"] = entries, next
	case "set":
		r, err := rc.pipeline([][]string{{"SCARD", key}, {"SSCAN", key, cursor, "COUNT", page}})
		if err != nil {
			return nil, err
		}
		out["length"] = redisInt(r[0])
		next, members := redisScanReply(r[1])
		vals := make([]any, 0, len(members))
		for _, m := range members {
			vals = append(vals, redisDisplay(m))
		}
		out["members"], out["cursor"] = vals, next
	case "list":
		r, err := rc.pipeline([][]string{{"LLEN", key}, {"LRANGE", key, strconv.Itoa(offset), strconv.Itoa(offset + browseRedisPage - 1)}})
		if err != nil {
			return nil, err
		}
		out["length"] = redisInt(r[0])
		items, _ := r[1].([]any)
		vals := make([]any, 0, len(items))
		for _, it := range items {
			vals = append(vals, redisDisplay(it))
		}
		out["items"], out["offset"] = vals, offset
	case "zset":
		r, err := rc.pipeline([][]string{{"ZCARD", key}, {"ZRANGE", key, strconv.Itoa(offset), strconv.Itoa(offset + browseRedisPage - 1), "WITHSCORES"}})
		if err != nil {
			return nil, err
		}
		out["length"] = redisInt(r[0])
		items, _ := r[1].([]any)
		entries := make([]map[string]any, 0, len(items)/2)
		for i := 0; i+1 < len(items); i += 2 {
			entries = append(entries, map[string]any{"member": redisDisplay(items[i]), "score": redisStr(items[i+1])})
		}
		out["entries"], out["offset"] = entries, offset
	case "stream":
		r, err := rc.pipeline([][]string{{"XLEN", key}, {"XRANGE", key, "-", "+", "COUNT", "100"}})
		if err != nil {
			return nil, err
		}
		out["length"] = redisInt(r[0])
		items, _ := r[1].([]any)
		entries := make([]map[string]any, 0, len(items))
		for _, it := range items {
			pair, _ := it.([]any)
			if len(pair) != 2 {
				continue
			}
			kv, _ := pair[1].([]any)
			fields := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				fields[redisStr(kv[i])] = redisDisplay(kv[i+1])
			}
			entries = append(entries, map[string]any{"id": redisStr(pair[0]), "fields": fields})
		}
		out["entries"] = entries
	default:
		out["unsupported"] = true
	}
	return out, nil
}

func redisScanReply(v any) (string, []any) {
	arr, _ := v.([]any)
	if len(arr) != 2 {
		return "0", nil
	}
	items, _ := arr[1].([]any)
	return redisStr(arr[0]), items
}

func redisSet(ctx context.Context, cfg *opsConfig, a redisSetArgs) (map[string]any, error) {
	if len(a.Value) > browseRedisValueMax {
		return nil, fmt.Errorf("values written here stop at %d KB", browseRedisValueMax>>10)
	}
	rc, prefix, err := dialRedis(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	key, err := scopeRedisKey(prefix, a.Key)
	if err != nil {
		return nil, err
	}
	args := []string{"SET", key, a.Value}
	if a.TTL > 0 {
		args = append(args, "EX", strconv.FormatInt(a.TTL, 10))
	}
	// NX: creating a key must never replace an existing one, of any type.
	if a.NX {
		args = append(args, "NX")
	}
	reply, err := rc.do(args...)
	if err != nil {
		return nil, err
	}
	if a.NX && reply == nil {
		return nil, fmt.Errorf("key %q already exists", strings.TrimPrefix(key, prefix))
	}
	return map[string]any{"key": strings.TrimPrefix(key, prefix), "set": true}, nil
}

func redisDel(ctx context.Context, cfg *opsConfig, a redisKeyArgs) (map[string]any, error) {
	rc, prefix, err := dialRedis(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	key, err := scopeRedisKey(prefix, a.Key)
	if err != nil {
		return nil, err
	}
	v, err := rc.do("DEL", key)
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": strings.TrimPrefix(key, prefix), "deleted": redisInt(v) > 0}, nil
}

func redisExpire(ctx context.Context, cfg *opsConfig, a redisExpireArgs) (map[string]any, error) {
	rc, prefix, err := dialRedis(ctx, cfg)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	key, err := scopeRedisKey(prefix, a.Key)
	if err != nil {
		return nil, err
	}
	var v any
	if a.TTL > 0 {
		v, err = rc.do("EXPIRE", key, strconv.FormatInt(a.TTL, 10))
	} else {
		v, err = rc.do("PERSIST", key)
	}
	if err != nil {
		return nil, err
	}
	return map[string]any{"key": strings.TrimPrefix(key, prefix), "changed": redisInt(v) > 0}, nil
}

func registerBrowseRedisTools() {
	defineBrowseTool("redis_info", "The prefix of the app's Redis keys (for the Redis browser).", redisInfo)
	defineBrowseTool("redis_scan", "Scan the app's Redis keys (inside its prefix), with type and TTL (for the Redis browser).", redisScan)
	defineBrowseTool("redis_get", "Read one Redis key of the app: its type, TTL and a page of its value.", redisGet)
	defineBrowseTool("redis_set", "Set a string key of the app's Redis, optionally with a TTL; with nx it only creates the key.", redisSet)
	defineBrowseTool("redis_del", "Delete one key of the app's Redis.", redisDel)
	defineBrowseTool("redis_expire", "Set or remove the expiry of one key of the app's Redis.", redisExpire)
}
