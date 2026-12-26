package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/Whagons-International/whagons-drive/internal/client"
)

const driveHelp = `pageup drive COMMAND [--json] — your account's Drive
  ls [FOLDER] [--recursive]           list children (default /)
  search TEXT                        search names, paths, IDs and MIME types
    Both accept --kind file|folder|html|site, --trashed (trash only),
    --sort name|size|updated|path and --desc
  stat ITEM                          metadata and direct grants
  download ITEM LOCAL|-              stream bytes, refuse overwrite
  upload LOCAL [FOLDER] [--name NAME] [--visibility private|unlisted]
  mkdir PATH | mkdir NAME FOLDER      create in an existing parent
  mv ITEM FOLDER [--name NAME]       move, optionally rename atomically
  rename ITEM NAME                   change display name
  trash ITEM | delete ITEM           move to trash (empty folders only)
  restore ITEM                       restore without republishing
  share ITEM | unshare ITEM          enable/disable public link (non-folders)
  grant ITEM EMAIL [viewer|editor]   private email share
  revoke ITEM EMAIL                  remove a direct grant
  star ITEM | unstar ITEM            set favorite
  alias ITEM LABEL                   site address (empty label clears)
Use /paths or full Drive IDs (f-, p-, d-). Use IDs for duplicate names.
Uploads default to private. Email grants and link access are independent.
With download ITEM - --json, bytes go to stdout and JSON to stderr.`

type libraryIndex struct {
	items []client.DriveItem
	ids   map[string]*client.DriveItem
}

func indexLibrary(items []client.DriveItem) libraryIndex {
	l := libraryIndex{items, map[string]*client.DriveItem{}}
	for n := range items {
		i := &items[n]
		l.ids[i.ID] = i
	}
	for n := range items {
		i := &items[n]
		i.Visibility = "private"
		if i.Shared {
			i.Visibility = "unlisted"
		}
		i.Path = "/" + i.Name
		for p, depth := l.ids[i.Parent], 0; p != nil && depth < len(items); p, depth = l.ids[p.Parent], depth+1 {
			i.Path = "/" + p.Name + i.Path
		}
	}
	return l
}
func (l libraryIndex) resolve(ref string, trash bool) (*client.DriveItem, error) {
	if ref == "/" {
		return &client.DriveItem{Kind: "folder", Path: "/"}, nil
	}
	if i := l.ids[ref]; i != nil {
		return i, nil
	}
	target := "/" + strings.Trim(ref, "/")
	var match *client.DriveItem
	for n := range l.items {
		i := &l.items[n]
		if i.Path == target && i.Trashed == trash {
			if match != nil {
				return nil, fmt.Errorf("ambiguous path %q, use a Drive ID", ref)
			}
			match = i
		}
	}
	if match == nil {
		return nil, fmt.Errorf("Drive item %q unavailable", ref)
	}
	return match, nil
}
func (l libraryIndex) folder(ref string) (string, error) {
	i, err := l.resolve(ref, false)
	if err != nil {
		return "", err
	}
	if i.Kind != "folder" || i.Trashed {
		return "", errors.New("expected an active folder")
	}
	return i.ID, nil
}

type driveOptions struct {
	json, recursive, trash, desc  bool
	kind, order, name, visibility string
}

