package handles

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/OpenListTeam/OpenList/v4/internal/conf"
	"github.com/OpenListTeam/OpenList/v4/internal/model"
	"github.com/OpenListTeam/OpenList/v4/server/common"
	"github.com/gin-gonic/gin"
)

func TestWatchRoomTimeline(t *testing.T) {
	s := newRoomRegistry()
	now := time.Unix(1000, 0)
	s.now = func() time.Time { return now }
	host := roomActor{1, strings.Repeat("a", 32)}
	v := roomActor{1, strings.Repeat("b", 32)}
	first, why := s.create(host, "/family/movie.MP4", 180, 700, false)
	if why != "" || !validRoomKey(first.Room) || first.Position != 180 || first.Playing || first.Role != "host" {
		t.Fatal(first, why)
	}
	same, why := s.create(host, "/family/movie.MP4", 0, 700, true)
	if why != "" || same != first {
		t.Fatal("duplicate create", same, why)
	}
	r := s.rooms[first.Room]
	if r.join(v, now) != "" || r.join(v, now) != "" || r.snapshot(v, now).Members != 2 {
		t.Fatal("duplicate admission")
	}
	if got := r.update(v, 1, 200, true, false, now); got != "forbidden" {
		t.Fatal(got)
	}
	if got := r.update(host, 1, 200, true, false, now); got != "" {
		t.Fatal(got)
	}
	now = now.Add(3 * time.Second)
	if r.snapshot(v, now).Position != 203 {
		t.Fatal("clock does not advance")
	}
	r.update(host, 4, 600, false, false, now)
	r.update(host, 3, 208, true, true, now)
	if snap := r.snapshot(v, now); snap.Position != 600 || snap.Playing || snap.Revision != 3 {
		t.Fatal("stale write", snap)
	}
	r.update(host, 5, 600, true, false, now)
	now = now.Add(20 * time.Second)
	s.withRoom(first.Room, func(r *watchRoom, _ time.Time) string {
		snap := r.snapshot(v, now)
		if snap.Position != 615 || !snap.Waiting || snap.Playing {
			t.Fatal("freeze", snap)
		}
		return ""
	})
	r.update(host, 6, 647, true, true, now)
	if snap := r.snapshot(host, now); snap.Playing || snap.Waiting || snap.Position != 615 {
		t.Fatal("stale heartbeat resumed playback", snap)
	}
	r.update(host, 7, 699, true, false, now)
	if snap := r.snapshot(v, now.Add(3*time.Second)); snap.Playing || snap.Position != 700 {
		t.Fatal("end", snap)
	}
	now = now.Add(time.Hour)
	if why := s.withRoom(first.Room, func(r *watchRoom, _ time.Time) string {
		if !r.waiting {
			t.Fatal("absent host should be waiting")
		}
		if r.changeMedia(v, 1, "/new", 50, false, now) != "forbidden" {
			t.Fatal("viewer switched media")
		}
		if r.changeMedia(host, 1, "/new", 50, false, now) != "" || r.media != 2 || r.position != 0 || r.playing {
			t.Fatal("switch timeline")
		}
		if r.changeMedia(host, 1, "/old", 70, false, now) != "media_changed" {
			t.Fatal("stale change")
		}
		r.update(host, 8, 12, true, false, now)
		if r.changeMedia(host, 2, "/new", 50, true, now.Add(time.Second)) != "" || r.position != 13 || !r.playing {
			t.Fatal("refresh lost timeline")
		}
		return ""
	}); why != "" {
		t.Fatal("room should survive host absence", why)
	}
	now = now.Add(roomRetention + time.Second)
	if why := s.withRoom(first.Room, func(*watchRoom, time.Time) string { t.Fatal("room not expired"); return "" }); why != "room_closed" {
		t.Fatal(why)
	}
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1), 702} {
		if _, why := s.create(host, "/movie", bad, 700, true); why != "invalid_request" {
			t.Fatalf("accepted position %v", bad)
		}
	}
}

