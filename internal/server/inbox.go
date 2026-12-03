package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"homestack/internal/notify"
)

// The notification centre: what Homestack and the server's own scripts
// reported, whether or not it went to Discord or ntfy, and the result of
// each action started here, with its output to read again after the
// output panel has closed. Newest first, kept in the data folder
// (notifications.json), so a restart or another browser sees the same list.

// InboxItem is one notification.
type InboxItem struct {
	ID        string       `json:"id"`
	Time      time.Time    `json:"time"`
	Event     string       `json:"event,omitempty"`
	Level     notify.Level `json:"level"`
	Title     string       `json:"title"`
	Body      string       `json:"body,omitempty"`
	Link      string       `json:"link,omitempty"`      // the page it's about
	Output    []string     `json:"output,omitempty"`    // an action's output (only when asked for one item)
	HasOutput bool         `json:"hasOutput,omitempty"` // there's output to ask for
	Via       string       `json:"via,omitempty"`       // where it was sent: discord, ntfy or both
	SendError string       `json:"sendError,omitempty"` // why it wasn't, when it was meant to be
	Read      bool         `json:"read"`
}

const (
	inboxKeep       = 300 // notifications kept
	inboxOutputKeep = 40  // of which the newest keep their output
	inboxOutputMax  = 300 // lines of output each
)

type inbox struct {
	mu    sync.Mutex
	path  string // "" keeps it in memory (tests)
	items []InboxItem
	seq   uint64
	subs  map[chan struct{}]struct{}
}

func newInbox(dir string) *inbox {
	b := &inbox{subs: map[chan struct{}]struct{}{}}
	if dir == "" {
		return b
	}
	b.path = filepath.Join(dir, "notifications.json")
	data, err := os.ReadFile(b.path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("notifications: couldn't read %s: %v", b.path, err)
		}
		return b
	}
	if err := json.Unmarshal(data, &b.items); err != nil {
		log.Printf("notifications: %s isn't readable, starting afresh: %v", b.path, err)
		b.items = nil
	}
	return b
}

// add puts a notification at the top and returns its ID.
func (b *inbox) add(it InboxItem) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	if it.Time.IsZero() {
		it.Time = time.Now()
	}
	it.ID = strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.FormatUint(b.seq, 36)
	if len(it.Output) > inboxOutputMax {
		it.Output = append([]string{"…"}, it.Output[len(it.Output)-inboxOutputMax:]...)
	}
	it.HasOutput = len(it.Output) > 0
	b.items = append([]InboxItem{it}, b.items...)
	if len(b.items) > inboxKeep {
		b.items = b.items[:inboxKeep]
	}
	withOutput := 0
	for i := range b.items {
		if len(b.items[i].Output) > 0 {
			if withOutput++; withOutput > inboxOutputKeep {
				b.items[i].Output, b.items[i].HasOutput = nil, false
			}
		}
	}
	b.changedLocked()
	return it.ID
}

// sent records where a notification went, once it has been sent.
func (b *inbox) sent(id, via, errText string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.items {
		if b.items[i].ID == id {
			b.items[i].Via, b.items[i].SendError = via, errText
			b.changedLocked()
			return
		}
	}
}

// list returns the notifications without their output, and how many are unread.
func (b *inbox) list() ([]InboxItem, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]InboxItem, len(b.items))
	unread := 0
	for i, it := range b.items {
		it.Output = nil
		out[i] = it
		if !it.Read {
			unread++
		}
	}
	return out, unread
}

func (b *inbox) unread() int {
	_, n := b.list()
	return n
}

func (b *inbox) get(id string) (InboxItem, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.items {
		if it.ID == id {
			return it, true
		}
	}
	return InboxItem{}, false
}

// mark sets read (or unread) on the given notifications, or on all.
func (b *inbox) mark(ids []string, all, read bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for i := range b.items {
		if all || want[b.items[i].ID] {
			b.items[i].Read = read
		}
	}
	b.changedLocked()
}

// clearRead removes the notifications already read.
func (b *inbox) clearRead() {
	b.mu.Lock()
	defer b.mu.Unlock()
	kept := b.items[:0]
	for _, it := range b.items {
		if !it.Read {
			kept = append(kept, it)
		}
	}
	b.items = kept
	b.changedLocked()
}

// subscribe returns a channel told of every change, until cancel is called.
func (b *inbox) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

func (b *inbox) changedLocked() {
	for ch := range b.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if b.path == "" {
		return
	}
	data, err := json.Marshal(b.items)
	if err == nil {
		tmp := b.path + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, b.path)
		}
	}
	if err != nil {
		log.Printf("notifications: couldn't save %s: %v", b.path, err)
	}
}

// fromMessage is a notification for one of Homestack's own messages.
func fromMessage(m notify.Message) InboxItem {
	return InboxItem{Event: m.Event, Level: m.Level, Title: m.Title, Body: m.Body, Link: m.Link, Output: m.Output}
}

// collectInbox moves messages left by `homestack notify` and the host agent
// into the centre, every few seconds.
func (s *Server) collectInbox(ctx context.Context) {
	if s.cfg.DataDir == "" {
		return
	}
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		posted, err := notify.Collect(s.cfg.DataDir)
		if err != nil {
			log.Printf("notifications: couldn't collect the scripts' messages: %v", err)
		}
		for _, p := range posted {
			s.inbox.add(InboxItem{Time: p.Time, Event: p.Event, Level: p.Level, Title: p.Title, Body: p.Body, Via: p.Via, SendError: p.Error})
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------- Handlers ----------

func (s *Server) getInbox(w http.ResponseWriter, r *http.Request) {
	items, unread := s.inbox.list()
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "unread": unread})
}

func (s *Server) getInboxItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.inbox.get(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "That notification is gone.")
		return
	}
	writeJSON(w, http.StatusOK, it)
}

func (s *Server) markInbox(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs  []string `json:"ids"`
		All  bool     `json:"all"`
		Read *bool    `json:"read"` // default true
	}
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	read := req.Read == nil || *req.Read
	s.inbox.mark(req.IDs, req.All, read)
	s.getInbox(w, r)
}

func (s *Server) clearInbox(w http.ResponseWriter, r *http.Request) {
	s.inbox.clearRead()
	s.getInbox(w, r)
}