func (o *driveOptions) parse(args []string) ([]string, error) {
	f := flag.NewFlagSet("drive", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	f.BoolVar(&o.json, "json", false, "")
	f.BoolVar(&o.recursive, "recursive", false, "")
	f.BoolVar(&o.trash, "trashed", false, "")
	f.BoolVar(&o.desc, "desc", false, "")
	f.StringVar(&o.kind, "kind", "", "")
	f.StringVar(&o.order, "sort", "name", "")
	f.StringVar(&o.name, "name", "", "")
	f.StringVar(&o.visibility, "visibility", "private", "")
	var flags, pos []string
	for len(args) > 0 {
		a := args[0]
		args = args[1:]
		if a == "--" {
			pos = append(pos, args...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		if slices.Contains([]string{"--kind", "--sort", "--name", "--visibility"}, a) && len(args) > 0 {
			flags = append(flags, args[0])
			args = args[1:]
		}
	}
	if err := f.Parse(flags); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "file", "folder", "html", "site"}, o.kind) || f.NArg() != 0 || !slices.Contains([]string{"name", "size", "updated", "path"}, o.order) || !slices.Contains([]string{"private", "unlisted"}, o.visibility) {
		return nil, errors.New("invalid Drive options")
	}
	return pos, nil
}
func (l libraryIndex) list(o driveOptions, folder, query string) error {
	out := []client.DriveItem{}
	for _, i := range l.items {
		if i.Trashed != o.trash || o.kind != "" && o.kind != i.Kind {
			continue
		}
		if query != "" {
			if !strings.Contains(strings.ToLower(strings.Join([]string{i.Path, i.Original, i.ID, i.Type, i.Alias, i.URL},
				" ")), strings.ToLower(query)) {
				continue
			}
		} else if i.Parent != folder && !(o.trash && folder == "") {
			if !o.recursive {
				continue
			}
			parent := i.Parent
			for parent != folder && l.ids[parent] != nil {
				parent = l.ids[parent].Parent
			}
			if parent != folder {
				continue
			}
		}
		out = append(out, i)
	}
	slices.SortFunc(out, func(a, b client.DriveItem) int {
		v := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		switch o.order {
		case "size":
			v = cmp.Compare(a.Size, b.Size)
		case "updated":
			v = strings.Compare(a.Updated, b.Updated)
		case "path":
			v = strings.Compare(a.Path, b.Path)
		}
		if v == 0 {
			v = strings.Compare(a.ID, b.ID)
		}
		if o.desc {
			return -v
		}
		return v
	})
	if o.json {
		return printJSON(out)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tBYTES\tLINK\tID\tPATH")
	for _, i := range out {
		fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%s\n", i.Kind, i.Size, i.Visibility, i.ID, i.Path)
	}
	return tw.Flush()
}

type driveJSONError struct{ error }

func (command invocation) runDrive(args []string) (err error) {
	if slices.Contains(args, "--json") {
		defer func() {
			if err != nil {
				err = driveJSONError{err}
			}
		}()
	}
	if len(args) == 0 || args[0] == "help" || slices.Contains(args, "--help") {
		fmt.Println(driveHelp)
		return nil
	}
	var o driveOptions
	pos, err := o.parse(args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New(driveHelp)
	}
	op, args := pos[0], pos[1:]
	counts := map[string][2]int{
		"ls":       {0, 1},
		"search":   {1, 1},
		"stat":     {1, 1},
		"download": {2, 2},
		"upload":   {1, 2},
		"mkdir":    {1, 2},
		"mv":       {2, 2},
		"rename":   {2, 2},
		"delete":   {1, 1},
		"trash":    {1, 1},
		"restore":  {1, 1},
		"share":    {1, 1},
		"unshare":  {1, 1},
		"grant":    {2, 3},
		"revoke":   {2, 2},
		"star":     {1, 1},
		"unstar":   {1, 1},
		"alias":    {2, 2},
	}
	bounds, ok := counts[op]
	if !ok || len(args) < bounds[0] || len(args) > bounds[1] {
		return errors.New(driveHelp)
	}
	c, _, err := command.configuredClient("")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), fileTransferTimeout)
	defer cancel()
	lib, err := c.DriveLibrary(ctx)
	if err != nil {
		return err
	}
	l := indexLibrary(lib.Items)
	if op == "search" {
		return l.list(o, "", args[0])
	}
	if op == "ls" {
		ref := "/"
		if len(args) > 0 {
			ref = args[0]
		}
		id, err := l.folder(ref)
		if err != nil {
			return err
		}
		return l.list(o, id, "")
	}
	id := ""
	edit := func(action string, fields map[string]any) error {
		fields["action"] = action
		fields["ids"] = []string{id}
		return c.DrivePost(ctx, "edit", fields, nil)
	}
	switch op {
	case "mkdir":
		dir, name := path.Split(strings.TrimRight(args[0], "/"))
		if len(args) == 2 {
			if dir != "" {
				return errors.New("use a folder name with a separate parent")
			}
			dir = args[1]
		} else if dir == "" {
			dir = "/"
		}
		parent, err := l.folder(dir)
		if err != nil {
			return err
		}
		var ids map[string]string
		if err = c.DrivePost(ctx, "folders", map[string]any{"parent": parent, "paths": []string{name}}, &ids); err != nil {
			return err
		}
		id = ids[name]
	case "upload":
		ref := "/"
		if len(args) > 1 {
			ref = args[1]
		}
		parent, err := l.folder(ref)
		if err != nil {
			return err
		}
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("expected a regular file")
		}
		if o.name == "" {
			o.name = filepath.Base(args[0])
		}
		id, err = c.DriveUpload(ctx, lib, parent, o.name, info.Size(), f)
		if err != nil {
			return err
		}
		if o.visibility == "unlisted" {
			if err = edit("share", map[string]any{"value": true}); err != nil {
				return fmt.Errorf("uploaded %s but link creation failed: %w", id, err)
			}
		}
	default:
		i, err := l.resolve(args[0], op == "restore" || o.trash)
		if err != nil {
			return err
		}
		id = i.ID
		if op == "stat" {
			return printJSON(i)
		}
		if op == "restore" && !i.Trashed {
			return errors.New("item is not in trash")
		}
		if id == "" {
			return errors.New("choose an item below root")
		}
		switch op {
		case "download":
			if i.Kind == "folder" || i.Trashed {
				return errors.New("expected an active file or page")
			}
			if args[1] == "-" {
				if err = c.DriveDownload(ctx, id, os.Stdout); err != nil {
					return err
				}
				if o.json {
					return json.NewEncoder(os.Stderr).Encode(i)
				}
				return nil
			}
			f, err := os.OpenFile(args[1], os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			err = c.DriveDownload(ctx, id, f)
			closeErr := f.Close()
			if err != nil || closeErr != nil {
				os.Remove(args[1])
				return errors.Join(err, closeErr)
			}
			if o.json {
				return printJSON(i)
			}
			fmt.Println(args[1])
			return nil
		case "grant", "revoke":
			role := "viewer"
			if len(args) == 3 {
				role = args[2]
			}
			if role != "viewer" && role != "editor" {
				return errors.New("choose viewer or editor")
			}
			err = c.DrivePost(ctx, op, map[string]string{"item": id, "email": args[1], "role": role}, nil)
		case "mv":
			parent, e := l.folder(args[1])
			if e != nil {
				return e
			}
			err = edit("move", map[string]any{"parent": parent, "name": o.name})
		case "rename":
			err = edit(op, map[string]any{"name": args[1]})
		case "alias":
			err = edit(op, map[string]any{"alias": args[1]})
		case "share", "unshare", "star", "unstar":
			err = edit(strings.TrimPrefix(op, "un"), map[string]any{"value": !strings.HasPrefix(op, "un")})
		case "delete", "trash":
			err = edit("trash", map[string]any{})
		case "restore":
			err = edit(op, map[string]any{})
		}
		if err != nil {
			return err
		}
	}
	updated, err := c.DriveLibrary(ctx)
	if err != nil {
		return fmt.Errorf("operation succeeded for %s but refresh failed: %w", id, err)
	}
	item := indexLibrary(updated.Items).ids[id]
	if item == nil {
		return fmt.Errorf("item %s unavailable after change", id)
	}
	if o.json {
		return printJSON(item)
	}
	if item.URL != "" && (op == "share" || op == "upload") {
		fmt.Println(item.URL)
	} else {
		fmt.Println(item.ID, item.Path)
	}
	return nil
}