func TestWatchRoomSeatsAndPruning(t *testing.T) {
	s := newRoomRegistry()
	now := time.Now()
	s.now = func() time.Time { return now }
	a := roomActor{1, "host"}
	snap, _ := s.create(a, "/movie.mp4", 0, 700, false)
	r := s.rooms[snap.Room]
	for i := 0; i < roomCapacity-1; i++ {
		if r.join(roomActor{2, fmt.Sprint(i)}, now) != "" {
			t.Fatal("seat")
		}
	}
	if r.join(roomActor{9, "last"}, now) != "room_full" {
		t.Fatal("seat cap")
	}
	existing := roomActor{2, "0"}
	if why := r.join(existing, now); why != "" || r.snapshot(existing, now).Members != roomCapacity {
		t.Fatalf("refreshing an existing viewer in a full room: %q", why)
	}
	if why := r.join(roomActor{existing.user, "another-tab"}, now); why != "room_full" {
		t.Fatalf("a second tab of the same account needs its own seat: %q", why)
	}
	now = now.Add(roomLease)
	r.hostSeen = now
	r.expire(now)
	if r.join(roomActor{9, "last"}, now) != "" || len(r.viewers) != 1 {
		t.Fatal("viewer lease")
	}
}

func TestWatchRoomHandlers(t *testing.T) {
	// State, update and leave run solely against previously admitted sessions;
	// no database, credentials, or provider calls belong to the polling path.
	host := roomActor{999, strings.Repeat("a", 32)}
	viewer := roomActor{999, strings.Repeat("b", 32)}
	snap, why := watchRooms.create(host, "/family/movie.mp4", 180, 700, false)
	if why != "" {
		t.Fatal(why)
	}
	defer func() { watchRooms.mu.Lock(); defer watchRooms.mu.Unlock(); delete(watchRooms.rooms, snap.Room) }()
	watchRooms.withRoom(snap.Room, func(r *watchRoom, now time.Time) string { return r.join(viewer, now) })
	makeReq := func(action string, actor roomActor, base string, body map[string]any) (int, string, string) {
		t.Helper()
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		method := "POST"
		url := "/"
		if action == "state" {
			method = "GET"
			url = "/?room=" + snap.Room
		}
		if body == nil {
			body = map[string]any{}
		}
		body["room"] = snap.Room
		payload, _ := json.Marshal(body)
		c.Request = httptest.NewRequest(method, url, bytes.NewReader(payload))
		c.Request.Header.Set("X-Watch-Session", actor.session)
		u := &model.User{BasePath: base}
		u.ID = actor.user
		common.GinAppendValues(c, conf.UserKey, u)
		roomMemberOperation(c, action)
		var resp struct {
			Code    int
			Message string
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable state")
		}
		return resp.Code, resp.Message, w.Body.String()
	}
	if c, _, body := makeReq("state", viewer, "/family", nil); c != 200 || strings.Contains(body, "movie.mp4") || strings.Contains(body, host.session) {
		t.Fatal(c, body)
	}
	if c, _, _ := makeReq("state", roomActor{1000, viewer.session}, "/", nil); c != 403 {
		t.Fatal("account binding", c)
	}
	if c, _, _ := makeReq("state", viewer, "/famil", nil); c != 403 {
		t.Fatal("root restriction", c)
	}
	if c, _, _ := makeReq("update", viewer, "/", map[string]any{"seq": 1, "position": 21, "playing": true}); c != 403 {
		t.Fatal("control", c)
	}
	otherTab := roomActor{viewer.user, strings.Repeat("c", 32)}
	if why := watchRooms.withRoom(snap.Room, func(r *watchRoom, now time.Time) string { return r.join(otherTab, now) }); why != "" {
		t.Fatal("admit other tab", why)
	}
	if c, _, _ := makeReq("leave", viewer, "/", nil); c != 200 {
		t.Fatal(c)
	}
	if _, why, _ := makeReq("state", viewer, "/", nil); why != "not_member" {
		t.Fatal(why)
	}
	if c, _, _ := makeReq("state", otherTab, "/", nil); c != 200 {
		t.Fatal("leaving one tab evicted the other tab", c)
	}
	if c, _, _ := makeReq("state", host, "/", nil); c != 200 {
		t.Fatal("viewer closed room")
	}
	if why := watchRooms.withRoom(snap.Room, func(r *watchRoom, now time.Time) string {
		return r.changeMedia(host, 1, "/family/next.mp4", 180, false, now)
	}); why != "" {
		t.Fatal(why)
	}
	if _, why, body := makeReq("state", otherTab, "/", nil); why != "media_changed" || strings.Contains(body, "next.mp4") {
		t.Fatal("old seat learned the new target", body)
	}
	if _, why, _ := makeReq("update", host, "/", map[string]any{"seq": 32, "position": 14, "playing": true, "media": 1}); why != "media_changed" {
		t.Fatal("late old update", why)
	}
	makeReq("leave", host, "/", nil)
	if _, why, _ := makeReq("state", host, "/", nil); why != "room_closed" {
		t.Fatal(why)
	}
}
