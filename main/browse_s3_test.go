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
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The two published AWS Signature V4 examples.
func TestSigV4KnownVectors(t *testing.T) {
	// aws-sig-v4-test-suite get-vanilla.
	got := sigV4("GET", "/", "", map[string]string{"host": "example.amazonaws.com", "x-amz-date": "20150830T123600Z"},
		browseS3EmptyHash, "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", "20150830T123600Z")
	if !strings.HasSuffix(got, "Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31") ||
		!strings.Contains(got, "Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date,") {
		t.Errorf("get-vanilla: %s", got)
	}
	// S3 documentation: GET object with a Range header.
	got = sigV4("GET", "/test.txt", "", map[string]string{
		"host": "examplebucket.s3.amazonaws.com", "range": "bytes=0-9",
		"x-amz-content-sha256": browseS3EmptyHash, "x-amz-date": "20130524T000000Z",
	}, browseS3EmptyHash, "AKIAIOSFODNN7EXAMPLE", "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "us-east-1", "s3", "20130524T000000Z")
	if !strings.HasSuffix(got, "Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41") {
		t.Errorf("S3 GET object: %s", got)
	}
}

func TestAWSURIEncode(t *testing.T) {
	if got := awsURIEncode("a b/c~d+é", true); got != "a%20b/c~d%2B%C3%A9" {
		t.Errorf("path: %s", got)
	}
	if got := awsCanonicalQuery(url.Values{"prefix": {"a b/"}, "list-type": {"2"}}); got != "list-type=2&prefix=a%20b%2F" {
		t.Errorf("query: %s", got)
	}
}

func TestS3BucketMapping(t *testing.T) {
	cfg := &opsConfig{}
	if _, err := s3Bucket(cfg, "web"); err == nil {
		t.Fatal("no S3 must be an error")
	}
	cfg.S3.Host = "s3"
	cfg.S3.Bucket.Static, cfg.S3.Bucket.Data = "u-web", "u-data"
	for which, want := range map[string]string{"web": "u-web", "data": "u-data"} {
		if got, err := s3Bucket(cfg, which); err != nil || got != want {
			t.Errorf("%s -> %s %v", which, got, err)
		}
	}
	for _, bad := range []string{"", "u-web", "other-user-bucket", "../x"} {
		if _, err := s3Bucket(cfg, bad); err == nil {
			t.Errorf("bucket %q must be refused: a view never names a real bucket", bad)
		}
	}
}

// fakeS3 checks every request's signature and serves a tiny bucket.
type fakeS3 struct {
	mu      sync.Mutex
	objects map[string][]byte // "bucket/key"
	ctypes  map[string]string // "bucket/key" -> Content-Type; default application/octet-stream
	t       *testing.T
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Verify the signature over what actually arrived.
	path := r.URL.EscapedPath()
	headers := map[string]string{"host": r.Host}
	auth := r.Header.Get("Authorization")
	i := strings.Index(auth, "SignedHeaders=")
	for _, h := range strings.Split(strings.SplitN(auth[i+len("SignedHeaders="):], ",", 2)[0], ";") {
		if h != "host" {
			headers[h] = r.Header.Get(h)
		}
	}
	body, _ := io.ReadAll(r.Body)
	want := sigV4(r.Method, path, r.URL.RawQuery, headers, r.Header.Get("x-amz-content-sha256"),
		"AK", "SK", "us-east-1", "s3", r.Header.Get("x-amz-date"))
	if auth != want {
		f.t.Errorf("bad signature for %s %s\n got %s\nwant %s", r.Method, r.URL, auth, want)
		w.WriteHeader(403)
		return
	}
	k, _ := url.PathUnescape(strings.TrimPrefix(path, "/"))
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "GET" && r.URL.Query().Get("list-type") == "2":
		w.Write([]byte(`<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>tok</NextContinuationToken>` +
			`<Contents><Key>docs/</Key><Size>0</Size></Contents>` +
			`<Contents><Key>docs/a b.txt</Key><Size>5</Size><LastModified>2026-01-01T00:00:00.000Z</LastModified></Contents>` +
			`<CommonPrefixes><Prefix>docs/img/</Prefix></CommonPrefixes></ListBucketResult>`))
	case r.Method == "GET":
		data, ok := f.objects[k]
		if !ok {
			w.WriteHeader(404)
			w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>The key does not exist</Message></Error>`))
			return
		}
		ctype := f.ctypes[k]
		if ctype == "" {
			ctype = "application/octet-stream"
		}
		full := len(data)
		if rng := strings.TrimPrefix(r.Header.Get("range"), "bytes=0-"); rng != r.Header.Get("range") {
			if end, err := strconv.Atoi(rng); err == nil && end+1 < len(data) {
				data = data[:end+1]
			}
		}
		w.Header().Set("Content-Type", ctype)
		w.Header().Set("Content-Range", "bytes 0-"+strconv.Itoa(len(data)-1)+"/"+strconv.Itoa(full))
		w.WriteHeader(206)
		w.Write(data)
	case r.Method == "PUT":
		f.objects[k] = body
	case r.Method == "DELETE":
		delete(f.objects, k)
		w.WriteHeader(204)
	}
}

func TestS3ToolsAgainstFakeServer(t *testing.T) {
	f := &fakeS3{objects: map[string][]byte{"u-data/docs/a b.txt": []byte("hello")}, t: t}
	srv := httptest.NewServer(f)
	defer srv.Close()
	saved, savedNow := browseS3EndpointOverride, browseNow
	browseS3EndpointOverride = strings.TrimPrefix(srv.URL, "http://")
	browseNow = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	t.Cleanup(func() { browseS3EndpointOverride, browseNow = saved, savedNow })

	cfg := &opsConfig{}
	cfg.S3.Host = "s3"
	cfg.S3.Bucket.Static, cfg.S3.Bucket.Data = "u-web", "u-data"
	cfg.S3.Access.Key, cfg.S3.Secret.Key = "AK", "SK"
	ctx := context.Background()

	list, err := s3List(ctx, cfg, s3ListArgs{Bucket: "data", Prefix: "docs/"})
	if err != nil {
		t.Fatal(err)
	}
	objs := list["objects"].([]map[string]any)
	if len(objs) != 1 || objs[0]["key"] != "docs/a b.txt" || list["next_token"] != "tok" ||
		list["folders"].([]string)[0] != "docs/img/" {
		t.Fatalf("list: %v", list)
	}
	pv, err := s3Preview(ctx, cfg, s3ObjectArgs{Bucket: "data", Key: "docs/a b.txt"})
	if err != nil || pv["text"] != "hello" || pv["size"] != int64(5) {
		t.Fatalf("preview: %v %v", pv, err)
	}
	if _, err := s3Upload(ctx, cfg, s3UploadArgs{Bucket: "web", Key: "img/x+y.png", Data: base64.StdEncoding.EncodeToString([]byte{0x89, 'P', 'N', 'G'})}); err != nil {
		t.Fatal(err)
	}
	if string(f.objects["u-web/img/x+y.png"]) != "\x89PNG" {
		t.Fatalf("upload landed elsewhere: %v", f.objects)
	}
	dl, err := s3Download(ctx, cfg, s3ObjectArgs{Bucket: "web", Key: "img/x+y.png"})
	if err != nil || dl["name"] != "x+y.png" || dl["content_type"] != "image/png" {
		t.Fatalf("download: %v %v", dl, err)
	}
	if _, err := s3Delete(ctx, cfg, s3ObjectArgs{Bucket: "web", Key: "img/x+y.png"}); err != nil || f.objects["u-web/img/x+y.png"] != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s3Preview(ctx, cfg, s3ObjectArgs{Bucket: "data", Key: "missing"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("S3 error message: %v", err)
	}
	if _, err := s3Upload(ctx, cfg, s3UploadArgs{Bucket: "web", Key: "big", Data: base64.StdEncoding.EncodeToString(make([]byte, browseS3UploadMax+1))}); err == nil {
		t.Fatal("an upload over the cap must be refused")
	}
	if _, err := s3Preview(ctx, cfg, s3ObjectArgs{Bucket: "data", Key: "a\nb"}); err == nil {
		t.Fatal("a key with control characters must be refused")
	}
}

// An image whose key has no image extension is first read with the text
// limit; it must be read again whole, and a cut image is never sent (PR #289
// review).
func TestS3PreviewImageWithoutExtension(t *testing.T) {
	img := append([]byte{0x89, 'P', 'N', 'G'}, make([]byte, browseS3TextMax*2)...)
	big := make([]byte, browseS3ImageMax+10)
	f := &fakeS3{
		objects: map[string][]byte{"u-data/photo": img, "u-data/huge": big},
		ctypes:  map[string]string{"u-data/photo": "image/png", "u-data/huge": "image/png"},
		t:       t,
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	saved, savedNow := browseS3EndpointOverride, browseNow
	browseS3EndpointOverride = strings.TrimPrefix(srv.URL, "http://")
	browseNow = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	t.Cleanup(func() { browseS3EndpointOverride, browseNow = saved, savedNow })

	cfg := &opsConfig{}
	cfg.S3.Host = "s3"
	cfg.S3.Bucket.Static, cfg.S3.Bucket.Data = "u-web", "u-data"
	cfg.S3.Access.Key, cfg.S3.Secret.Key = "AK", "SK"
	ctx := context.Background()

	pv, err := s3Preview(ctx, cfg, s3ObjectArgs{Bucket: "data", Key: "photo"})
	if err != nil {
		t.Fatal(err)
	}
	want := "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)
	if pv["image"] != want || pv["too_large"] != nil {
		t.Fatalf("image without extension must be previewed whole: too_large=%v, image len %d, want %d",
			pv["too_large"], len(fmt.Sprint(pv["image"])), len(want))
	}
	pv, err = s3Preview(ctx, cfg, s3ObjectArgs{Bucket: "data", Key: "huge"})
	if err != nil || pv["too_large"] != true || pv["image"] != nil {
		t.Fatalf("an image over the limit must be refused, not cut: %v %v", pv["too_large"], err)
	}
}

// SigV4 canonical header values collapse inner whitespace runs: a content
// type with a double space must sign like the single-spaced one.
func TestSigV4CollapsesHeaderWhitespace(t *testing.T) {
	sign := func(ct string) string {
		return sigV4("PUT", "/k", "", map[string]string{"content-type": ct, "host": "h"},
			browseS3EmptyHash, "AK", "SK", "us-east-1", "s3", "20250101T000000Z")
	}
	if sign("text/plain;  charset=utf-8") != sign("text/plain; charset=utf-8") {
		t.Error("inner whitespace runs are not collapsed")
	}
}
