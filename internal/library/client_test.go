package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func digest(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func TestHostsAndRedirects(t *testing.T) {
	for _, h := range []string{"http://example.com", "https://user:pass@example.com", "https://example.com/evil", "https://example.com?token=secret"} {
		if _, e := New(h, "secret"); e == nil {
			t.Errorf("accepted %s", h)
		}
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "https://example.com/", 302) }))
	defer s.Close()
	c, _ := New(s.URL, "secret")
	if e := c.JSON(context.Background(), "GET", "/v1/projects", nil, nil, ""); e == nil {
		t.Fatal("followed redirect")
	}
}
func TestWriteRetryKeepsKeyAndNeverLeaksCredential(t *testing.T) {
	var keys []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if r.Header.Get("Authorization") != "Bearer alk_secret" {
			t.Error("auth missing")
		}
		if len(keys) == 1 {
			w.WriteHeader(503)
			io.WriteString(w, `{"error":{"code":"busy","message":"retry"}}`)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	defer s.Close()
	c, _ := New(s.URL, "alk_secret")
	c.RetryDelay = 0
	var out map[string]any
	if e := c.JSON(context.Background(), "POST", "/v1/projects/p/files", map[string]any{"body": "hello"}, &out, ""); e != nil {
		t.Fatal(e)
	}
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("bad retry keys %v", keys)
	}
	s.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"error":{"code":"forbidden","message":"alk_secret must not appear"}}`)
	})
	if e := c.JSON(context.Background(), "GET", "/v1/projects", nil, nil, ""); e == nil || strings.Contains(e.Error(), "alk_secret") {
		t.Fatalf("secret leak %v", e)
	}
}
func TestDownloadPinsRevisionAndChecksIntegrity(t *testing.T) {
	body := []byte("# hello\r\n")
	expected := digest(body)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/content") {
			if r.URL.Query().Get("revision") != "4" {
				t.Error("unpinned download")
			}
			w.Write(body)
			return
		}
		json.NewEncoder(w).Encode(FileRead{File: File{ID: "art_one", Title: "hello", Kind: "markdown"}, Revision: Revision{Rev: 4, Size: int64(len(body)), SHA256: expected}})
	}))
	defer s.Close()
	c, _ := New(s.URL, "token")
	var out strings.Builder
	if _, e := c.Download(context.Background(), "prj_one", "art_one", 0, &out); e != nil {
		t.Fatal(e)
	}
	if out.String() != string(body) {
		t.Fatal("bytes changed")
	}
	body = []byte("corrupted")
	out.Reset()
	if _, e := c.Download(context.Background(), "prj_one", "art_one", 4, &out); e == nil {
		t.Fatal("expected hash failure")
	}
}
func TestUploadStreamsBytesAndSurfacesPendingReview(t *testing.T) {
	body := []byte("binary\x00data")
	var stages []string
	var expectedKey string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stages = append(stages, r.Method+" "+r.URL.Path)
		switch {
		case strings.HasSuffix(r.URL.Path, "/uploads"):
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["sha256"] != digest(body) || b["mime"] != "application/octet-stream" || b["expected_revision"] != float64(3) {
				t.Errorf("bad declaration %v", b)
			}
			expectedKey = r.Header.Get("Idempotency-Key")
			io.WriteString(w, `{"upload_id":"upl_one","put_url":"/v1/projects/p/uploads/upl_one/content"}`)
		case r.Method == "PUT":
			b, _ := io.ReadAll(r.Body)
			if string(b) != string(body) {
				t.Error("upload changed bytes")
			}
			io.WriteString(w, `{"ok":true}`)
		default:
			if r.Header.Get("Idempotency-Key") == expectedKey {
				t.Error("finish reused begin key")
			}
			io.WriteString(w, `{"status":"pending_review","artifact_id":"art_one","proposal_id":"prp_one"}`)
		}
	}))
	defer s.Close()
	c, _ := New(s.URL, "token")
	file := filepath.Join(t.TempDir(), "x.bin")
	os.WriteFile(file, body, 0600)
	r, e := c.Upload(context.Background(), UploadInput{Project: "p", File: file, ArtifactID: "art_one", ExpectedRevision: 3, Note: "test"})
	if e != nil {
		t.Fatal(e)
	}
	if r.Status != "pending_review" || len(stages) != 3 {
		t.Fatalf("%+v %v", r, stages)
	}
}
func TestUploadRefusesExternalTransferURL(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"upload_id":"u","put_url":"https://attacker.invalid/steal"}`)
	}))
	defer s.Close()
	c, _ := New(s.URL, "token")
	f := filepath.Join(t.TempDir(), "a.md")
	os.WriteFile(f, []byte("x"), 0600)
	_, e := c.Upload(context.Background(), UploadInput{Project: "p", File: f, Title: "test", Note: "test"})
	if e == nil {
		t.Fatal("accepted external PUT URL")
	}
}
func TestUploadCanReviseOwnPendingNewDocumentAtRevisionZero(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/uploads") {
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["expected_revision"] != float64(0) {
				t.Error("pending new document must use revision zero")
			}
			io.WriteString(w, `{"upload_id":"u","put_url":"/v1/projects/p/uploads/u/content"}`)
		} else if r.Method == "PUT" {
			io.Copy(io.Discard, r.Body)
			io.WriteString(w, `{}`)
		} else {
			io.WriteString(w, `{"status":"pending_review","artifact_id":"art_pending","proposal_id":"prp_new"}`)
		}
	}))
	defer s.Close()
	c, _ := New(s.URL, "token")
	f := filepath.Join(t.TempDir(), "draft.md")
	os.WriteFile(f, []byte("draft"), 0600)
	_, e := c.Upload(context.Background(), UploadInput{Project: "p", File: f, ArtifactID: "art_pending", ExpectedRevision: 0, Note: "revise pending draft"})
	if e != nil {
		t.Fatal(e)
	}
}
