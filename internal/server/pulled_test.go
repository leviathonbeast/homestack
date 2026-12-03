package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"homestack/internal/docker"
)

// After `docker compose pull`, Docker lists a container still on the old
// image by that image's ID. It's shown under the name it was created from,
// marked as having a newer image pulled; each container is looked up once.
func TestImageRefAfterPull(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	config := map[string]string{
		"c-pulled":  "lscr.io/linuxserver/beets:nightly",
		"c-removed": "gitea/gitea:main-nightly", // its tag removed by hand
		"c-byid":    "sha256:0123",              // started from an image ID
	}
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls[r.URL.Path]++
		mu.Unlock()
		switch {
		case r.URL.Path == "/containers/c-flaky/json" && fail:
			http.Error(w, `{"message":"busy"}`, http.StatusInternalServerError)
		case strings.HasPrefix(r.URL.Path, "/containers/"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/containers/"), "/json")
			ref := config[id]
			if id == "c-flaky" {
				ref = "lscr.io/linuxserver/beets:nightly"
			}
			fmt.Fprintf(w, `{"Id": %q, "Config": {"Image": %q}}`, id, ref)
		case r.URL.Path == "/images/lscr.io/linuxserver/beets:nightly/json":
			fmt.Fprint(w, `{"RepoDigests": ["lscr.io/linuxserver/beets@sha256:new"]}`)
		default:
			http.Error(w, `{"message":"No such image"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(srv.URL, "http://"))
	dc, err := docker.New()
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{docker: dc}

	// Listed by name as usual: nothing to look up.
	if ref, pulled := s.imageRef(docker.Container{ID: "c-plain", Image: "adminer:latest"}); ref != "adminer:latest" || pulled {
		t.Errorf("plain: %q %v", ref, pulled)
	}
	for range 3 {
		if ref, pulled := s.imageRef(docker.Container{ID: "c-pulled", Image: "sha256:old"}); ref != "lscr.io/linuxserver/beets:nightly" || !pulled {
			t.Errorf("pulled: %q %v", ref, pulled)
		}
	}
	if ref, pulled := s.imageRef(docker.Container{ID: "c-removed", Image: "sha256:old"}); ref != "gitea/gitea:main-nightly" || pulled {
		t.Errorf("tag removed: %q %v", ref, pulled)
	}
	if ref, pulled := s.imageRef(docker.Container{ID: "c-byid", Image: "sha256:0123"}); ref != "sha256:0123" || pulled {
		t.Errorf("by ID: %q %v", ref, pulled)
	}
	// Docker couldn't answer: shown by ID for now, and asked again next time.
	if ref, pulled := s.imageRef(docker.Container{ID: "c-flaky", Image: "sha256:old"}); ref != "sha256:old" || pulled {
		t.Errorf("flaky: %q %v", ref, pulled)
	}
	fail = false
	if ref, pulled := s.imageRef(docker.Container{ID: "c-flaky", Image: "sha256:old"}); ref != "lscr.io/linuxserver/beets:nightly" || !pulled {
		t.Errorf("flaky, again: %q %v", ref, pulled)
	}

	if calls["/containers/c-plain/json"] != 0 || calls["/containers/c-pulled/json"] != 1 || calls["/containers/c-flaky/json"] != 2 {
		t.Errorf("lookups: %v", calls)
	}

	sv := StackView{Containers: []ContainerView{{Name: "a", State: "running"}, {Name: "b", State: "running", Pulled: true}}}
	finishStack(&sv)
	if !sv.Pulled || sv.UpdateAvailable {
		t.Errorf("stack: %+v", sv)
	}
	if _, ok := stackActions["apply"]; !ok || len(stackActions["apply"]) != 1 || stackActions["apply"][0][0] != "up" {
		t.Errorf("apply recreates without pulling: %v", stackActions["apply"])
	}
}
