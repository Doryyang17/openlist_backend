package handles

import (
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/pkg/utils"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

var watchRooms = newRoomRegistry()

type roomRequest struct {
	Room      string   `json:"room"`
	Path      string   `json:"path"`
	Password  string   `json:"password"`
	Position  *float64 `json:"position"`
	Duration  float64  `json:"duration"`
	Playing   *bool    `json:"playing"`
	Heartbeat bool     `json:"heartbeat"`
	Seq       uint64   `json:"seq"`
}

func watchRoomError(c *gin.Context, reason string) {
	code := 400
	switch reason {
	case "forbidden", "not_member":
		code = 403
	case "room_closed":
		code = 410
	case "room_full", "room_limit":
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
	reason := watchRooms.withRoom(req.Room, func(r *watchRoom, _ time.Time) string {
		target = r.target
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
		if why := r.join(a, now); why != "" {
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
			if _, member := r.viewers[a]; !member {
				return "not_member"
			}
		}
		if _, inRoot := favoriteRelative(favoriteUser(c), r.target); !inRoot {
			return "forbidden"
		}
		switch action {
		case "state":
			if !host {
				r.viewers[a] = now
			}
		case "update":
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
