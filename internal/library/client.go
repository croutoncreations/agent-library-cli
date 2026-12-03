// Package library is the reusable Agent Library HTTP client. It has no CLI dependencies.
package library

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type Project struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Path   string `json:"path"`
	Access string `json:"access"`
}
type File struct {
	ID          string         `json:"id"`
	ProjectID   string         `json:"project_id"`
	Title       string         `json:"title"`
	Folder      string         `json:"folder"`
	Kind        string         `json:"kind"`
	Revision    int            `json:"revision"`
	MetaVersion int            `json:"meta_version"`
	WebURL      string         `json:"web_url"`
	Review      map[string]any `json:"review,omitempty"`
}
type Revision struct {
	Rev    int    `json:"rev"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	MIME   string `json:"mime"`
}
type FileRead struct {
	File     File     `json:"file"`
	Revision Revision `json:"revision"`
	Body     string   `json:"body,omitempty"`
	Content  string   `json:"content,omitempty"`
}
type WriteResult struct {
	ArtifactID  string `json:"artifact_id"`
	Revision    int    `json:"revision,omitempty"`
	MetaVersion int    `json:"meta_version,omitempty"`
	Status      string `json:"status,omitempty"`
	ProposalID  string `json:"proposal_id,omitempty"`
	WebURL      string `json:"web_url,omitempty"`
}
type Client struct {
	Host, Token string
	HTTP        *http.Client
	RetryDelay  time.Duration
}
type APIError struct {
	Status        int
	Code, Message string
	Details       map[string]any
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s (HTTP %d): %s", e.Code, e.Status, e.Message)
}
func New(host, token string) (*Client, error) {
	u, e := url.Parse(strings.TrimRight(host, "/"))
	if e != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("host must be an HTTPS origin without credentials, path or query")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("HTTPS is required except on loopback")
	}
	return &Client{Host: strings.TrimRight(u.String(), "/"), Token: token, HTTP: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, RetryDelay: time.Second}, nil
}
func NewKey() string { var b [16]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func (c *Client) endpoint(path string) (string, error) {
	u, e := url.Parse(path)
	if e != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/v1/") || strings.Contains(u.Path, "..") || strings.Contains(u.Path, "\\") {
		return "", errors.New("refusing unexpected API or transfer URL")
	}
	return c.Host + u.String(), nil
}
func (c *Client) responseError(r *http.Response) error {
	defer r.Body.Close()
	var v struct {
		Error struct {
			Code    string         `json:"code"`
			Message string         `json:"message"`
			Details map[string]any `json:"-"`
		} `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 65536))
	json.Unmarshal(b, &v)
	code := v.Error.Code
	if !regexp.MustCompile(`^[a-z0-9_]{1,80}$`).MatchString(code) {
		code = "request_failed"
	}
	msg := v.Error.Message
	if msg == "" {
		msg = http.StatusText(r.StatusCode)
	}
	if c.Token != "" {
		msg = strings.ReplaceAll(msg, c.Token, "[redacted]")
	}
	msg = strings.Map(func(r rune) rune {
		if r < 32 && r != '\n' {
			return -1
		}
		return r
	}, msg)
	if len(msg) > 500 {
		msg = msg[:500]
	}
	var details struct {
		Error map[string]any `json:"error"`
	}
	json.Unmarshal(b, &details)
	return &APIError{r.StatusCode, code, msg, details.Error}
}
func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func (c *Client) JSON(ctx context.Context, method, path string, body, out any, key string) error {
	target, e := c.endpoint(path)
	if e != nil {
		return e
	}
	var data []byte
	if body != nil {
		data, e = json.Marshal(body)
		if e != nil {
			return e
		}
	}
	if method != "GET" && method != "HEAD" && key == "" {
		key = NewKey()
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3; attempt++ {
		req, e := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(data))
		if e != nil {
			return e
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "agent-library-cli")
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		res, e := c.HTTP.Do(req)
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt < 2 {
				if e = wait(ctx, c.RetryDelay*time.Duration(attempt+1)); e != nil {
					return e
				}
				continue
			}
			return errors.New("unable to reach Agent Library; check your connection")
		}
		if (res.StatusCode == 429 || res.StatusCode >= 500) && attempt < 2 {
			delay := c.RetryDelay * time.Duration(attempt+1)
			if v := res.Header.Get("Retry-After"); v != "" {
				if n, e := time.ParseDuration(v + "s"); e == nil && n <= time.Minute {
					delay = n
				}
			}
			res.Body.Close()
			if e = wait(ctx, delay); e != nil {
				return e
			}
			continue
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return c.responseError(res)
		}
		defer res.Body.Close()
		if out == nil || res.StatusCode == 204 {
			io.Copy(io.Discard, res.Body)
			return nil
		}
		return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
	}
	return errors.New("request retry limit reached")
}
func Segment(v string) string { return url.PathEscape(v) }
func (c *Client) Projects(ctx context.Context) ([]Project, error) {
	var r struct {
		Projects []Project `json:"projects"`
	}
	e := c.JSON(ctx, "GET", "/v1/projects", nil, &r, "")
	return r.Projects, e
}
func (c *Client) Files(ctx context.Context, p, folder string, recursive bool) ([]File, error) {
	var files []File
	cursor := ""
	seen := map[string]bool{}
	for {
		q := url.Values{}
		if folder != "*" {
			q.Set("folder", folder)
		}
		if recursive {
			q.Set("recursive", "1")
		}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var r struct {
			Files []File `json:"files"`
			Next  string `json:"next_cursor"`
		}
		if e := c.JSON(ctx, "GET", "/v1/projects/"+Segment(p)+"/files?"+q.Encode(), nil, &r, ""); e != nil {
			return nil, e
		}
		for _, f := range r.Files {
			if !seen[f.ID] {
				files = append(files, f)
				seen[f.ID] = true
			}
		}
		if r.Next == "" {
			return files, nil
		}
		if r.Next == cursor {
			return nil, errors.New("server repeated a pagination cursor")
		}
		cursor = r.Next
	}
}
func (c *Client) Read(ctx context.Context, p, id string, revision int) (FileRead, error) {
	path := "/v1/projects/" + Segment(p) + "/files/" + Segment(id)
	if revision > 0 {
		path += fmt.Sprintf("?revision=%d", revision)
	}
	var r FileRead
	e := c.JSON(ctx, "GET", path, nil, &r, "")
	return r, e
}
func (c *Client) Download(ctx context.Context, p, id string, revision int, out io.Writer) (FileRead, error) {
	r, e := c.Read(ctx, p, id, revision)
	if e != nil {
		return r, e
	}
	target := fmt.Sprintf("%s/v1/projects/%s/files/%s/content?revision=%d", c.Host, Segment(p), Segment(id), r.Revision.Rev)
	req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
	if e != nil {
		return r, e
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	res, e := c.HTTP.Do(req)
	if e != nil {
		return r, errors.New("download interrupted")
	}
	if res.StatusCode != 200 {
		return r, c.responseError(res)
	}
	defer res.Body.Close()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(out, h), io.LimitReader(res.Body, r.Revision.Size+1))
	if e != nil {
		return r, e
	}
	if n != r.Revision.Size || hex.EncodeToString(h.Sum(nil)) != r.Revision.SHA256 {
		return r, errors.New("download integrity check failed; destination was not published")
	}
	return r, nil
}

