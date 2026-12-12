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

// S3 browser tools for the Web (static) and Data buckets (spec/23-browsers.md).
// A small AWS Signature V4 client: path-style requests to the app's S3
// endpoint (SeaweedFS in OpenServerless), region us-east-1. No SDK, so the
// build stays dependency-free and CGO-free.

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	pathpkg "path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	browseS3Region     = "us-east-1"
	browseS3ListMax    = 200
	browseS3TextMax    = 256 << 10
	browseS3ImageMax   = 4 << 20
	browseS3Download   = 8 << 20
	browseS3UploadMax  = 10 << 20
	browseS3KeyMax     = 1024
	browseS3EmptyHash  = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	browseS3AmzDateFmt = "20060102T150405Z"
)

var browseHTTP = &http.Client{Timeout: browseCallTimeout}

// awsURIEncode is the URI encoding SigV4 requires: every byte except the
// unreserved set is %XX (uppercase); '/' is kept only in a path.
func awsURIEncode(s string, keepSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && keepSlash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func awsCanonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vals := append([]string(nil), q[k]...)
		sort.Strings(vals)
		for _, v := range vals {
			parts = append(parts, awsURIEncode(k, false)+"="+awsURIEncode(v, false))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// sigV4 returns the Authorization header for a request. headers holds the
// signed headers by lowercase name; values are trimmed and inner whitespace
// runs collapsed to one space, as SigV4 canonical headers require.
func sigV4(method, canonicalURI, canonicalQuery string, headers map[string]string, payloadHash,
	accessKey, secretKey, region, service, amzDate string) string {
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHeaders strings.Builder
	for _, k := range names {
		canonHeaders.WriteString(k + ":" + strings.Join(strings.Fields(headers[k]), " ") + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{method, canonicalURI, canonicalQuery, canonHeaders.String(), signed, payloadHash}, "\n")
	date := amzDate[:8]
	scope := date + "/" + region + "/" + service + "/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	key := hmacSHA256([]byte("AWS4"+secretKey), date)
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, service)
	key = hmacSHA256(key, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(key, toSign))
	return "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope + ", SignedHeaders=" + signed + ", Signature=" + sig
}

// browseNow is the signing clock (tests pin it).
var browseNow = time.Now

// s3Endpoint is the app's S3 host:port; browseS3EndpointOverride lets tests
// point it at an httptest server.
var browseS3EndpointOverride string

func s3Endpoint(cfg *opsConfig) string {
	if browseS3EndpointOverride != "" {
		return browseS3EndpointOverride
	}
	if cfg.S3.Port == 0 {
		return cfg.S3.Host
	}
	return cfg.S3.Host + ":" + strconv.Itoa(cfg.S3.Port)
}

// s3Bucket maps the browser's bucket choice to the app's real bucket. A view
// never names a bucket itself, so it cannot reach another user's.
func s3Bucket(cfg *opsConfig, which string) (string, error) {
	if cfg.S3.Host == "" {
		return "", errors.New("S3 is not enabled for this app")
	}
	var name string
	switch which {
	case "web":
		name = cfg.S3.Bucket.Static
	case "data":
		name = cfg.S3.Bucket.Data
	default:
		return "", fmt.Errorf(`bucket must be "web" or "data", not %q`, which)
	}
	if name == "" {
		return "", fmt.Errorf("this app has no %s bucket", which)
	}
	return name, nil
}

func validS3Key(key string) error {
	if key == "" {
		return errors.New("an object key is required")
	}
	if len(key) > browseS3KeyMax {
		return errors.New("object key too long")
	}
	for _, r := range key {
		if r < 0x20 || r == 0x7f {
			return errors.New("object key contains control characters")
		}
	}
	return nil
}

// s3Do sends one signed request. key may be empty (bucket-level request).
func s3Do(ctx context.Context, cfg *opsConfig, method, bucket, key string, query url.Values, body []byte, extra map[string]string) (*http.Response, error) {
	host := s3Endpoint(cfg)
	path := "/" + awsURIEncode(bucket, false)
	if key != "" {
		path += "/" + awsURIEncode(key, true)
	}
	payloadHash := browseS3EmptyHash
	if len(body) > 0 {
		sum := sha256.Sum256(body)
		payloadHash = hex.EncodeToString(sum[:])
	}
	amzDate := browseNow().UTC().Format(browseS3AmzDateFmt)
	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	for k, v := range extra {
		headers[strings.ToLower(k)] = v
	}
	cq := awsCanonicalQuery(query)
	auth := sigV4(method, path, cq, headers, payloadHash, cfg.S3.Access.Key, cfg.S3.Secret.Key, browseS3Region, "s3", amzDate)

	req, err := http.NewRequestWithContext(ctx, method, "http://"+host+"/", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	// Opaque keeps Go from re-escaping the path differently from what was signed.
	req.URL.Opaque = "//" + host + path
	req.URL.RawQuery = cq
	req.Host = host
	for k, v := range headers {
		if k != "host" {
			req.Header.Set(k, v)
		}
	}
	req.Header.Set("Authorization", auth)
	req.ContentLength = int64(len(body))
	return browseHTTP.Do(req)
}

// s3Error turns a non-2xx S3 reply into an error with its <Message>.
func s3Error(resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	var e struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	if xml.Unmarshal(data, &e) == nil && (e.Code != "" || e.Message != "") {
		return fmt.Errorf("S3 %s: %s %s", resp.Status, e.Code, e.Message)
	}
	return fmt.Errorf("S3 %s", resp.Status)
}

type s3ListArgs struct {
	Bucket string `json:"bucket" jsonschema:"web (public static bucket) or data (private bucket)"`
	Prefix string `json:"prefix,omitempty" jsonschema:"folder to list, ending with /; empty for the root"`
	Token  string `json:"token,omitempty" jsonschema:"next_token of the previous page"`
}

type s3ObjectArgs struct {
	Bucket string `json:"bucket" jsonschema:"web or data"`
	Key    string `json:"key" jsonschema:"object key"`
}

type s3UploadArgs struct {
	Bucket      string `json:"bucket" jsonschema:"web or data"`
	Key         string `json:"key" jsonschema:"object key to write"`
	Data        string `json:"data" jsonschema:"file content, base64"`
	ContentType string `json:"content_type,omitempty" jsonschema:"MIME type"`
}

func s3List(ctx context.Context, cfg *opsConfig, a s3ListArgs) (map[string]any, error) {
	bucket, err := s3Bucket(cfg, a.Bucket)
	if err != nil {
		return nil, err
	}
	q := url.Values{"list-type": {"2"}, "delimiter": {"/"}, "max-keys": {strconv.Itoa(browseS3ListMax)}}
	if a.Prefix != "" {
		q.Set("prefix", a.Prefix)
	}
	if a.Token != "" {
		q.Set("continuation-token", a.Token)
	}
	resp, err := s3Do(ctx, cfg, http.MethodGet, bucket, "", q, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, s3Error(resp)
	}
	var out struct {
		IsTruncated           bool   `xml:"IsTruncated"`
		NextContinuationToken string `xml:"NextContinuationToken"`
		Contents              []struct {
			Key          string `xml:"Key"`
			Size         int64  `xml:"Size"`
			LastModified string `xml:"LastModified"`
		} `xml:"Contents"`
		CommonPrefixes []struct {
			Prefix string `xml:"Prefix"`
		} `xml:"CommonPrefixes"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("unreadable S3 listing: %w", err)
	}
	folders := make([]string, 0, len(out.CommonPrefixes))
	for _, p := range out.CommonPrefixes {
		folders = append(folders, p.Prefix)
	}
	objects := make([]map[string]any, 0, len(out.Contents))
	for _, c := range out.Contents {
		if c.Key == a.Prefix && strings.HasSuffix(c.Key, "/") {
			continue // the folder marker itself
		}
		objects = append(objects, map[string]any{"key": c.Key, "size": c.Size, "modified": c.LastModified})
	}
	res := map[string]any{"bucket": a.Bucket, "prefix": a.Prefix, "folders": folders, "objects": objects}
	if out.IsTruncated && out.NextContinuationToken != "" {
		res["next_token"] = out.NextContinuationToken
	}
	return res, nil
}

// s3Get fetches up to max bytes of an object. It reports the full size from
// Content-Range (ranged reply) or Content-Length.
func s3Get(ctx context.Context, cfg *opsConfig, a s3ObjectArgs, max int64) (data []byte, size int64, ctype string, err error) {
	bucket, err := s3Bucket(cfg, a.Bucket)
	if err != nil {
		return nil, 0, "", err
	}
	if err := validS3Key(a.Key); err != nil {
		return nil, 0, "", err
	}
	resp, err := s3Do(ctx, cfg, http.MethodGet, bucket, a.Key, nil, nil, map[string]string{"range": fmt.Sprintf("bytes=0-%d", max)})
	if err != nil {
		return nil, 0, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		return []byte{}, 0, resp.Header.Get("Content-Type"), nil // empty object
	}
	if resp.StatusCode/100 != 2 {
		return nil, 0, "", s3Error(resp)
	}
	size = resp.ContentLength
	if cr := resp.Header.Get("Content-Range"); cr != "" {
		if i := strings.LastIndex(cr, "/"); i >= 0 {
			if n, perr := strconv.ParseInt(cr[i+1:], 10, 64); perr == nil {
				size = n
			}
		}
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, 0, "", err
	}
	ctype = resp.Header.Get("Content-Type")
	if ctype == "" || ctype == "application/octet-stream" || ctype == "binary/octet-stream" {
		if t := mime.TypeByExtension(pathpkg.Ext(a.Key)); t != "" {
			ctype = t
		}
	}
	return data, size, ctype, nil
}

func s3Preview(ctx context.Context, cfg *opsConfig, a s3ObjectArgs) (map[string]any, error) {
	max := int64(browseS3TextMax)
	if strings.HasPrefix(mime.TypeByExtension(pathpkg.Ext(a.Key)), "image/") {
		max = browseS3ImageMax
	}
	data, size, ctype, err := s3Get(ctx, cfg, a, max)
	if err != nil {
		return nil, err
	}
	isImage := strings.HasPrefix(ctype, "image/") && !strings.Contains(ctype, "svg")
	// The key had no image extension but S3 says it is one: it was read with
	// the text limit, so read it again with the image limit.
	if isImage && max < browseS3ImageMax && size > int64(len(data)) && size <= browseS3ImageMax {
		if data, size, ctype, err = s3Get(ctx, cfg, a, browseS3ImageMax); err != nil {
			return nil, err
		}
	}
	out := map[string]any{"key": a.Key, "size": size, "content_type": ctype}
	switch {
	case isImage:
		// Never send a cut image: a partial file renders as a broken picture.
		if size > browseS3ImageMax || int64(len(data)) > browseS3ImageMax || int64(len(data)) < size {
			out["too_large"] = true
			return out, nil
		}
		out["image"] = "data:" + ctype + ";base64," + base64.StdEncoding.EncodeToString(data)
	default:
		truncated := int64(len(data)) > browseS3TextMax || size > int64(len(data))
		if int64(len(data)) > browseS3TextMax {
			data = data[:browseS3TextMax]
		}
		// A cut can split a UTF-8 rune: trim the partial tail before judging.
		text := data
		for len(text) > 0 && !utf8.Valid(text) && len(data)-len(text) < 4 {
			text = text[:len(text)-1]
		}
		if !utf8.Valid(text) || bytes.IndexByte(text, 0) >= 0 {
			out["binary"] = true
			return out, nil
		}
		out["text"] = string(text)
		out["truncated"] = truncated
	}
	return out, nil
}

func s3Download(ctx context.Context, cfg *opsConfig, a s3ObjectArgs) (map[string]any, error) {
	data, size, ctype, err := s3Get(ctx, cfg, a, browseS3Download)
	if err != nil {
		return nil, err
	}
	if size > browseS3Download || int64(len(data)) > browseS3Download {
		return nil, fmt.Errorf("the file is %d bytes; downloads here stop at %d MB — use rclone in the Terminal", size, browseS3Download>>20)
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	return map[string]any{"key": a.Key, "name": pathpkg.Base(a.Key), "size": len(data), "content_type": ctype,
		"data": base64.StdEncoding.EncodeToString(data)}, nil
}

func s3Upload(ctx context.Context, cfg *opsConfig, a s3UploadArgs) (map[string]any, error) {
	bucket, err := s3Bucket(cfg, a.Bucket)
	if err != nil {
		return nil, err
	}
	if err := validS3Key(a.Key); err != nil {
		return nil, err
	}
	if base64.StdEncoding.DecodedLen(len(a.Data)) > browseS3UploadMax+3 {
		return nil, fmt.Errorf("uploads here stop at %d MB", browseS3UploadMax>>20)
	}
	body, err := base64.StdEncoding.DecodeString(a.Data)
	if err != nil {
		return nil, fmt.Errorf("data is not base64: %w", err)
	}
	if len(body) > browseS3UploadMax {
		return nil, fmt.Errorf("uploads here stop at %d MB", browseS3UploadMax>>20)
	}
	ctype := a.ContentType
	if ctype == "" {
		ctype = mime.TypeByExtension(pathpkg.Ext(a.Key))
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	resp, err := s3Do(ctx, cfg, http.MethodPut, bucket, a.Key, nil, body, map[string]string{"content-type": ctype})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, s3Error(resp)
	}
	return map[string]any{"key": a.Key, "size": len(body), "content_type": ctype}, nil
}

func s3Delete(ctx context.Context, cfg *opsConfig, a s3ObjectArgs) (map[string]any, error) {
	bucket, err := s3Bucket(cfg, a.Bucket)
	if err != nil {
		return nil, err
	}
	if err := validS3Key(a.Key); err != nil {
		return nil, err
	}
	resp, err := s3Do(ctx, cfg, http.MethodDelete, bucket, a.Key, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, s3Error(resp)
	}
	return map[string]any{"key": a.Key, "deleted": true}, nil
}

func registerBrowseS3Tools() {
	defineBrowseTool("s3_list", "List one folder of the app's web or data bucket (for the bucket browsers).", s3List)
	defineBrowseTool("s3_preview", "Preview an object of the app's web or data bucket: text (256 KB) or image (4 MB).", s3Preview)
	defineBrowseTool("s3_download", "Download an object of the app's web or data bucket (8 MB max), base64.", s3Download)
	defineBrowseTool("s3_upload", "Write an object to the app's web or data bucket (10 MB max).", s3Upload)
	defineBrowseTool("s3_delete", "Delete an object from the app's web or data bucket.", s3Delete)
}
