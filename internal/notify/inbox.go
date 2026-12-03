package notify

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// The server's own scripts post with `homestack notify`, and the host agent
// with its own copy of the settings: processes apart from the running
// Homestack. Each leaves its messages in a small file in the data folder,
// next to homestack.json, and Homestack moves them into its notification
// centre, so they're there whether or not they went to Discord or ntfy.

// InboxFile is that file, in the data folder.
const InboxFile = "notifications-inbox.jsonl"

// inboxMax bounds the file while Homestack isn't running to collect it.
const inboxMax = 1 << 20

// Posted is one message left for the notification centre.
type Posted struct {
	Time  time.Time `json:"time"`
	Event string    `json:"event,omitempty"`
	Level Level     `json:"level"`
	Title string    `json:"title"`
	Body  string    `json:"body,omitempty"`
	Via   string    `json:"via,omitempty"`   // where it was sent: discord, ntfy or both
	Error string    `json:"error,omitempty"` // why it wasn't, when it was meant to be
}

// Leave adds one message to the inbox in a single write, so messages from
// scripts running at once don't mix.
func Leave(dir string, p Posted) error {
	path := filepath.Join(dir, InboxFile)
	if fi, err := os.Stat(path); err == nil && fi.Size() > inboxMax {
		return errors.New("the notification inbox is full (is Homestack running?)")
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// Collect takes the messages left so far, oldest first. The file is renamed
// before it's read, so a message left meanwhile starts a new one; a copy
// left by a collection cut short is read first.
func Collect(dir string) ([]Posted, error) {
	path := filepath.Join(dir, InboxFile)
	taken := path + ".taken"
	var out []Posted
	if _, err := os.Stat(taken); err == nil {
		out = append(out, readPosted(taken)...)
		_ = os.Remove(taken)
	}
	if err := os.Rename(path, taken); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return out, nil
		}
		return out, err
	}
	// A message being written as the file was renamed still lands in it.
	time.Sleep(100 * time.Millisecond)
	out = append(out, readPosted(taken)...)
	return out, os.Remove(taken)
}

func readPosted(path string) []Posted {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []Posted
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), inboxMax)
	for sc.Scan() {
		var p Posted
		if json.Unmarshal(sc.Bytes(), &p) == nil && p.Title != "" {
			out = append(out, p)
		}
	}
	return out
}
