package db

import (
	"context"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
)

func TestFolderSortIsolationAndReset(t *testing.T) {
	d := favoriteConcurrencyDB(t, "WAL")
	ctx := context.Background()
	a, b := model.User{Username: "sort-a"}, model.User{Username: "sort-b"}
	for _, u := range []*model.User{&a, &b} {
		if err := d.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	set := func(id uint, p, by string, rev bool) {
		t.Helper()
		if err := SetFolderSort(ctx, id, p, by, rev, "", 0); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id uint, p, by string, rev bool) {
		t.Helper()
		v, e := GetFolderSort(ctx, id, p)
		if e != nil || (by == "" && v != nil) || (by != "" && (v == nil || v.OrderBy != by || v.Reverse != rev)) {
			t.Fatalf("read %s: %+v %v", p, v, e)
		}
	}
	set(a.ID, "/", "modified", true)
	set(a.ID, "/", "modified", false)
	set(a.ID, "/sub", "size", true)
	set(b.ID, "/", "name", false)
	check(a.ID, "/", "modified", false)
	set(a.ID, "/", "", false)
	check(a.ID, "/", "", false)
	check(a.ID, "/sub", "size", true)
	check(b.ID, "/", "name", false)
	ordered := func(writer string, seq uint64, by string, rev bool) {
		t.Helper()
		if err := SetFolderSort(ctx, a.ID, "/", by, rev, writer, seq); err != nil {
			t.Fatal(err)
		}
	}
	ordered("one", 2, "modified", false)
	ordered("one", 1, "modified", true)
	check(a.ID, "/", "modified", false)
	ordered("one", 4, "", false)
	ordered("one", 3, "size", true)
	check(a.ID, "/", "", false)
	ordered("two", 1, "name", false)
	ordered("one", 4, "", false)
	check(a.ID, "/", "name", false)
	if err := DeleteUserById(a.ID); err != nil {
		t.Fatal(err)
	}
	check(a.ID, "/sub", "", false)
	check(b.ID, "/", "name", false)
	if SetFolderSort(ctx, a.ID, "/", "modified", true, "", 0) == nil {
		t.Fatal("deleted owner wrote a preference")
	}
}
