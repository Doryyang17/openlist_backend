package handles

import (
	"encoding/hex"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/fs"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

var watchRooms = newRoomRegistry()

type roomRequest struct {
	Media      uint64   `json:"media"`
	Refresh    bool     `json:"refresh"`
	ResumeHost bool     `json:"resume_host"`
	Room       string   `json:"room"`
	Path       string   `json:"path"`
	Password   string   `json:"password"`
	Position   *float64 `json:"position"`
	Duration   float64  `json:"duration"`
	Playing    *bool    `json:"playing"`
	Heartbeat  bool     `json:"heartbeat"`
	Seq        uint64   `json:"seq"`
}

func watchRoomError(c *gin.Context, reason string) {
	code := 400
	switch reason {
	case "forbidden", "not_member":
		code = 403
	case "room_closed":
		code = 410
	case "room_full", "room_limit", "media_changed", "host_recovery_available":
		code = 409
	case "unsupported_file":
		code = 415
	}
	favoriteError(c, code, reason)
}
func validRoomKey(key string) bool {
	if len(key) != 32 {
		return false
	}
	_, err := hex.DecodeString(key)
	return err == nil && key == strings.ToLower(key)
}

func roomArgs(c *gin.Context, create bool) (roomActor, roomRequest, bool) {
	c.Header("Cache-Control", "no-store")
	a := roomActor{favoriteUser(c).ID, c.GetHeader("X-Watch-Session")}
	var req roomRequest
	if !validRoomKey(a.session) {
		watchRoomError(c, "invalid_request")
		return a, req, false
	}
	if c.Request.Method == http.MethodGet {
		req.Room = c.Query("room")
	} else {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16384)
		if err := c.ShouldBindJSON(&req); err != nil {
			watchRoomError(c, "invalid_request")
			return a, req, false
		}
	}
	if !create && !validRoomKey(req.Room) {
		watchRoomError(c, "room_closed")
		return a, req, false
	}
	return a, req, true
}

// File metadata and hidden/password rules are checked using the caller's
// identity on every admission, including refreshes. Never resolve a media URL.
func roomFile(c *gin.Context, target, password string) bool {
	if !favoriteAccess(c, favoriteUser(c), target, password) {
		return false
	}
	obj, ok := favoriteObject(c, target)
	if !ok {
		return false
	}
	if utils.GetObjType(obj.GetName(), obj.IsDir()) != conf.VIDEO {
		watchRoomError(c, "unsupported_file")
		return false
	}
	return true
}

func CreateWatchRoom(c *gin.Context) {
	a, req, ok := roomArgs(c, true)
	if !ok {
		return
	}
	target, err := favoritePath(favoriteUser(c), req.Path)
	if err != nil || req.Position == nil || req.Playing == nil {
		watchRoomError(c, "invalid_request")
		return
	}
	if !roomFile(c, target, req.Password) {
		return
	}
	snap, reason := watchRooms.create(a, target, *req.Position, req.Duration, *req.Playing)
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	snap.Path, _ = favoriteRelative(favoriteUser(c), target)
	common.SuccessResp(c, snap)
}

func JoinWatchRoom(c *gin.Context) {
	a, req, ok := roomArgs(c, false)
	if !ok {
		return
	}
	var target, relative string
	var media uint64
	reason := watchRooms.withRoom(req.Room, func(r *watchRoom, _ time.Time) string {
		target, media = r.target, r.media
		var inRoot bool
		relative, inRoot = favoriteRelative(favoriteUser(c), target)
		if !inRoot || utils.IsWorkspacePath(relative) {
			return "forbidden"
		}
		return ""
	})
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	if !roomFile(c, target, req.Password) {
		return
	}
	var snap roomSnapshot
	reason = watchRooms.withRoom(req.Room, func(r *watchRoom, now time.Time) string {
		if media != r.media {
			return "media_changed"
		}
		if req.ResumeHost && a != r.host {
			if a.user != r.host.user || !r.waiting {
				return "forbidden"
			}
			delete(r.viewers, a)
			r.host = a
		}
		if why := r.join(a, now); why != "" {
			if why == "room_full" && a.user == r.host.user && r.waiting {
				return "host_recovery_available"
			}
			return why
		}
		snap = r.snapshot(a, now)
		snap.Path = relative
		return ""
	})
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	common.SuccessResp(c, snap)
}

