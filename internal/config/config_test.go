package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfilesPersistPrivatelyAndNeverExposeSecretsInStatus(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: filepath.Join(dir, "al")}
	p := Profile{Host: "https://api.example.com", Token: "alk_secret", Email: "person@example.test"}
	if e := s.Save("work", p); e != nil {
		t.Fatal(e)
	}
	got, e := s.Load("work")
	if e != nil || got.Token != p.Token {
		t.Fatal(got, e)
	}
	for _, f := range []string{s.Dir, filepath.Join(s.Dir, "profiles.json")} {
		i, _ := os.Stat(f)
		if i.Mode().Perm()&0077 != 0 {
			t.Errorf("unsafe permissions %v", i.Mode())
		}
	}
	if strings.Contains(got.String(), p.Token) {
		t.Fatal("status leaks secret")
	}
	if e := s.Delete("work"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Load("work"); e == nil {
		t.Fatal("logout failed")
	}
}
func TestRejectSymlinkAndBadProfileNames(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	os.WriteFile(target, []byte("do not change"), 0600)
	os.Symlink(target, filepath.Join(dir, "profiles.json"))
	s := Store{Dir: dir}
	if e := s.Save("work", Profile{}); e == nil {
		t.Fatal("followed symlink")
	}
	if e := s.Save("../escape", Profile{}); e == nil {
		t.Fatal("bad name")
	}
}
func TestMissingHomeDoesNotFallBackToWorkingDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("AL_CONFIG_DIR", "")
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	s := Default()
	if e := s.Save("work", Profile{Token: "secret"}); e == nil {
		t.Fatal("must not place credentials in the working directory")
	}
}
