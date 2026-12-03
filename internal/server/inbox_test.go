package server

import (
	"fmt"
	"testing"
	"time"

	"homestack/internal/notify"
)

// The centre keeps the newest first, marks and clears what's read, keeps
// output for the newest only, and is still there after a restart.
func TestInbox(t *testing.T) {
	dir := t.TempDir()
	b := newInbox(dir)
	changed, cancel := b.subscribe()
	defer cancel()

	long := make([]string, inboxOutputMax+50)
	for i := range long {
		long[i] = fmt.Sprint("line ", i)
	}
	first := b.add(InboxItem{Level: notify.Success, Title: "Updated: beets", Link: "/stacks/beets", Output: long})
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("no change told")
	}
	second := b.add(InboxItem{Level: notify.Warning, Title: "Disk hot"})
	b.sent(second, "discord", "")

	items, unread := b.list()
	if len(items) != 2 || unread != 2 || items[0].ID != second || items[0].Via != "discord" || items[1].Output != nil || !items[1].HasOutput {
		t.Fatalf("%+v %d", items, unread)
	}
	it, ok := b.get(first)
	if !ok || len(it.Output) != inboxOutputMax+1 || it.Output[0] != "…" || it.Output[len(it.Output)-1] != fmt.Sprint("line ", len(long)-1) {
		t.Fatalf("output: %d lines", len(it.Output))
	}

	b.mark([]string{first}, false, true)
	if _, unread := b.list(); unread != 1 {
		t.Errorf("unread after marking one: %d", unread)
	}
	// Restarted: the same list, read marks and all.
	again := newInbox(dir)
	if items, unread := again.list(); len(items) != 2 || unread != 1 {
		t.Fatalf("after a restart: %+v %d", items, unread)
	}
	again.clearRead()
	if items, _ := again.list(); len(items) != 1 || items[0].ID != second {
		t.Errorf("cleared: %+v", items)
	}
	again.mark(nil, true, true)
	if _, unread := again.list(); unread != 0 {
		t.Errorf("all read: %d", unread)
	}

	// Only the newest keep their output, and only so many are kept.
	for i := range inboxKeep + 5 {
		again.add(InboxItem{Title: fmt.Sprint("n", i), Output: []string{"x"}})
	}
	items, _ = again.list()
	withOutput := 0
	for _, it := range items {
		if it.HasOutput {
			withOutput++
		}
	}
	if len(items) != inboxKeep || withOutput != inboxOutputKeep || items[0].Title != fmt.Sprint("n", inboxKeep+4) {
		t.Errorf("kept %d, %d with output, newest %q", len(items), withOutput, items[0].Title)
	}
}

// A stack action's result reaches the centre with its output; only an update
// or a failure is meant for Discord.
func TestStackResultInCentre(t *testing.T) {
	s := &Server{inbox: newInbox("")}
	s.notifier = notify.New(func() notify.Config { return notify.Config{} })
	s.notifier.Hook(func(m notify.Message) string { return s.inbox.add(fromMessage(m)) }, s.inbox.sent)

	s.notifyStackResult("beets", "pull", nil, nil, []string{"$ docker compose pull", "Pulled"})
	s.notifyStackResult("beets", "restart", nil, nil, nil)
	s.notifyStackResult("gitea", "update", fmt.Errorf("pull access denied"), []string{"denied"}, []string{"$ docker compose pull", "denied"})
	items, unread := s.inbox.list()
	if len(items) != 3 || unread != 3 {
		t.Fatalf("%+v", items)
	}
	if items[2].Title != "Pulled new images: beets" || items[2].Link != "/stacks/beets" || !items[2].HasOutput || items[2].Level != notify.Success {
		t.Errorf("pull: %+v", items[2])
	}
	if items[1].Title != "Restarted: beets" {
		t.Errorf("restart: %+v", items[1])
	}
	if items[0].Level != notify.Error || items[0].Title != "Stack update failed: gitea" || !items[0].HasOutput {
		t.Errorf("failure: %+v", items[0])
	}
}
