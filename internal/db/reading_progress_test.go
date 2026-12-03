package db

import (
	"context"
	"errors"
	"testing"

	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"gorm.io/gorm"
)

func TestReadingProgressAccountCASAndLifecycle(t *testing.T) {
	d := favoriteConcurrencyDB(t, "WAL")
	ctx := context.Background()
	a, b := model.User{Username: "reader-a"}, model.User{Username: "reader-b"}
	for _, user := range []*model.User{&a, &b} {
		if err := d.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	book := func(owner uint, n int64) *model.ReadingProgress {
		return &model.ReadingProgress{UserID: owner, Path: "/中文 📕/one.txt", SourceVersion: "v1", Encoding: "gb18030", CharOffset: n}
	}
	put := func(owner uint, n int64, rev uint64) error { return SaveReadingProgress(ctx, book(owner, n), rev) }
	if err := put(a.ID, 400, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := GetReadingProgress(ctx, b.ID, book(a.ID, 0).Path); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("foreign row")
	}
	if err := put(b.ID, 55, 0); err != nil {
		t.Fatal(err)
	}
	if err := put(a.ID, 30, 1); err != nil {
		t.Fatal(err)
	}
	for _, stale := range []uint64{0, 1} {
		if err := put(a.ID, 500, stale); !errors.Is(err, ErrReadingConflict) {
			t.Fatalf("stale write: %v", err)
		}
	}
	get := func(owner uint) *model.ReadingProgress {
		v, err := GetReadingProgress(ctx, owner, book(owner, 0).Path)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := get(a.ID); v.CharOffset != 30 || v.Revision != 2 || v.UpdatedAt.IsZero() {
		t.Fatal("rewind not retained")
	}
	if err := DeleteUserById(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := GetReadingProgress(ctx, a.ID, book(a.ID, 0).Path); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatal("orphan")
	}
	if err := put(a.ID, 0, 0); err == nil {
		t.Fatal("deleted owner resurrected")
	}
	if get(b.ID).CharOffset != 55 {
		t.Fatal("other owner changed")
	}
}

func TestReadingProgressFinalWriteOrdering(t *testing.T) {
	d := favoriteConcurrencyDB(t, "WAL")
	ctx := context.Background()
	u := model.User{Username: "ordered-reader"}
	if err := d.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	for _, finalFirst := range []bool{false, true} {
		path := "/last.txt"
		if finalFirst {
			path = "/first.txt"
		}
		put := func(batch string, seq, rev uint64, n int64, version string) error {
			return SaveReadingProgress(ctx, &model.ReadingProgress{UserID: u.ID, Path: path, SourceVersion: version, Encoding: "utf-8", CharOffset: n, WriteBatch: batch, WriteSeq: seq}, rev)
		}
		accepted := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		stale := func(err error) {
			t.Helper()
			if !errors.Is(err, ErrReadingConflict) {
				t.Fatalf("expected conflict, got %v", err)
			}
		}
		if !finalFirst {
			accepted(put("a", 1, 0, 100, "v"))
		}
		accepted(put("a", 2, 0, 20, "v")) // Latest was a deliberate rewind.
		stale(put("a", 1, 0, 100, "v"))
		stale(put("a", 2, 0, 20, "v"))
		got, err := GetReadingProgress(ctx, u.ID, path)
		accepted(err)
		if got.CharOffset != 20 {
			t.Fatal("older save overwrote exit")
		}
		stale(put("a", 3, 0, 72, "different-source"))
		stale(put("b", 3, 0, 34, "v"))
		accepted(put("", 0, got.Revision, 99, "v")) // legacy writer also breaks the batch
		stale(put("a", 3, 0, 34, "v"))
	}
}
