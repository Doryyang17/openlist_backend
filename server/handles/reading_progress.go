package handles

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/OpenListTeam/OpenList/v4/internal/db"
	"github.com/OpenListTeam/OpenList/v4/internal/driver"
	"github.com/OpenListTeam/OpenList/v4/internal/errs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/internal/op"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
	"golang.org/x/text/encoding/htmlindex"
	"gorm.io/gorm"
)

type readingReq struct {
	Path       string  `json:"path"`
	Password   string  `json:"password"`
	Version    string  `json:"source_version"`
	Revision   *uint64 `json:"revision"`
	Offset     *int64  `json:"char_offset"`
	Encoding   string  `json:"encoding"`
	WriteBatch string  `json:"write_batch"`
	WriteSeq   uint64  `json:"write_seq"`
}

func readingVersion(mount uint, obj model.Obj) (string, bool) {
	hash := obj.GetHash()
	fields, _ := json.Marshal([]any{mount, obj.GetID(), obj.GetSize(), obj.ModTime().UTC(), hash.String()})
	return fmt.Sprintf("%x", sha256.Sum256(fields)), obj.ModTime().Unix() > 0 || len(hash.Export()) > 0
}

// A directory listing can outlive a file replacement. Ask the driver for current
// metadata; list-only drivers need a fresh parent listing, never the file body.
func readingFile(c *gin.Context, req readingReq) (string, model.Obj, uint, bool) {
	target, err := favoritePath(favoriteUser(c), req.Path)
	if err != nil || !strings.EqualFold(path.Ext(target), ".txt") {
		favoriteError(c, 400, "invalid_path")
		return "", nil, 0, false
	}
	if !favoriteAccess(c, favoriteUser(c), target, req.Password) {
		return "", nil, 0, false
	}
	st, actual, err := op.GetStorageAndActualPath(target)
	if err != nil {
		favoriteError(c, 404, "not_found")
		return "", nil, 0, false
	}
	ctx := c.Request.Context()
	var obj model.Obj
	if st.Config().CheckStatus && st.GetStorage().Status != op.WORK {
		favoriteError(c, 503, "unavailable")
		return "", nil, 0, false
	}
	if getter, ok := st.(driver.Getter); ok {
		obj, err = getter.Get(ctx, actual)
		if err != nil && !errs.IsNotImplementError(err) && !errs.IsNotSupportError(err) {
			if errs.IsObjectNotFound(err) {
				favoriteError(c, 404, "not_found")
			} else {
				favoriteError(c, 503, "unavailable")
			}
			return "", nil, 0, false
		}
	}
	if obj == nil {
		parent, name := path.Split(actual)
		items, err := op.List(ctx, st, parent, model.ListArgs{Refresh: true})
		if err != nil {
			favoriteError(c, 503, "unavailable")
			return "", nil, 0, false
		}
		for _, item := range items {
			if item.GetName() == name {
				obj = item
				break
			}
		}
	}
	if obj == nil || obj.IsDir() {
		favoriteError(c, 404, "not_found")
		return "", nil, 0, false
	}
	return target, obj, st.GetStorage().ID, true
}

func GetReadingProgress(c *gin.Context) {
	var req readingReq
	if c.ShouldBindJSON(&req) != nil {
		favoriteError(c, 400, "invalid_request")
		return
	}
	target, obj, mount, ok := readingFile(c, req)
	if !ok {
		return
	}
	version, reliable := readingVersion(mount, obj)
	state := gin.H{"source_version": version, "reliable": reliable, "revision": 0, "progress": nil}
	row, err := db.GetReadingProgress(c.Request.Context(), favoriteUser(c).ID, target)
	if err == nil {
		state["revision"] = row.Revision
		if row.SourceVersion == version {
			state["progress"] = gin.H{"encoding": row.Encoding, "char_offset": row.CharOffset}
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		favoriteError(c, 500, "unavailable")
		return
	}
	common.SuccessResp(c, state)
}

// Untagged callers retain strict revision-only CAS.
func validReadingBatch(batch string, seq uint64) bool {
	if batch == "" {
		return seq == 0
	}
	if len(batch) != 32 || seq == 0 || seq >= 1<<53 {
		return false
	}
	_, err := hex.DecodeString(batch)
	return err == nil
}

func SaveReadingProgress(c *gin.Context) {
	var req readingReq
	if c.ShouldBindJSON(&req) != nil || req.Offset == nil || *req.Offset < 0 || *req.Offset >= 1<<53 || req.Revision == nil || *req.Revision >= 1<<53-1 || len(req.Version) != 64 || len(req.Encoding) > 32 || req.Encoding == "" || !validReadingBatch(req.WriteBatch, req.WriteSeq) {
		favoriteError(c, 400, "invalid_request")
		return
	}
	if _, err := htmlindex.Get(req.Encoding); err != nil {
		favoriteError(c, 400, "invalid_encoding")
		return
	}
	target, obj, mount, ok := readingFile(c, req)
	if !ok {
		return
	}
	version, _ := readingVersion(mount, obj)
	if req.Version != version {
		favoriteError(c, 409, "source_changed")
		return
	}
	if obj.GetSize() >= 0 && *req.Offset > obj.GetSize() {
		favoriteError(c, 400, "invalid_offset")
		return
	}
	row := model.ReadingProgress{UserID: favoriteUser(c).ID, Path: target, Encoding: req.Encoding, CharOffset: *req.Offset, SourceVersion: version, WriteBatch: req.WriteBatch, WriteSeq: req.WriteSeq}
	if err := db.SaveReadingProgress(c.Request.Context(), &row, *req.Revision); err != nil {
		if errors.Is(err, db.ErrReadingConflict) {
			favoriteError(c, 409, "conflict")
		} else {
			favoriteError(c, 500, "unavailable")
		}
		return
	}
	common.SuccessResp(c, gin.H{"revision": row.Revision})
}
