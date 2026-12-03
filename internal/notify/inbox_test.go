package notify

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Messages left by `homestack notify` and the agent reach the centre once
// each, in order, including any left by a collection cut short.
func TestInboxLeaveAndCollect(t *testing.T) {
	dir := t.TempDir()
	if got, err := Collect(dir); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
	for _, title := range []string{"Mover done", "Disk hot"} {
		if err := Leave(dir, Posted{Time: time.Now(), Level: Warning, Title: title, Via: "discord"}); err != nil {
			t.Fatal(err)
		}
	}
	// A leftover from a collection that stopped halfway comes first.
	if err := os.WriteFile(filepath.Join(dir, InboxFile+".taken"), []byte(`{"title":"Earlier","level":"info"}`+"\nnot json\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Collect(dir)
	if err != nil || len(got) != 3 || got[0].Title != "Earlier" || got[1].Title != "Mover done" || got[2].Title != "Disk hot" || got[2].Via != "discord" {
		t.Fatalf("%+v %v", got, err)
	}
	if again, _ := Collect(dir); len(again) != 0 {
		t.Errorf("collected twice: %+v", again)
	}
	if _, err := os.Stat(filepath.Join(dir, InboxFile+".taken")); !os.IsNotExist(err) {
		t.Errorf("left the taken file: %v", err)
	}

	// While Homestack isn't there to collect, the file stops growing.
	big := make([]byte, inboxMax+1)
	if err := os.WriteFile(filepath.Join(dir, InboxFile), big, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Leave(dir, Posted{Title: "one too many"}); err == nil {
		t.Error("wrote past the limit")
	}
}

// Every message reaches the centre, sent anywhere or not; a quiet one is
// never sent; the centre hears where each one went.
func TestNotifierHook(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	sentTo := map[string]string{}
	cfg := Config{Webhook: "https://discord.com/api/webhooks/1/t", Enabled: map[string]bool{"stack.updated": false}}
	n := New(func() Config { return cfg })
	n.send = func(ctx context.Context, webhook string, m Message, server string) error { return nil }
	n.Hook(func(m Message) string {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, m.Title)
		return "id-" + m.Title
	}, func(id, via, errText string) {
		mu.Lock()
		defer mu.Unlock()
		sentTo[id] = via
	})
	go n.Run(t.Context())

	n.Notify(Message{Event: "stack.updated", Title: "switched off"})
	n.Notify(Message{Event: "stack.action", Title: "quiet", Quiet: true})
	n.Notify(Message{Event: "container.crash", Title: "crash", Key: "c", Cooldown: time.Hour})
	n.Notify(Message{Event: "container.crash", Title: "crash again", Key: "c", Cooldown: time.Hour}) // a repeat: dropped

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := sentTo["id-crash"] != ""
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[0] != "switched off" || seen[1] != "quiet" || seen[2] != "crash" {
		t.Errorf("centre saw %v", seen)
	}
	if sentTo["id-crash"] != "discord" || len(sentTo) != 1 {
		t.Errorf("sent %v", sentTo)
	}
}
