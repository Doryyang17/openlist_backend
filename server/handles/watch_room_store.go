package handles

import (
	"crypto/rand"
	"encoding/hex"
	"math"
	"sync"
	"time"
)

const (
	roomCapacity  = 6
	hostGrace     = 15 * time.Second
	roomLease     = time.Minute // viewer seat
	roomRetention = 24 * time.Hour
)

// The invite identifies a room; control belongs to the authenticated browser
// session that created it. Two devices logged into one account can watch together.
type roomActor struct {
	user    uint
	session string
}
type roomSnapshot struct {
	Media     uint64  `json:"media"`
	CanResume bool    `json:"can_resume,omitempty"`
	Room      string  `json:"room"`
	Role      string  `json:"role"`
	Position  float64 `json:"position"`
	Playing   bool    `json:"playing"`
	Waiting   bool    `json:"waiting"`
	Revision  uint64  `json:"revision"`
	Seq       uint64  `json:"seq"`
	Members   int     `json:"members"`
	Path      string  `json:"path,omitempty"`
}

type watchRoom struct {
	id, target         string
	host               roomActor
	viewers            map[roomActor]viewerSeat
	media              uint64
	hostSeen, anchor   time.Time
	position, duration float64
	playing, waiting   bool
	seq, revision      uint64
}

type viewerSeat struct {
	seen  time.Time
	media uint64
}

func (r *watchRoom) at(t time.Time) float64 {
	if !r.playing {
		return r.position
	}
	return min(r.duration, r.position+max(0, t.Sub(r.anchor).Seconds()))
}

func (r *watchRoom) expire(now time.Time) bool {
	if now.Sub(r.hostSeen) >= roomRetention {
		return true
	}
	if !r.waiting && now.Sub(r.hostSeen) >= hostGrace {
		r.position = r.at(r.hostSeen.Add(hostGrace))
		r.playing, r.waiting = false, true
		r.revision++
	}
	for a, seen := range r.viewers {
		if now.Sub(seen.seen) >= roomLease {
			delete(r.viewers, a)
		}
	}
	return false
}

func (r *watchRoom) snapshot(a roomActor, now time.Time) roomSnapshot {
	role := "viewer"
	if a == r.host {
		role = "host"
	}
	pos := r.at(now)
	return roomSnapshot{Media: r.media, CanResume: a != r.host && a.user == r.host.user && r.waiting, Room: r.id, Role: role, Position: pos, Playing: r.playing && pos < r.duration, Waiting: r.waiting, Revision: r.revision, Seq: r.seq, Members: 1 + len(r.viewers)}
}

type roomRegistry struct {
	mu    sync.Mutex
	rooms map[string]*watchRoom
	now   func() time.Time
}

func newRoomRegistry() *roomRegistry {
	return &roomRegistry{rooms: make(map[string]*watchRoom), now: time.Now}
}
func finiteSeconds(v float64) bool { return v >= 0 && !math.IsInf(v, 0) && !math.IsNaN(v) }
func (s *roomRegistry) create(a roomActor, target string, position, duration float64, playing bool) (roomSnapshot, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !finiteSeconds(position) || !finiteSeconds(duration) || duration <= 0 || position > duration+0.25 {
		return roomSnapshot{}, "invalid_request"
	}
	owned := 0
	for id, r := range s.rooms {
		if r.expire(now) {
			delete(s.rooms, id)
			continue
		}
		if r.host.user == a.user {
			owned++
		}
		if r.host == a {
			if r.target != target {
				return roomSnapshot{}, "room_limit"
			}
			return r.snapshot(a, now), ""
		}
	}
	if owned >= 6 || len(s.rooms) >= 256 {
		return roomSnapshot{}, "room_limit"
	}
	var b [16]byte
	rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	r := &watchRoom{id: id, target: target, host: a, viewers: make(map[roomActor]viewerSeat), hostSeen: now, anchor: now, position: min(position, duration), duration: duration, playing: playing, revision: 1, media: 1}
	s.rooms[id] = r
	return r.snapshot(a, now), ""
}

// All callbacks execute under one short in-memory lock. No FS or database call
// belongs here. An expired ID is never reused.
func (s *roomRegistry) withRoom(id string, fn func(*watchRoom, time.Time) string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.rooms[id]
	now := s.now()
	if r == nil || r.expire(now) {
		delete(s.rooms, id)
		return "room_closed"
	}
	return fn(r, now)
}

func (r *watchRoom) join(a roomActor, now time.Time) string {
	if a == r.host {
		if r.waiting {
			r.waiting = false
			r.revision++
		}
		r.hostSeen = now
	} else {
		if _, ok := r.viewers[a]; !ok && 1+len(r.viewers) >= roomCapacity {
			return "room_full"
		}
		r.viewers[a] = viewerSeat{now, r.media}
	}
	return ""
}

func (r *watchRoom) update(a roomActor, seq uint64, pos float64, playing, heartbeat bool, now time.Time) string {
	if a != r.host {
		return "forbidden"
	}
	if seq == 0 || seq >= 1<<53 || !finiteSeconds(pos) || pos > r.duration+0.25 {
		return "invalid_request"
	}
	if seq <= r.seq {
		return ""
	}
	r.seq, r.hostSeen = seq, now
	if r.waiting && heartbeat {
		// A suspended tab's first heartbeat isn't an instruction to seek to
		// its stale local playhead. Return the frozen anchor to its controller.
		r.waiting = false
		r.revision++
		return ""
	}
	if !heartbeat || r.playing != playing || r.waiting {
		r.revision++
	}
	r.position, r.anchor, r.playing, r.waiting = min(pos, r.duration), now, playing, false
	return ""
}

func (r *watchRoom) changeMedia(a roomActor, expected uint64, target string, duration float64, refresh bool, now time.Time) string {
	if a != r.host {
		return "forbidden"
	}
	if expected != r.media || (refresh && target != r.target) {
		return "media_changed"
	}
	if !finiteSeconds(duration) || duration <= 0 {
		return "invalid_request"
	}
	if refresh {
		r.position = min(duration, r.at(now))
	} else {
		r.position, r.playing = 0, false
	}
	r.target, r.duration, r.anchor, r.hostSeen, r.waiting = target, duration, now, now, false
	r.media++
	r.revision++
	return ""
}