func roomMemberOperation(c *gin.Context, action string) {
	a, req, ok := roomArgs(c, false)
	if !ok {
		return
	}
	var snap roomSnapshot
	reason := watchRooms.withRoom(req.Room, func(r *watchRoom, now time.Time) string {
		host := a == r.host
		if action == "leave" {
			if host {
				delete(watchRooms.rooms, req.Room)
			} else {
				delete(r.viewers, a)
			}
			return ""
		}
		if !host {
			if seat, member := r.viewers[a]; !member {
				return "not_member"
			} else if seat.media != r.media {
				return "media_changed"
			}
		}
		if _, inRoot := favoriteRelative(favoriteUser(c), r.target); !inRoot {
			return "forbidden"
		}
		switch action {
		case "state":
			if !host {
				r.viewers[a] = viewerSeat{now, r.media}
			}
		case "update":
			if !host {
				return "forbidden"
			}
			if max(req.Media, 1) != r.media {
				return "media_changed"
			}
			if req.Position == nil || req.Playing == nil {
				return "invalid_request"
			}
			if why := r.update(a, req.Seq, *req.Position, *req.Playing, req.Heartbeat, now); why != "" {
				return why
			}
		}
		snap = r.snapshot(a, now)
		return ""
	})
	if action == "leave" && (reason == "" || reason == "room_closed") {
		common.SuccessResp(c)
		return
	}
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	common.SuccessResp(c, snap)
}

func WatchRoomState(c *gin.Context)  { roomMemberOperation(c, "state") }
func UpdateWatchRoom(c *gin.Context) { roomMemberOperation(c, "update") }
func LeaveWatchRoom(c *gin.Context)  { roomMemberOperation(c, "leave") }

// Validate the new file outside the registry lock. Admission and changes use
// the media generation to reject work completed against a previous selection.
func ChangeWatchRoomMedia(c *gin.Context) {
	a, req, ok := roomArgs(c, false)
	if !ok {
		return
	}
	reason := watchRooms.withRoom(req.Room, func(r *watchRoom, _ time.Time) string {
		if r.host != a {
			return "forbidden"
		}
		if r.media != req.Media {
			return "media_changed"
		}
		return ""
	})
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	user := favoriteUser(c)
	target, err := favoritePath(user, req.Path)
	if err != nil {
		watchRoomError(c, "invalid_request")
		return
	}
	if !roomFile(c, target, req.Password) {
		return
	}
	if req.Refresh {
		dir := path.Dir(target)
		if !favoriteAccess(c, user, dir, req.Password) {
			return
		}
		meta, _ := c.Request.Context().Value(conf.MetaKey).(*model.Meta)
		// Use the same storage-cache refresh permission as the normal file list.
		force := common.CanWrite(user, meta, dir) && (user.CanWriteContent() || common.CanWriteContentBypassUserPerms(meta, dir))
		if _, err := fs.List(c.Request.Context(), dir, &fs.ListArgs{Refresh: force}); err != nil {
			watchRoomError(c, "unavailable")
			return
		}
	}
	var snap roomSnapshot
	reason = watchRooms.withRoom(req.Room, func(r *watchRoom, now time.Time) string {
		if why := r.changeMedia(a, req.Media, target, req.Duration, req.Refresh, now); why != "" {
			return why
		}
		snap = r.snapshot(a, now)
		snap.Path, _ = favoriteRelative(user, target)
		return ""
	})
	if reason != "" {
		watchRoomError(c, reason)
		return
	}
	common.SuccessResp(c, snap)
}
