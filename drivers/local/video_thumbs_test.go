package local

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/stream"
)

func cacheFixture(t *testing.T) (*Local, *model.Object) {
	t.Helper()
	dir, types := conf.DataDir, conf.SlicesMap[conf.VideoTypes]
	conf.DataDir = filepath.Join(t.TempDir(), "private # data")
	conf.SlicesMap[conf.VideoTypes] = []string{"mp4"}
	t.Cleanup(func() {
		if videoThumbnails.db != nil {
			videoThumbnails.db.Close()
			videoThumbnails.db = nil
		}
		videoThumbnails.pauseUntil = time.Time{}
		conf.DataDir, conf.SlicesMap[conf.VideoTypes] = dir, types
	})
	d := &Local{Storage: model.Storage{ID: 1}, Addition: Addition{PrivateVideoThumbs: true, Thumbnail: true, VideoThumbPos: "20%"}, thumbTokenBucket: NewStaticTokenBucket(1)}
	d.RootFolderPath = t.TempDir()
	return d, writeFixture(t, filepath.Join(d.RootFolderPath, "100%_ #.mp4"), "aaaa")
}

func writeFixture(t *testing.T, path, content string) *model.Object {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return &model.Object{Name: st.Name(), Path: path, Size: st.Size(), Modified: st.ModTime()}
}

