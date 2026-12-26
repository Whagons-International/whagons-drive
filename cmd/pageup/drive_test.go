package main

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/Whagons-International/whagons-drive/internal/client"
)

func TestDrivePathsAndJSON(t *testing.T) {
	l := indexLibrary([]client.DriveItem{
		{ID: "d-1", Name: "Media", Kind: "folder"},
		{ID: "f-1", Name: "video", Parent: "d-1", Kind: "file", Size: 15},
		{ID: "f-2", Name: "video", Parent: "d-1", Kind: "file", Size: 30},
		{ID: "f-3", Name: "old", Parent: "d-1", Kind: "file", Trashed: true},
	})
	if _, err := l.resolve("/Media/video", false); err == nil {
		t.Fatal("ambiguous name accepted")
	}
	if i, err := l.resolve("f-1", false); err != nil || i.Path != "/Media/video" {
		t.Fatal(i, err)
	}
	var o driveOptions
	args, err := o.parse([]string{"ls", "/", "--recursive", "--json", "--kind", "file", "--sort", "size", "--desc"})
	if err != nil || len(args) != 2 {
		t.Fatal(args, err)
	}
	f, err := os.CreateTemp(t.TempDir(), "list")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	old := os.Stdout
	os.Stdout = f
	err = l.list(o, "", "")
	os.Stdout = old
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var out []client.DriveItem
	if err = json.NewDecoder(f).Decode(&out); err != nil || len(out) != 2 || out[0].ID != "f-2" || out[1].Visibility != "private" {
		t.Fatal(out, err)
	}
}
