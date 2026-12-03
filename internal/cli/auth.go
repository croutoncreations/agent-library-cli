package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/croutoncreations/agent-library-cli/internal/config"
	"github.com/croutoncreations/agent-library-cli/internal/library"
	"github.com/spf13/cobra"
	"io"
	"net/url"
	"strings"
	"time"
)

func (a *app) auth() *cobra.Command {
	root := &cobra.Command{Use: "auth", Short: "Sign in using a browser, another device, or an API key"}
	var email string
	var noBrowser, tokenStdin bool
	login := &cobra.Command{Use: "login", Short: "Connect your account using a matching browser code", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return a.login(cmd.Context(), email, noBrowser, tokenStdin)
	}}
	login.Flags().StringVar(&email, "email", "", "Require this account email")
	login.Flags().BoolVar(&noBrowser, "no-browser", false, "Print the URL and code for sign-in on another device")
	login.Flags().BoolVar(&tokenStdin, "token-stdin", false, "Read an existing API key from stdin")
	root.AddCommand(login, &cobra.Command{Use: "status", Short: "Check the current connection without displaying secrets", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		var r map[string]any
		if e = c.JSON(cmd.Context(), "GET", "/v1/connection-info", nil, &r, ""); e != nil {
			return e
		}
		if a.json {
			return a.print(r)
		}
		fmt.Fprintf(a.o.Out, "Signed in: %s\nProfile: %s\nService: %s\n", p.Email, a.profile, p.Host)
		return nil
	}}, &cobra.Command{Use: "logout", Short: "Remove local credentials (revoke the key in Connections to end remote access)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if e := a.o.Store.Delete(a.profile); e != nil {
			return e
		}
		fmt.Fprintln(a.o.Out, "Local credentials removed. Manage or revoke the connection in Agent Library → Connections → API keys.")
		return nil
	}})
	return root
}
func (a *app) login(ctx context.Context, email string, noBrowser, tokenStdin bool) error {
	host := a.host
	existing, oldErr := a.o.Store.Load(a.profile)
	if host == "" && oldErr == nil {
		host = existing.Host
	}
	if host == "" {
		host = DefaultHost
	}
	c, e := library.New(host, "")
	if e != nil {
		return e
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if tokenStdin {
		data, e := io.ReadAll(io.LimitReader(a.o.In, 4097))
		if e != nil {
			return e
		}
		token := strings.TrimSpace(string(data))
		if len(token) > 4096 || !strings.HasPrefix(token, "alk_") {
			return errors.New("stdin must contain an Agent Library API key")
		}
		c.Token = token
		var info struct {
			Account struct {
				Email string `json:"email"`
			} `json:"account"`
		}
		if e = c.JSON(ctx, "GET", "/v1/me", nil, &info, ""); e != nil {
			var ae *library.APIError
			if !errors.As(e, &ae) || ae.Status != 404 && ae.Code != "identity_not_shared" {
				return e
			}
			if email != "" {
				return errors.New("this server cannot verify account email; update it or omit --email for API-key login")
			}
			if e = c.JSON(ctx, "GET", "/v1/connection-info", nil, nil, ""); e != nil {
				return e
			}
		}
		if email != "" && !strings.EqualFold(email, info.Account.Email) {
			return errors.New("API key account does not match --email")
		}
		p := config.Profile{Host: c.Host, Token: token, Email: info.Account.Email}
		if e = a.o.Store.Save(a.profile, p); e != nil {
			return e
		}
		return a.loginDone(p)
	}
	var p config.Profile
	if oldErr == nil && existing.Pending != nil && existing.Host == c.Host && existing.Pending.Expires > time.Now().Unix() && (email == "" || existing.Email == email) {
		p = existing
	} else {
		if oldErr == nil && existing.Pending == nil {
			return errors.New("profile is already signed in; use another --profile or auth logout first")
		}
		var raw [32]byte
		if _, e = rand.Read(raw[:]); e != nil {
			return e
		}
		token := "alk_" + base64.RawURLEncoding.EncodeToString(raw[:])
		h := sha256.Sum256([]byte(token))
		var d struct {
			DeviceCode string `json:"device_code"`
			UserCode   string `json:"user_code"`
			URL        string `json:"verification_uri_complete"`
			Expires    int    `json:"expires_in"`
			Interval   int    `json:"interval"`
		}
		if e = c.JSON(ctx, "POST", "/v1/auth/device", map[string]any{"token_hash": hex.EncodeToString(h[:]), "email": email}, &d, ""); e != nil {
			return e
		}
		u, e := url.Parse(d.URL)
		if e != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) || u.User != nil || d.DeviceCode == "" || d.UserCode == "" || d.Expires < 1 || d.Expires > 900 {
			return errors.New("server returned an invalid device sign-in")
		}
		if d.Interval < 5 {
			d.Interval = 5
		}
		// Existing installed-app tabs can keep an older shell cached. Ask the
		// service worker for the current page and its matching script/styles.
		q := u.Query()
		q.Set("al_net", "1")
		u.RawQuery = q.Encode()
		d.URL = u.String()
		p = config.Profile{Host: c.Host, Token: token, Email: email, Pending: &config.Pending{DeviceCode: d.DeviceCode, UserCode: d.UserCode, URL: d.URL, Expires: time.Now().Unix() + int64(d.Expires), Interval: d.Interval}}
		if e = a.o.Store.Save(a.profile, p); e != nil {
			return e
		}
	}
	fmt.Fprintf(a.o.Err, "Open this URL on this computer or another device:\n%s\n\nMatch this code: %s\nOnly approve if the browser shows this same code.\n", p.Pending.URL, p.Pending.UserCode)
	if !noBrowser {
		if e = a.o.OpenBrowser(p.Pending.URL); e != nil {
			fmt.Fprintln(a.o.Err, "Could not open a browser. Copy the URL above to continue.")
		}
	}
	ctx, cancel := context.WithDeadline(ctx, time.Unix(p.Pending.Expires, 0))
	defer cancel()
	for {
		if e = a.o.Wait(ctx, time.Duration(p.Pending.Interval)*time.Second); e != nil {
			return errors.New("sign-in interrupted or expired; rerun al auth login to resume")
		}
		var out struct {
			Status  string `json:"status"`
			Account struct {
				Email string `json:"email"`
			} `json:"account"`
		}
		e = c.JSON(ctx, "POST", "/v1/auth/device/poll", map[string]any{"device_code": p.Pending.DeviceCode}, &out, "")
		if e != nil {
			var ae *library.APIError
			if errors.As(e, &ae) {
				switch ae.Code {
				case "authorization_pending":
					continue
				case "slow_down":
					p.Pending.Interval += 5
					if n, ok := ae.Details["interval"].(float64); ok && int(n) > p.Pending.Interval {
						p.Pending.Interval = int(n)
					}
					if e = a.o.Store.Save(a.profile, p); e != nil {
						return e
					}
					continue
				case "expired_token", "access_denied":
					a.o.Store.Delete(a.profile)
					return errors.New(ae.Message)
				}
			}
			return e
		}
		if out.Status != "approved" {
			return errors.New("unexpected sign-in response")
		}
		if p.Email != "" && !strings.EqualFold(p.Email, out.Account.Email) {
			return errors.New("approved account does not match the requested email")
		}
		p.Email = out.Account.Email
		p.Pending = nil
		if e = a.o.Store.Save(a.profile, p); e != nil {
			return e
		}
		return a.loginDone(p)
	}
}
func (a *app) loginDone(p config.Profile) error {
	if a.json {
		return a.print(map[string]any{"profile": a.profile, "host": p.Host, "email": p.Email, "status": "authenticated"})
	}
	if p.Email == "" {
		fmt.Fprintf(a.o.Out, "Connected with API key · profile %s\n", a.profile)
	} else {
		fmt.Fprintf(a.o.Out, "Signed in as %s · profile %s\n", p.Email, a.profile)
	}
	return nil
}
