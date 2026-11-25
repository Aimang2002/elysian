package groupfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
)

func TestPutListDelete(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "groups.d"))
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.PutGroup(ctx, core.Group{Metadata: core.GroupMeta{Name: "bot", Title: "机器人"}, Spec: core.GroupSpec{Order: 10}})
	if err != nil || g.Kind != core.KindGroup || g.APIVersion != core.APIVersion {
		t.Fatalf("put %+v %v", g, err)
	}
	if _, err := s.PutGroup(ctx, core.Group{Metadata: core.GroupMeta{Name: "Bad Name"}}); !core.IsCode(err, core.CodeValidationFailed) {
		t.Fatalf("invalid name accepted: %v", err)
	}
	// A hand-written file with a typo is reported, not loaded.
	_ = os.WriteFile(filepath.Join(s.Dir(), "web.yaml"), []byte("apiVersion: ops/v1\nkind: Group\nmetadata: {name: web}\nspec: {ordr: 1}\n"), 0o600)
	// A file whose name does not match is reported too.
	_ = os.WriteFile(filepath.Join(s.Dir(), "ai.yaml"), []byte("apiVersion: ops/v1\nkind: Group\nmetadata: {name: other}\n"), 0o600)
	list, problems, err := s.ListGroups(ctx)
	if err != nil || len(list) != 1 || list[0].Metadata.Title != "机器人" || list[0].Spec.Order != 10 {
		t.Fatalf("list %+v %v", list, err)
	}
	if len(problems) != 2 {
		t.Fatalf("problems %+v", problems)
	}
	if err := s.DeleteGroup(ctx, "bot"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGroup(ctx, "bot"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if err := s.DeleteGroup(ctx, "../units.d/x"); !core.IsCode(err, core.CodeNotFound) {
		t.Fatalf("path escape: %v", err)
	}
	fi, _ := os.Stat(s.Dir())
	if fi.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode %v", fi.Mode())
	}
}