type UploadInput struct {
	Project, File, Title, Folder, ArtifactID, Note, MIME string
	ExpectedRevision                                     int
}

func Mime(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return "text/markdown"
	case ".html", ".htm":
		return "text/html"
	case ".json":
		return "application/json"
	case ".csv":
		return "text/csv"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	case ".pdf":
		return "application/pdf"
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	}
	return "application/octet-stream"
}
func (c *Client) Upload(ctx context.Context, in UploadInput) (WriteResult, error) {
	var result WriteResult
	f, e := os.Open(in.File)
	if e != nil {
		return result, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return result, e
	}
	if !info.Mode().IsRegular() {
		return result, errors.New("upload source must be a regular file")
	}
	if info.Size() > 90<<20 {
		return result, errors.New("file exceeds the 90 MiB service ceiling")
	}
	snap, e := os.CreateTemp("", "al-upload-*")
	if e != nil {
		return result, e
	}
	defer os.Remove(snap.Name())
	defer snap.Close()
	h := sha256.New()
	size, e := io.Copy(io.MultiWriter(snap, h), io.LimitReader(f, 90<<20+1))
	if e != nil {
		return result, e
	}
	if size > 90<<20 {
		return result, errors.New("file exceeds the 90 MiB service ceiling")
	}
	after, statErr := f.Stat()
	if statErr != nil {
		return result, statErr
	}
	if after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return result, errors.New("upload source changed while being read; save it and retry")
	}
	mime := in.MIME
	if mime == "" {
		mime = Mime(in.File)
	}
	if (mime == "text/markdown" || mime == "text/html" || mime == "text/csv" || mime == "application/json") && size > 10<<20 {
		return result, errors.New("text exceeds the 10 MiB service limit")
	}
	decl := map[string]any{"mime": mime, "size": size, "sha256": hex.EncodeToString(h.Sum(nil)), "change_note": in.Note}
	if in.ArtifactID != "" {
		if in.ExpectedRevision < 0 {
			return result, errors.New("an expected revision is required to replace a file")
		}
		decl["artifact_id"] = in.ArtifactID
		decl["expected_revision"] = in.ExpectedRevision
	} else {
		decl["title"] = in.Title
		if in.Folder != "" {
			decl["folder"] = in.Folder
		}
	}
	var begin struct {
		UploadID string `json:"upload_id"`
		PutURL   string `json:"put_url"`
	}
	base := "/v1/projects/" + Segment(in.Project) + "/uploads"
	if e = c.JSON(ctx, "POST", base, decl, &begin, NewKey()); e != nil {
		return result, e
	}
	target, e := c.endpoint(begin.PutURL)
	if e != nil {
		return result, e
	}
	if begin.UploadID == "" {
		return result, errors.New("server did not return an upload ID")
	}
	for attempt := 0; attempt < 3; attempt++ {
		snap.Seek(0, 0)
		req, e := http.NewRequestWithContext(ctx, "PUT", target, io.NopCloser(snap))
		if e != nil {
			return result, e
		}
		req.ContentLength = size
		req.Header.Set("Content-Type", mime)
		req.Header.Set("Authorization", "Bearer "+c.Token)
		res, e := c.HTTP.Do(req)
		if e == nil && res.StatusCode >= 200 && res.StatusCode < 300 {
			res.Body.Close()
			break
		}
		if e == nil && res.StatusCode < 500 && res.StatusCode != 429 {
			return result, c.responseError(res)
		}
		if e == nil {
			res.Body.Close()
		}
		if attempt == 2 {
			return result, errors.New("upload interrupted; the local file is unchanged")
		}
		if e = wait(ctx, c.RetryDelay*time.Duration(attempt+1)); e != nil {
			return result, e
		}
	}
	e = c.JSON(ctx, "POST", base+"/"+Segment(begin.UploadID)+"/finish", map[string]any{}, &result, NewKey())
	return result, e
}
