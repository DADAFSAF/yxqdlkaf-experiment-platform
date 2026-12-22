package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"strings"
)

type evidenceFile struct {
	Ref    struct{ ID, Version string }
	Size   *int64 `json:"size_bytes"`
	SHA256 string
}

// Keep the report selectors identical for both reads. A metadata response may
// describe a gap, so let the content endpoint return its specific 409 or 410.
func (c call) download(client *http.Client, req *http.Request) error {
	meta := req.Clone(req.Context())
	meta.URL.Path = strings.TrimSuffix(meta.URL.Path, "/content")
	res, err := client.Do(meta)
	if err != nil {
		return err
	}
	lookup := c
	lookup.name = "evidence"
	var buf bytes.Buffer
	err = lookup.response(meta, res, &buf)
	res.Body.Close()
	if err != nil {
		return err
	}
	var item struct{ Artifact *evidenceFile }
	if err := json.Unmarshal(buf.Bytes(), &item); err != nil {
		return err
	}
	res, err = client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return c.response(req, res, io.Discard)
	}
	kind, _, err := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if res.StatusCode != http.StatusOK || err != nil || kind != "application/octet-stream" || res.Header.Get("Content-Range") != "" {
		return errors.New("expected a complete evidence response")
	}
	file := item.Artifact
	if file == nil || file.Ref.ID == "" || file.Ref.Version == "" || file.Size == nil || *file.Size < 0 || *file.Size == math.MaxInt64 || !hexDigest.MatchString(file.SHA256) {
		return errors.New("invalid evidence file metadata")
	}
	if res.ContentLength >= 0 && res.ContentLength != *file.Size {
		return errors.New("evidence size differs from metadata")
	}
	return saveBody(c.output, res.Body, *file.Size, file.SHA256)
}

// Exclusive creation never replaces a user's file. Limit even chunked bodies
// to one byte past the indexed size and discard failed transfers.
func saveBody(name string, src io.Reader, size int64, digest string) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, size+1))
	if err == nil && (n != size || hex.EncodeToString(h.Sum(nil)) != digest) {
		err = errors.New("evidence size or SHA-256 differs from metadata")
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
}
