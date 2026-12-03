package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/croutoncreations/agent-library-cli/internal/config"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func run(t *testing.T, s config.Store, input string, args ...string) (string, string, error) {
	t.Helper()
	var out, errout bytes.Buffer
	c := New(Options{Store: s, In: strings.NewReader(input), Out: &out, Err: &errout, OpenBrowser: func(string) error { return nil }, Wait: func(context.Context, time.Duration) error { return nil }})
	c.SetArgs(args)
	e := c.ExecuteContext(context.Background())
	return out.String(), errout.String(), e
}
func TestDeviceLoginConfirmsIdentityAndPersistsOnlyAfterApproval(t *testing.T) {
	var polls int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/auth/device":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			if b["email"] != "person@example.test" || len(b["token_hash"].(string)) != 64 {
				t.Error("missing identity or token binding")
			}
			io.WriteString(w, `{"device_code":"dvc_private","user_code":"ABCD-2345","verification_uri":"https://app.example.test/#/cli","verification_uri_complete":"https://app.example.test/#/cli/ABCD-2345","expires_in":600,"interval":5}`)
		case "/v1/auth/device/poll":
			polls++
			if polls == 1 {
				w.WriteHeader(400)
				io.WriteString(w, `{"error":{"code":"slow_down","interval":10}}`)
				return
			}
			io.WriteString(w, `{"status":"approved","account":{"email":"person@example.test"},"credential":{"id":"key_one"}}`)
		default:
			io.WriteString(w, `{"projects":[]}`)
		}
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	out, errout, e := run(t, store, "", "--host", s.URL, "auth", "login", "--no-browser", "--email", "person@example.test")
	if e != nil {
		t.Fatal(e)
	}
	p, e := store.Load("default")
	if e != nil || p.Pending != nil || p.Email != "person@example.test" || !strings.HasPrefix(p.Token, "alk_") {
		t.Fatal(p.String(), e)
	}
	if strings.Contains(out+errout, p.Token) || strings.Contains(out+errout, "dvc_private") {
		t.Fatal("login leaked private credential")
	}
	if !strings.Contains(errout, "ABCD-2345") {
		t.Fatal("no matching code shown")
	}
}
func TestWrongIdentityIsNotSavedAsAuthenticated(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/poll") {
			io.WriteString(w, `{"status":"approved","account":{"email":"other@example.test"}}`)
		} else {
			io.WriteString(w, `{"device_code":"private","user_code":"ABCD-2345","verification_uri_complete":"https://app.example.test/#/cli/ABCD-2345","expires_in":600,"interval":5}`)
		}
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	_, _, e := run(t, store, "", "--host", s.URL, "auth", "login", "--no-browser", "--email", "person@example.test")
	if e == nil {
		t.Fatal("accepted wrong account")
	}
	if p, e := store.Load("default"); e == nil && p.Pending == nil {
		t.Fatal("authenticated profile saved")
	}
}
func TestListResolvesRemoteAndPrintsCleanJSON(t *testing.T) {
	var project string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects" {
			io.WriteString(w, `{"projects":[{"id":"prj_one","title":"Notes","path":"team/notes"}]}`)
			return
		}
		project = r.URL.Path
		if r.URL.Query().Get("folder") != "Reports" {
			t.Errorf("wrong folder %s", r.URL.RawQuery)
		}
		io.WriteString(w, `{"files":[{"id":"art_one","title":"Plan","kind":"markdown","revision":2}],"next_cursor":null}`)
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	store.Save("default", config.Profile{Host: s.URL, Token: "secret", Remotes: map[string]string{"work": "team/notes"}})
	out, _, e := run(t, store, "", "--json", "ls", "work:Reports/")
	if e != nil || !json.Valid([]byte(out)) || !strings.Contains(project, "prj_one") {
		t.Fatal(out, e, project)
	}
}
func TestAmbiguousPathsAndExplicitReplacementGuard(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects" {
			io.WriteString(w, `{"projects":[{"id":"p","title":"Notes"}]}`)
			return
		}
		if r.Method != "GET" {
			t.Error("must not mutate ambiguous/existing target")
		}
		io.WriteString(w, `{"files":[{"id":"art_a","title":"Plan","kind":"markdown"},{"id":"art_b","title":"Plan","kind":"markdown"}],"next_cursor":null}`)
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	store.Save("default", config.Profile{Host: s.URL, Token: "secret"})
	_, _, e := run(t, store, "", "cat", "Plan.md")
	if e == nil || !strings.Contains(e.Error(), "ambiguous") {
		t.Fatal(e)
	}
	file := filepath.Join(t.TempDir(), "Plan.md")
	os.WriteFile(file, []byte("x"), 0600)
	_, _, e = run(t, store, "", "put", file, "Plan.md")
	if e == nil {
		t.Fatal("overwrote ambiguous target")
	}
}
func TestGetNeverClobbersAnExistingFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "keep.txt")
	os.WriteFile(f, []byte("keep"), 0600)
	s := config.Store{Dir: t.TempDir()}
	_, _, e := run(t, s, "", "get", "art_example", f)
	if e == nil {
		t.Fatal("expected refusal")
	}
	b, _ := os.ReadFile(f)
	if string(b) != "keep" {
		t.Fatal("existing file changed")
	}
}
func TestReplacementRequiresExplicitBaseRevision(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects" {
			io.WriteString(w, `{"projects":[{"id":"p","title":"Notes"}]}`)
			return
		}
		if r.Method != "GET" {
			t.Error("replacement without revision must not send writes")
		}
		io.WriteString(w, `{"files":[{"id":"art_a","title":"Plan","kind":"markdown","revision":2}],"next_cursor":null}`)
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	store.Save("default", config.Profile{Host: s.URL, Token: "secret"})
	file := filepath.Join(t.TempDir(), "p.md")
	os.WriteFile(file, []byte("draft"), 0600)
	_, _, e := run(t, store, "", "put", file, "Plan.md")
	if e == nil || !strings.Contains(e.Error(), "expected-revision") {
		t.Fatal(e)
	}
}
func TestHistoryCursorCanBeFollowed(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/projects" {
			io.WriteString(w, `{"projects":[{"id":"p","title":"Notes"}]}`)
			return
		}
		if r.URL.Query().Get("cursor") != "next123" {
			t.Error("cursor not forwarded")
		}
		io.WriteString(w, `{"revisions":[],"next_cursor":null}`)
	}))
	defer s.Close()
	store := config.Store{Dir: t.TempDir()}
	store.Save("default", config.Profile{Host: s.URL, Token: "secret"})
	_, _, e := run(t, store, "", "--cursor", "next123", "history", "art_one")
	if e != nil {
		t.Fatal(e)
	}
}
