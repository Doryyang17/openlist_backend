package local

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	log "github.com/sirupsen/logrus"
	"golang.org/x/sync/singleflight"
)

// One connection to the application-private cache per server, not per mount.
// Video decoding is outside both the connection and all SQL transactions.
var videoThumbnails videoThumbStore

type videoThumbStore struct {
	mu         sync.Mutex
	db         *sql.DB
	pauseUntil time.Time // after a cache error, hits remain readable; misses don't keep spinning the disk
	misses     singleflight.Group
}

var (
	errCachePaused = errors.New("private thumbnail cache temporarily unavailable")
	errVideoRetry  = errors.New("video thumbnail unavailable; retry later")
)

func (d *Local) privateThumb(name string) bool {
	return d.Thumbnail && d.PrivateVideoThumbs && utils.GetFileType(name) == conf.VIDEO
}

func (d *Local) thumbVersion(size int64, modified time.Time) string {
	return fmt.Sprintf("png144-v1:%d:%d:%s", size, modified.UnixNano(), d.VideoThumbPos)
}

func videoThumbDBPath() string {
	return filepath.Join(conf.DataDir, "cache", "video-thumbs.sqlite")
}

func (s *videoThumbStore) open() (*sql.DB, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		return s.db, nil
	}
	if time.Now().Before(s.pauseUntil) {
		return nil, errCachePaused
	}
	db, err := openThumbDB(videoThumbDBPath())
	if err != nil {
		s.pauseUntil = time.Now().Add(time.Minute)
		log.WithError(err).Warn("[local] opening private video thumbnail cache")
		return nil, errCachePaused
	}
	s.db = db
	return db, nil
}

