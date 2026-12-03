package handles

import (
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"testing"
	"time"
)

func TestReadingSourceVersion(t *testing.T) {
	obj := &model.Object{Name: "book.txt", Size: 200}
	weak, ok := readingVersion(1, obj)
	if ok {
		t.Fatal("missing version evidence")
	}
	obj.Modified = time.Unix(100, 0)
	first, ok := readingVersion(1, obj)
	if !ok || first == weak {
		t.Fatal("mtime")
	}
	repeat, _ := readingVersion(1, obj)
	if repeat != first {
		t.Fatal("unstable")
	}
	mount, _ := readingVersion(2, obj)
	if mount == first {
		t.Fatal("mount")
	}
	obj.Modified = obj.Modified.Add(time.Nanosecond)
	changed, _ := readingVersion(1, obj)
	if changed == first {
		t.Fatal("replacement")
	}
}

func TestReadingBatchValidation(t *testing.T) {
	id := "7592931295298993beb35359968acb24"
	if !validReadingBatch("", 0) || !validReadingBatch(id, 1) {
		t.Fatal("valid batch rejected")
	}
	for _, invalid := range []struct {
		id  string
		seq uint64
	}{{"", 1}, {id, 0}, {id, 1 << 53}, {"broken", 1}, {"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz", 2}} {
		if validReadingBatch(invalid.id, invalid.seq) {
			t.Fatal("invalid batch accepted")
		}
	}
}
