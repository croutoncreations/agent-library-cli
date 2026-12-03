package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/croutoncreations/agent-library-cli/internal/config"
	"github.com/croutoncreations/agent-library-cli/internal/library"
	"github.com/spf13/cobra"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"text/tabwriter"
	"time"
)

const DefaultHost = "https://mcp.agentlibrary.croutonhq.com"

var Version = "dev"

type Options struct {
	Store       config.Store
	In          io.Reader
	Out, Err    io.Writer
	OpenBrowser func(string) error
	Wait        func(context.Context, time.Duration) error
}
type app struct {
	o                              Options
	profile, host, project, cursor string
	json                           bool
	root                           *cobra.Command
}

func openBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	return cmd.Run()
}
func delay(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
func New(o Options) *cobra.Command {
	if o.Store.Dir == "" {
		o.Store = config.Default()
	}
	if o.In == nil {
		o.In = os.Stdin
	}
	if o.Out == nil {
		o.Out = os.Stdout
	}
	if o.Err == nil {
		o.Err = os.Stderr
	}
	if o.OpenBrowser == nil {
		o.OpenBrowser = openBrowser
	}
	if o.Wait == nil {
		o.Wait = delay
	}
	a := &app{o: o}
	root := &cobra.Command{Use: "al", Short: "Simple remote file management for Agent Library", Version: Version, SilenceUsage: true, SilenceErrors: true}
	a.root = root
	root.SetIn(o.In)
	root.SetOut(o.Out)
	root.SetErr(o.Err)
	root.PersistentFlags().StringVar(&a.profile, "profile", "default", "Account profile")
	root.PersistentFlags().StringVar(&a.host, "host", "", "Service origin (login only; defaults to Agent Library)")
	root.PersistentFlags().StringVarP(&a.project, "project", "p", "", "Project ID, workspace/project address, title, or configured remote")
	root.PersistentFlags().StringVar(&a.cursor, "cursor", "", "Pagination cursor for history, search, or review list")
	root.PersistentFlags().BoolVar(&a.json, "json", false, "Write machine-readable JSON")
	root.AddCommand(a.auth(), a.projects(), a.ls(), a.folders(), a.cat(), a.get(), a.put(), a.mkdir(), a.search(), a.history(), a.diff(), a.restore(), a.metadata("mv"), a.metadata("trash"), a.metadata("untrash"), a.review(), a.remote())
	root.AddCommand(&cobra.Command{Use: "completion [bash|zsh|fish|powershell]", Short: "Generate shell completion", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		switch args[0] {
		case "bash":
			return root.GenBashCompletion(o.Out)
		case "zsh":
			return root.GenZshCompletion(o.Out)
		case "fish":
			return root.GenFishCompletion(o.Out, true)
		case "powershell":
			return root.GenPowerShellCompletion(o.Out)
		}
		return errors.New("choose bash, zsh, fish or powershell")
	}})
	return root
}
func (a *app) client() (*library.Client, config.Profile, error) {
	p, e := a.o.Store.Load(a.profile)
	if e != nil {
		return nil, p, e
	}
	if p.Pending != nil {
		return nil, p, errors.New("sign-in is pending; run al auth login to resume")
	}
	if a.host != "" && strings.TrimRight(a.host, "/") != p.Host {
		return nil, p, errors.New("credentials are bound to their service host; create a separate profile with al auth login")
	}
	c, e := library.New(p.Host, p.Token)
	return c, p, e
}
func (a *app) print(v any) error {
	enc := json.NewEncoder(a.o.Out)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
func (a *app) result(r library.WriteResult) error {
	if a.json {
		return a.print(r)
	}
	if r.Status == "pending_review" {
		fmt.Fprintf(a.o.Out, "Pending review: %s (proposal %s)\n", r.ArtifactID, r.ProposalID)
	} else {
		fmt.Fprintf(a.o.Out, "Saved %s", r.ArtifactID)
		if r.Revision > 0 {
			fmt.Fprintf(a.o.Out, " · revision %d", r.Revision)
		}
		fmt.Fprintln(a.o.Out)
	}
	if r.WebURL != "" {
		fmt.Fprintln(a.o.Out, r.WebURL)
	}
	return nil
}
func (a *app) resolveProject(ctx context.Context, c *library.Client, p config.Profile, ref string) (library.Project, string, error) {
	requested := a.project
	if left, right, ok := strings.Cut(ref, ":"); ok {
		requested = left
		ref = right
	}
	if requested == "" {
		requested = p.DefaultProject
	}
	if v, ok := p.Remotes[requested]; ok {
		requested = v
	}
	all, e := c.Projects(ctx)
	if e != nil {
		return library.Project{}, ref, e
	}
	if requested == "" && len(all) == 1 {
		return all[0], ref, nil
	}
	var matches []library.Project
	for _, q := range all {
		if q.ID == requested || q.Path == requested || q.Title == requested || strings.TrimPrefix(q.Path, path.Dir(q.Path)+"/") == requested {
			matches = append(matches, q)
		}
	}
	if len(matches) != 1 {
		if len(matches) > 1 {
			return library.Project{}, ref, errors.New("ambiguous project; use its workspace/project address or ID")
		}
		return library.Project{}, ref, errors.New("select a project using --project or remote:path; run al projects")
	}
	return matches[0], ref, nil
}
func filename(f library.File) string {
	ext := map[string]string{"markdown": ".md", "html": ".html", "json": ".json", "csv": ".csv"}[f.Kind]
	if ext != "" && !strings.HasSuffix(strings.ToLower(f.Title), ext) {
		return f.Title + ext
	}
	return f.Title
}
func (a *app) resolveFile(ctx context.Context, c *library.Client, p config.Profile, ref string) (library.Project, library.File, error) {
	pr, ref, e := a.resolveProject(ctx, c, p, ref)
	if e != nil {
		return pr, library.File{}, e
	}
	if strings.HasPrefix(ref, "art_") && !strings.Contains(ref, "/") {
		return pr, library.File{ID: ref}, nil
	}
	ref = strings.TrimPrefix(ref, "/")
	if ref == "" || strings.Contains(ref, "\\") || strings.Contains(ref, "../") {
		return pr, library.File{}, errors.New("provide an artifact ID or file path")
	}
	folder := path.Dir(ref)
	if folder == "." {
		folder = ""
	}
	files, e := c.Files(ctx, pr.ID, folder, false)
	if e != nil {
		return pr, library.File{}, e
	}
	name := path.Base(ref)
	var candidates []library.File
	for _, f := range files {
		if f.Title == name || filename(f) == name {
			candidates = append(candidates, f)
		}
	}
	if len(candidates) == 0 {
		return pr, library.File{}, &library.APIError{Status: 404, Code: "file_not_found", Message: "file path not found; use al ls"}
	}
	if len(candidates) > 1 {
		ids := []string{}
		for _, f := range candidates {
			ids = append(ids, f.ID)
		}
		return pr, library.File{}, fmt.Errorf("ambiguous file path; use an artifact ID: %s", strings.Join(ids, ", "))
	}
	return pr, candidates[0], nil
}
func (a *app) projects() *cobra.Command {
	return &cobra.Command{Use: "projects", Short: "List projects this connection can access", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		c, _, e := a.client()
		if e != nil {
			return e
		}
		p, e := c.Projects(cmd.Context())
		if e != nil {
			return e
		}
		if a.json {
			return a.print(p)
		}
		w := tabwriter.NewWriter(a.o.Out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "PROJECT\tID\tACCESS")
		for _, q := range p {
			name := q.Path
			if name == "" {
				name = q.Title
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", name, q.ID, q.Access)
		}
		return w.Flush()
	}}
}
func (a *app) ls() *cobra.Command {
	var recursive bool
	cmd := &cobra.Command{Use: "ls [remote:folder/]", Short: "List files (use folders to list the directory tree)", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		ref := ""
		if len(args) > 0 {
			ref = args[0]
		}
		pr, folder, e := a.resolveProject(cmd.Context(), c, p, ref)
		if e != nil {
			return e
		}
		files, e := c.Files(cmd.Context(), pr.ID, strings.Trim(folder, "/"), recursive)
		if e != nil {
			return e
		}
		if a.json {
			return a.print(files)
		}
		w := tabwriter.NewWriter(a.o.Out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tREV\tKIND")
		for _, f := range files {
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", path.Join(f.Folder, filename(f)), f.ID, f.Revision, f.Kind)
		}
		return w.Flush()
	}}
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Include subfolders")
	return cmd
}
func (a *app) folders() *cobra.Command {
	return &cobra.Command{Use: "folders [remote:]", Short: "List the folder tree", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		ref := ""
		if len(args) > 0 {
			ref = args[0]
		}
		pr, _, e := a.resolveProject(cmd.Context(), c, p, ref)
		if e != nil {
			return e
		}
		var r any
		if e = c.JSON(cmd.Context(), "GET", "/v1/projects/"+library.Segment(pr.ID)+"/folders", nil, &r, ""); e != nil {
			return e
		}
		return a.print(r)
	}}
}
func (a *app) cat() *cobra.Command {
	var rev int
	cmd := &cobra.Command{Use: "cat <remote:path|artifact-id>", Short: "Write verified file bytes to stdout", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, f, e := a.resolveFile(cmd.Context(), c, p, args[0])
		if e != nil {
			return e
		}
		temp, e := os.CreateTemp("", "al-cat-*")
		if e != nil {
			return e
		}
		defer os.Remove(temp.Name())
		defer temp.Close()
		if _, e = c.Download(cmd.Context(), pr.ID, f.ID, rev, temp); e != nil {
			return e
		}
		temp.Seek(0, 0)
		_, e = io.Copy(a.o.Out, temp)
		return e
	}}
	cmd.Flags().IntVar(&rev, "revision", 0, "Read a pinned historical revision")
	return cmd
}
func (a *app) get() *cobra.Command {
	var rev int
	var force bool
	cmd := &cobra.Command{Use: "get <remote:path|artifact-id> <local-file>", Short: "Download verified bytes without overwriting existing files", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		dest := args[1]
		if _, e := os.Lstat(dest); e == nil && !force {
			return errors.New("destination exists; use --force to replace it")
		}
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, f, e := a.resolveFile(cmd.Context(), c, p, args[0])
		if e != nil {
			return e
		}
		tmp, e := os.CreateTemp(filepath.Dir(dest), ".al-download-*")
		if e != nil {
			return e
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		r, e := c.Download(cmd.Context(), pr.ID, f.ID, rev, tmp)
		if e != nil {
			return e
		}
		if e = tmp.Sync(); e != nil {
			return e
		}
		if e = tmp.Close(); e != nil {
			return e
		}
		if force {
			e = os.Rename(tmp.Name(), dest)
		} else {
			e = os.Link(tmp.Name(), dest)
		}
		if e != nil {
			return e
		}
		if a.json {
			return a.print(map[string]any{"path": dest, "artifact_id": f.ID, "revision": r.Revision.Rev, "sha256": r.Revision.SHA256})
		}
		fmt.Fprintf(a.o.Out, "Downloaded %s · revision %d\n", dest, r.Revision.Rev)
		return nil
	}}
	cmd.Flags().IntVar(&rev, "revision", 0, "Read a pinned historical revision")
	cmd.Flags().BoolVar(&force, "force", false, "Replace an existing local file")
	return cmd
}
func (a *app) put() *cobra.Command {
	var expected int
	var note, mime string
	var requirePublished bool
	cmd := &cobra.Command{Use: "put <local-file> <remote:path|artifact-id>", Short: "Upload a file; replacements require --expected-revision", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, ref, e := a.resolveProject(cmd.Context(), c, p, args[1])
		if e != nil {
			return e
		}
		in := library.UploadInput{Project: pr.ID, File: args[0], Note: note, MIME: mime, ExpectedRevision: expected}
		_, f, e := a.resolveFile(cmd.Context(), c, p, args[1])
		if e == nil {
			if !cmd.Flags().Changed("expected-revision") || expected < 0 {
				return errors.New("target exists; use --expected-revision with the revision you read")
			}
			in.ArtifactID = f.ID
		} else {
			var ae *library.APIError
			if !errors.As(e, &ae) || ae.Code != "file_not_found" {
				return e
			}
			if cmd.Flags().Changed("expected-revision") {
				return errors.New("target not found; refusing to create a replacement")
			}
			if strings.HasPrefix(ref, "art_") {
				return e
			}
			in.Folder = path.Dir(ref)
			if in.Folder == "." {
				in.Folder = ""
			}
			in.Title = path.Base(ref)
			if in.Title == "." || in.Title == "/" || in.Title == "" {
				return errors.New("provide a destination filename")
			}
		}
		r, e := c.Upload(cmd.Context(), in)
		if e != nil {
			return e
		}
		if e = a.result(r); e != nil {
			return e
		}
		if requirePublished && r.Status == "pending_review" {
			return &ExitError{Code: 3, Err: errors.New("upload is awaiting review")}
		}
		return nil
	}}
	cmd.Flags().IntVar(&expected, "expected-revision", 0, "Revision previously read (required to replace)")
	cmd.Flags().StringVar(&note, "note", "Uploaded with Agent Library CLI", "Change note")
	cmd.Flags().StringVar(&mime, "mime", "", "Override detected MIME type")
	cmd.Flags().BoolVar(&requirePublished, "require-published", false, "Exit 3 if the upload awaits review")
	return cmd
}
func (a *app) mkdir() *cobra.Command {
	return &cobra.Command{Use: "mkdir <remote:folder>", Short: "Create a folder and missing parents", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, folder, e := a.resolveProject(cmd.Context(), c, p, args[0])
		if e != nil {
			return e
		}
		var out any
		if e = c.JSON(cmd.Context(), "POST", "/v1/projects/"+library.Segment(pr.ID)+"/folders", map[string]any{"path": folder}, &out, ""); e != nil {
			return e
		}
		return a.print(out)
	}}
}
func (a *app) search() *cobra.Command {
	return &cobra.Command{Use: "search <words...>", Short: "Search document content and titles", Args: cobra.MinimumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		q := url.Values{"query": {strings.Join(args, " ")}, "limit": {"50"}}
		if a.project != "" {
			pr, _, e := a.resolveProject(cmd.Context(), c, p, "")
			if e != nil {
				return e
			}
			q.Set("project_ids", pr.ID)
		}
		var out any
		if e = c.JSON(cmd.Context(), "GET", "/v1/search?"+q.Encode(), nil, &out, ""); e != nil {
			return e
		}
		return a.print(out)
	}}
}
func (a *app) history() *cobra.Command {
	return &cobra.Command{Use: "history <remote:path|artifact-id>", Short: "List immutable versions with provenance", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error { return a.fileQuery(cmd, args[0], "/revisions", nil) }}
}
func (a *app) diff() *cobra.Command {
	var from, to int
	cmd := &cobra.Command{Use: "diff <remote:path|artifact-id>", Short: "Compare revisions", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		q := url.Values{}
		if from > 0 {
			q.Set("from", fmt.Sprint(from))
		}
		if to > 0 {
			q.Set("to", fmt.Sprint(to))
		}
		return a.fileQuery(cmd, args[0], "/diff", q)
	}}
	cmd.Flags().IntVar(&from, "from", 0, "Base revision")
	cmd.Flags().IntVar(&to, "to", 0, "Target revision")
	return cmd
}
func (a *app) fileQuery(cmd *cobra.Command, ref, suffix string, q url.Values) error {
	c, p, e := a.client()
	if e != nil {
		return e
	}
	pr, f, e := a.resolveFile(cmd.Context(), c, p, ref)
	if e != nil {
		return e
	}
	target := "/v1/projects/" + library.Segment(pr.ID) + "/files/" + library.Segment(f.ID) + suffix
	if a.cursor != "" {
		if q == nil {
			q = url.Values{}
		}
		q.Set("cursor", a.cursor)
	}
	if len(q) > 0 {
		target += "?" + q.Encode()
	}
	var out any
	if e = c.JSON(cmd.Context(), "GET", target, nil, &out, ""); e != nil {
		return e
	}
	return a.print(out)
}
func (a *app) restore() *cobra.Command {
	var from, expected int
	var note string
	cmd := &cobra.Command{Use: "restore <remote:path|artifact-id>", Short: "Restore an old revision as a new version", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if from < 1 || expected < 1 {
			return errors.New("--from and --expected-revision are required")
		}
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, f, e := a.resolveFile(cmd.Context(), c, p, args[0])
		if e != nil {
			return e
		}
		var r library.WriteResult
		e = c.JSON(cmd.Context(), "POST", fmt.Sprintf("/v1/projects/%s/files/%s/revisions/%d/restore", library.Segment(pr.ID), library.Segment(f.ID), from), map[string]any{"expected_revision": expected, "change_note": note}, &r, "")
		if e != nil {
			return e
		}
		return a.result(r)
	}}
	cmd.Flags().IntVar(&from, "from", 0, "Revision to restore")
	cmd.Flags().IntVar(&expected, "expected-revision", 0, "Current revision previously read")
	cmd.Flags().StringVar(&note, "note", "Restored with Agent Library CLI", "Change note")
	return cmd
}
func (a *app) metadata(kind string) *cobra.Command {
	var expected int
	var note string
	use := kind + " <remote:path|artifact-id>"
	n := 1
	if kind == "mv" {
		use += " <destination-path>"
		n = 2
	}
	cmd := &cobra.Command{Use: use, Short: map[string]string{"mv": "Rename or move a file within its project", "trash": "Move a file to trash", "untrash": "Restore a trashed file by artifact ID"}[kind], Args: cobra.ExactArgs(n), RunE: func(cmd *cobra.Command, args []string) error {
		if expected < 1 {
			return errors.New("--expected-meta-version is required; al ls --json shows metadata versions")
		}
		c, p, e := a.client()
		if e != nil {
			return e
		}
		pr, f, e := a.resolveFile(cmd.Context(), c, p, args[0])
		if e != nil {
			return e
		}
		body := map[string]any{"expected_meta_version": expected, "change_note": note}
		if kind == "mv" {
			dest := args[1]
			if strings.Contains(dest, ":") {
				return errors.New("move destinations are within the selected project")
			}
			body["title"] = path.Base(dest)
			folder := path.Dir(dest)
			if folder == "." {
				folder = ""
			}
			body["folder"] = folder
		} else {
			body["trashed"] = kind == "trash"
		}
		var r library.WriteResult
		e = c.JSON(cmd.Context(), "PATCH", "/v1/projects/"+library.Segment(pr.ID)+"/files/"+library.Segment(f.ID), body, &r, "")
		if e != nil {
			return e
		}
		return a.result(r)
	}}
	cmd.Flags().IntVar(&expected, "expected-meta-version", 0, "Metadata version previously read")
	cmd.Flags().StringVar(&note, "note", "Updated details with Agent Library CLI", "Change note")
	return cmd
}
func (a *app) review() *cobra.Command {
	root := &cobra.Command{Use: "review", Short: "Inspect and review proposals (requires separate review permission)"}
	var status string
	list := &cobra.Command{Use: "list [remote:]", Short: "List proposals in a project", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, p, e := a.client()
		if e != nil {
			return e
		}
		ref := ""
		if len(args) > 0 {
			ref = args[0]
		}
		pr, _, e := a.resolveProject(cmd.Context(), c, p, ref)
		if e != nil {
			return e
		}
		var out any
		if e = c.JSON(cmd.Context(), "GET", "/v1/projects/"+library.Segment(pr.ID)+"/proposals?status="+url.QueryEscape(status)+"&cursor="+url.QueryEscape(a.cursor), nil, &out, ""); e != nil {
			return e
		}
		return a.print(out)
	}}
	list.Flags().StringVar(&status, "status", "pending", "pending, approved, rejected, superseded, withdrawn, or all")
	root.AddCommand(list)
	for _, action := range []string{"show", "approve", "reject", "withdraw", "approve-with-edits"} {
		var note, file string
		var expected int
		cmd := &cobra.Command{Use: action + " <proposal-id>", Short: strings.ReplaceAll(action, "-", " ") + " a proposal", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			c, p, e := a.client()
			if e != nil {
				return e
			}
			pr, _, e := a.resolveProject(cmd.Context(), c, p, "")
			if e != nil {
				return e
			}
			target := "/v1/projects/" + library.Segment(pr.ID) + "/proposals/" + library.Segment(args[0])
			method := "GET"
			var body any
			if action != "show" {
				method = "POST"
				if action == "withdraw" {
					target += "/withdraw"
					body = map[string]any{}
				} else {
					target += "/review"
					b := map[string]any{"decision": action, "note": note}
					if action == "approve-with-edits" {
						if file == "" || expected < 1 {
							return errors.New("--file and --expected-revision are required")
						}
						data, e := os.ReadFile(file)
						if e != nil {
							return e
						}
						b["decision"] = "approve"
						b["body"] = string(data)
						b["expected_revision"] = expected
					}
					body = b
				}
			}
			var out any
			if e = c.JSON(cmd.Context(), method, target, body, &out, ""); e != nil {
				return e
			}
			return a.print(out)
		}}
		cmd.Flags().StringVar(&note, "note", "", "Review note")
		if action == "approve-with-edits" {
			cmd.Flags().StringVar(&file, "file", "", "Reconciled text file")
			cmd.Flags().IntVar(&expected, "expected-revision", 0, "Current published revision")
		}
		root.AddCommand(cmd)
	}
	return root
}
func (a *app) remote() *cobra.Command {
	root := &cobra.Command{Use: "remote", Short: "Manage short project aliases"}
	var project string
	add := &cobra.Command{Use: "add <name>", Short: "Save a remote alias for this profile", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if strings.ContainsAny(args[0], ":/\\ ") || args[0] == "" || project == "" {
			return errors.New("provide a simple name and --project workspace/project")
		}
		c, p, e := a.client()
		if e != nil {
			return e
		}
		a.project = project
		pr, _, e := a.resolveProject(cmd.Context(), c, p, "")
		if e != nil {
			return e
		}
		if p.Remotes == nil {
			p.Remotes = map[string]string{}
		}
		p.Remotes[args[0]] = pr.ID
		if e = a.o.Store.Save(a.profile, p); e != nil {
			return e
		}
		fmt.Fprintf(a.o.Out, "Remote %s → %s\n", args[0], pr.Title)
		return nil
	}}
	add.Flags().StringVar(&project, "project", "", "Project ID or workspace/project address")
	root.AddCommand(add, &cobra.Command{Use: "list", Short: "List configured aliases", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		p, e := a.o.Store.Load(a.profile)
		if e != nil {
			return e
		}
		if a.json {
			return a.print(p.Remotes)
		}
		names := []string{}
		for n := range p.Remotes {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			fmt.Fprintf(a.o.Out, "%s\t%s\n", n, p.Remotes[n])
		}
		return nil
	}})
	return root
}

type ExitError struct {
	Code int
	Err  error
}

func (e *ExitError) Error() string { return e.Err.Error() }