func openThumbDB(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Set restrictive permissions at creation; do not require write access to existing hits.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	} // Windows volume
	u := url.URL{Scheme: "file", Path: uriPath}
	db, err := sql.Open(thumbSQLDriver, u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS video_thumbs (
		mount INTEGER NOT NULL, path TEXT NOT NULL, version TEXT NOT NULL,
		png BLOB, retry_at INTEGER NOT NULL, PRIMARY KEY (mount,path)
	) WITHOUT ROWID`)
	if err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func (s *videoThumbStore) pause(err error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !time.Now().Before(s.pauseUntil) {
		log.WithError(err).Warn("[local] private video thumbnail cache; pausing new captures for one minute")
		s.pauseUntil = time.Now().Add(time.Minute)
	}
	return errCachePaused
}

type thumbRecord struct {
	mount         uint
	path, version string
}

func (s *videoThumbStore) read(ctx context.Context, db *sql.DB, k thumbRecord) ([]byte, error) {
	var b []byte
	var retry int64
	err := db.QueryRowContext(ctx, "SELECT png,retry_at FROM video_thumbs WHERE mount=? AND path=? AND version=?", k.mount, k.path, k.version).Scan(&b, &retry)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, s.pause(err)
	}
	if len(b) > 0 {
		return b, nil
	}
	if retry > time.Now().Unix() {
		return nil, errVideoRetry
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if time.Now().Before(s.pauseUntil) {
		return nil, errCachePaused
	}
	return nil, nil
}

// Active captures are fenced off on overwrite. File operations never wait for FFmpeg.
type thumbCapture struct {
	path, flight string
	stale        bool
}

type thumbGenerator func(context.Context, string, string) (*bytes.Buffer, error)

func (s *videoThumbStore) load(ctx context.Context, d *Local, file model.Obj, generate thumbGenerator) (*bytes.Buffer, error) {
	db, err := s.open()
	if err != nil {
		return nil, err
	}
	path := filepath.Clean(file.GetPath())
	k := thumbRecord{d.ID, filepath.ToSlash(path), d.thumbVersion(file.GetSize(), file.ModTime())}
	b, err := s.read(ctx, db, k)
	if err != nil || b != nil {
		return bytes.NewBuffer(b), err
	}
	// Include the version: a changed video must not join a capture for the old one.
	key := fmt.Sprintf("%d/%s/%s", k.mount, k.version, k.path)
	value, err, _ := s.misses.Do(key, func() (any, error) {
		var png []byte
		err := d.thumbTokenBucket.Do(ctx, func() error {
			// Recheck after waiting. Once capture starts, keep a successful frame even if the browser scrolls away.
			if err := ctx.Err(); err != nil {
				return err
			}
			var err error
			png, err = s.capture(context.WithoutCancel(ctx), db, d, file, k, key, generate)
			return err
		})
		return png, err
	})
	if err != nil {
		return nil, err
	}
	return bytes.NewBuffer(value.([]byte)), nil
}

func (s *videoThumbStore) capture(ctx context.Context, db *sql.DB, d *Local, file model.Obj, k thumbRecord, flight string, generate thumbGenerator) ([]byte, error) {
	ticket := &thumbCapture{path: k.path, flight: flight}
	d.thumbMu.Lock()
	if d.activeThumbs == nil {
		d.activeThumbs = make(map[*thumbCapture]struct{})
	}
	d.activeThumbs[ticket] = struct{}{}
	d.thumbMu.Unlock()
	defer func() { d.thumbMu.Lock(); delete(d.activeThumbs, ticket); d.thumbMu.Unlock() }()
	if b, err := s.read(ctx, db, k); err != nil || b != nil {
		return b, err
	}
	path := file.GetPath()
	validate := func() error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if d.thumbVersion(info.Size(), info.ModTime()) != k.version {
			return errors.New("video changed during thumbnail request")
		}
		return nil
	}
	if err := validate(); err != nil {
		return nil, err
	}
	buf, genErr := generate(ctx, path, file.GetName())
	if err := validate(); err != nil {
		return nil, err
	}
	var png []byte
	var retry int64
	if genErr != nil {
		retry = time.Now().Add(5 * time.Minute).Unix()
		log.WithError(genErr).Warn("[local] video thumbnail capture failed; retry in five minutes")
	} else {
		png = buf.Bytes()
	}
	d.thumbMu.Lock()
	defer d.thumbMu.Unlock()
	if ticket.stale {
		return nil, errors.New("video changed during thumbnail request")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO video_thumbs(mount,path,version,png,retry_at) VALUES(?,?,?,?,?)
		ON CONFLICT(mount,path) DO UPDATE SET version=excluded.version,png=excluded.png,retry_at=excluded.retry_at`, k.mount, k.path, k.version, png, retry)
	if err != nil {
		return nil, s.pause(err)
	}
	if genErr != nil {
		return nil, errVideoRetry
	}
	return png, nil
}

// A writer that replaces the bytes but preserves mtime and size still evicts
// the old frame. Coordinate with in-flight generators, not with cached reads.
func (d *Local) forgetVideoThumb(path string, tree bool) {
	if !d.PrivateVideoThumbs || (!tree && utils.GetFileType(filepath.Base(path)) != conf.VIDEO) {
		return
	}
	// Mutating an unvisited mount must not create the cache.
	if _, err := os.Stat(videoThumbDBPath()); errors.Is(err, os.ErrNotExist) {
		return
	}
	path = filepath.ToSlash(filepath.Clean(path))
	d.thumbMu.Lock()
	defer d.thumbMu.Unlock()
	for ticket := range d.activeThumbs {
		if !ticket.stale && (ticket.path == path || (tree && strings.HasPrefix(ticket.path, path+"/"))) {
			ticket.stale = true
			videoThumbnails.misses.Forget(ticket.flight)
		}
	}
	db, err := videoThumbnails.open()
	if err != nil {
		return
	}
	query := "DELETE FROM video_thumbs WHERE mount=? AND path=?"
	args := []any{d.ID, path}
	if tree {
		// BINARY range on the primary key: literal directory boundary, not LIKE wildcards.
		query = "DELETE FROM video_thumbs WHERE mount=? AND (path=? OR (path>=? AND path<?))"
		args = append(args, path+"/", path+"0")
	}
	if _, err := db.Exec(query, args...); err != nil {
		videoThumbnails.pause(err)
	}
}
