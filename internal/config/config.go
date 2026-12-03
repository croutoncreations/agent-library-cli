package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

type Profile struct {
	Remotes        map[string]string `json:"remotes,omitempty"`
	Host           string            `json:"host"`
	Token          string            `json:"token"`
	Email          string            `json:"email,omitempty"`
	DefaultProject string            `json:"default_project,omitempty"`
	Pending        *Pending          `json:"pending,omitempty"`
}
type Pending struct {
	DeviceCode string `json:"device_code"`
	UserCode   string `json:"user_code"`
	URL        string `json:"url"`
	Expires    int64  `json:"expires"`
	Interval   int    `json:"interval"`
}

func (p Profile) String() string { return fmt.Sprintf("%s (%s)", p.Email, p.Host) }

type Store struct {
	Dir string
	err error
}

func Default() Store {
	dir := os.Getenv("AL_CONFIG_DIR")
	if dir == "" {
		d, e := os.UserConfigDir()
		if e != nil {
			return Store{err: errors.New("cannot find the OS configuration directory; set AL_CONFIG_DIR")}
		}
		dir = filepath.Join(d, "agent-library")
	}
	return Store{Dir: dir}
}
func valid(name string) bool { return regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(name) }
func (s Store) read() (map[string]Profile, error) {
	if s.err != nil {
		return nil, s.err
	}
	p := filepath.Join(s.Dir, "profiles.json")
	i, e := os.Lstat(p)
	if os.IsNotExist(e) {
		return map[string]Profile{}, nil
	}
	if e != nil {
		return nil, e
	}
	if !i.Mode().IsRegular() || i.Mode().Perm()&0077 != 0 {
		return nil, errors.New("credential file must be a regular private file (chmod 600)")
	}
	b, e := os.ReadFile(p)
	if e != nil {
		return nil, e
	}
	var all map[string]Profile
	if e = json.Unmarshal(b, &all); e != nil {
		return nil, errors.New("cannot read profiles configuration")
	}
	if all == nil {
		all = map[string]Profile{}
	}
	return all, nil
}
func (s Store) Load(name string) (Profile, error) {
	if !valid(name) {
		return Profile{}, errors.New("invalid profile name")
	}
	all, e := s.read()
	if e != nil {
		return Profile{}, e
	}
	p, ok := all[name]
	if !ok {
		return Profile{}, errors.New("not signed in; run al auth login")
	}
	return p, nil
}
func (s Store) write(all map[string]Profile) error {
	if e := os.MkdirAll(s.Dir, 0700); e != nil {
		return e
	}
	i, e := os.Lstat(s.Dir)
	if e != nil {
		return e
	}
	if !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
		return errors.New("config directory must not be a symlink")
	}
	if e = os.Chmod(s.Dir, 0700); e != nil {
		return e
	}
	b, e := json.MarshalIndent(all, "", "  ")
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(s.Dir, ".profiles-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(append(b, '\n')); e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), filepath.Join(s.Dir, "profiles.json"))
}
func (s Store) Save(name string, p Profile) error {
	if !valid(name) {
		return errors.New("invalid profile name")
	}
	all, e := s.read()
	if e != nil {
		return e
	}
	all[name] = p
	return s.write(all)
}
func (s Store) Delete(name string) error {
	if !valid(name) {
		return errors.New("invalid profile name")
	}
	all, e := s.read()
	if e != nil {
		return e
	}
	delete(all, name)
	return s.write(all)
}