func TestPrivateVideoThumbPersistence(t *testing.T) {
	d, obj := cacheFixture(t)
	var opens atomic.Int32
	start := make(chan struct{})
	probe := func(ctx context.Context, path, name string) (*bytes.Buffer, error) {
		opens.Add(1)
		<-start
		b, err := os.ReadFile(path)
		return bytes.NewBuffer(b), err
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := videoThumbnails.load(t.Context(), d, obj, probe)
			if err != nil || b.String() != "aaaa" {
				t.Errorf("cold load: %v, %v", b, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if opens.Load() != 1 {
		t.Fatalf("simultaneous source reads = %d", opens.Load())
	}
	// A new connection and a saturated generator queue cannot prevent a hot read.
	if err := videoThumbnails.db.Close(); err != nil {
		t.Fatal(err)
	}
	videoThumbnails.db = nil
	<-d.thumbTokenBucket.Take()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	b, err := videoThumbnails.load(ctx, d, obj, probe)
	d.thumbTokenBucket.Put()
	if err != nil || b.String() != "aaaa" || opens.Load() != 1 {
		t.Fatalf("warm after reopen: %v, %v, %d opens", b, err, opens.Load())
	}
	d.VideoThumbPos = "80%"
	if _, err = videoThumbnails.load(t.Context(), d, obj, probe); err != nil {
		t.Fatal(err)
	}
	obj = writeFixture(t, obj.Path, "new-video")
	b, err = videoThumbnails.load(t.Context(), d, obj, probe)
	if err != nil || b.String() != "new-video" || opens.Load() != 3 {
		t.Fatalf("changed input: %v %v %d", b, err, opens.Load())
	}
	var rows int
	if err := videoThumbnails.db.QueryRow("SELECT count(*) FROM video_thumbs").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows %d: %v", rows, err)
	}
	items, err := os.ReadDir(d.RootFolderPath)
	if err != nil || len(items) != 1 || items[0].Name() != obj.Name {
		t.Fatalf("media folder: %v %v", items, err)
	}
	if !d.privateThumb(obj.Name) || d.privateThumb("poster.jpg") {
		t.Fatal("selection")
	}
	d.PrivateVideoThumbs = false
	if d.privateThumb(obj.Name) {
		t.Fatal("new mode must be opt-in")
	}
}

func TestPrivateVideoThumbFailure(t *testing.T) {
	d, obj := cacheFixture(t)
	gen := func(context.Context, string, string) (*bytes.Buffer, error) { return bytes.NewBufferString("png"), nil }
	if _, err := videoThumbnails.load(t.Context(), d, obj, gen); err != nil {
		t.Fatal(err)
	}
	bad := writeFixture(t, filepath.Join(d.RootFolderPath, "bad.mp4"), "broken")
	attempts := 0
	broken := func(context.Context, string, string) (*bytes.Buffer, error) {
		attempts++
		return nil, errors.New("bad input")
	}
	for range 2 {
		if _, err := videoThumbnails.load(t.Context(), d, bad, broken); !errors.Is(err, errVideoRetry) {
			t.Fatal(err)
		}
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d", attempts)
	}
	if _, err := videoThumbnails.db.Exec("PRAGMA query_only=ON"); err != nil {
		t.Fatal(err)
	}
	miss := writeFixture(t, filepath.Join(d.RootFolderPath, "new.mp4"), "new")
	attempts = 0
	for range 2 {
		if _, err := videoThumbnails.load(t.Context(), d, miss, broken); !errors.Is(err, errCachePaused) {
			t.Fatal(err)
		}
	}
	if attempts != 1 {
		t.Fatalf("unwritable cache retried %d times", attempts)
	}
	b, err := videoThumbnails.load(t.Context(), d, obj, broken)
	if err != nil || b.String() != "png" || attempts != 1 {
		t.Fatal("readable hit lost", err)
	}
}

func TestPrivateVideoThumbMutations(t *testing.T) {
	d, obj := cacheFixture(t)
	ctx := t.Context()
	gen := func(ctx context.Context, path, name string) (*bytes.Buffer, error) {
		b, e := os.ReadFile(path)
		return bytes.NewBuffer(b), e
	}
	load := func(obj *model.Object, want string) {
		t.Helper()
		b, e := videoThumbnails.load(ctx, d, obj, gen)
		if e != nil || b.String() != want {
			t.Fatalf("expected %q: %v %v", want, b, e)
		}
	}
	load(obj, "aaaa")
	base := &model.Object{Path: d.RootFolderPath, IsFolder: true}
	input := &stream.FileStream{Ctx: ctx, Obj: obj, Reader: bytes.NewBufferString("bbbb")}
	if err := d.Put(ctx, base, input, func(float64) {}); err != nil {
		t.Fatal(err)
	}
	load(obj, "bbbb") // same size, path and timestamp
	target := filepath.Join(d.RootFolderPath, "dir_%")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	parent := &model.Object{Path: target, Name: "dir_%", IsFolder: true}
	checkAbsent := func(path string) {
		t.Helper()
		var n int
		if err := videoThumbnails.db.QueryRow("SELECT count(*) FROM video_thumbs WHERE path=?", filepath.ToSlash(path)).Scan(&n); err != nil || n != 0 {
			t.Fatalf("old path: %d %v", n, err)
		}
	}
	if err := d.Move(ctx, obj, parent); err != nil {
		t.Fatal(err)
	}
	checkAbsent(obj.Path)
	obj.Path = filepath.Join(target, obj.Name)
	load(obj, "bbbb")
	other := writeFixture(t, filepath.Join(d.RootFolderPath, "dir_AB.mp4"), "keep")
	load(other, "keep")
	if err := d.Rename(ctx, parent, "renamed"); err != nil {
		t.Fatal(err)
	}
	checkAbsent(obj.Path)
	obj.Path = filepath.Join(d.RootFolderPath, "renamed", obj.Name)
	load(obj, "bbbb")
	if err := d.Remove(ctx, obj); err != nil {
		t.Fatal(err)
	}
	checkAbsent(obj.Path)
	var n int
	if err := videoThumbnails.db.QueryRow("SELECT count(*) FROM video_thumbs").Scan(&n); err != nil || n != 1 {
		t.Fatalf("unrelated row not preserved: %d %v", n, err)
	}
}

// Count the real subprocesses. Bypass browser and HTTP caches entirely.
func TestPrivateVideoToolInvocations(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX tool wrappers")
	}
	d, obj := cacheFixture(t)
	bin := t.TempDir()
	tools := []string{"ffmpeg", "ffprobe"}
	for _, name := range tools {
		prog, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s not installed", name)
		}
		env := "QA_REAL_" + strings.ToUpper(name)
		t.Setenv(env, prog)
		script := "#!/bin/sh\nprintf '" + name + "\\n' >> \"$QA_CAPTURE_LOG\"\nexec \"$" + env + "\" \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Getenv("QA_REAL_FFMPEG"), "-hide_banner", "-loglevel", "error", "-y", "-f", "lavfi", "-i", "color=c=blue:s=160x90:d=1", "-c:v", "mpeg4", obj.Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fixture: %s: %v", out, err)
	}
	st, err := os.Stat(obj.Path)
	if err != nil {
		t.Fatal(err)
	}
	obj.Size = st.Size()
	obj.Modified = st.ModTime()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	trace := filepath.Join(bin, "calls")
	t.Setenv("QA_CAPTURE_LOG", trace)
	d.videoThumbPosIsPercentage, d.videoThumbPos = true, 0.2
	want := "ffprobe\nffmpeg\n"
	for attempt := range 3 {
		if attempt == 2 {
			if err := videoThumbnails.db.Close(); err != nil {
				t.Fatal(err)
			}
			videoThumbnails.db = nil
		}
		b, err := videoThumbnails.load(t.Context(), d, obj, d.generateThumb)
		if err != nil {
			t.Fatal(err)
		}
		size, err := png.DecodeConfig(b)
		if err != nil || size.Width != 144 || size.Height != 81 {
			t.Fatalf("invalid thumbnail: %v %v", size, err)
		}
		calls, err := os.ReadFile(trace)
		if err != nil || string(calls) != want {
			t.Fatalf("attempt %d: %q %v", attempt, calls, err)
		}
	}
}

func TestPrivateVideoOverwriteDuringCapture(t *testing.T) {
	d, obj := cacheFixture(t)
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := videoThumbnails.load(t.Context(), d, obj, func(context.Context, string, string) (*bytes.Buffer, error) {
			close(started)
			<-release
			return bytes.NewBufferString("old"), nil
		})
		done <- err
	}()
	<-started
	evicted := make(chan struct{})
	go func() { d.forgetVideoThumb(obj.Path, false); close(evicted) }()
	select {
	case <-evicted:
	case <-time.After(time.Second):
		close(release)
		<-done
		t.Fatal("mutation blocked by capture")
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("in-flight frame repopulated invalidated row")
	}
	b, err := videoThumbnails.load(t.Context(), d, obj, func(context.Context, string, string) (*bytes.Buffer, error) { return bytes.NewBufferString("new"), nil })
	if err != nil || b.String() != "new" {
		t.Fatalf("%v %v", b, err)
	}
}
