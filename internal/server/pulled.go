package server

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"homestack/internal/docker"
)

// Pulling a newer image moves its tag, and from then on Docker lists the
// containers still running the old image by that image's ID ("sha256:…")
// instead of its name. imageRef finds the name a container was created from
// (its Config.Image, fixed for the container's life), so it still shows
// under it, and says whether a newer image is waiting under that name: one
// pulled, but not yet in use until the stack is applied (recreated).
//
// Only containers listed by ID are looked up, once each, so the lists that
// poll every few seconds cost nothing extra.
type refCache struct {
	mu sync.Mutex
	m  map[string]pulledRef // container ID -> what it was created from
}

type pulledRef struct {
	ref    string
	pulled bool
}

func (s *Server) imageRef(c docker.Container) (ref string, pulled bool) {
	if !strings.HasPrefix(c.Image, "sha256:") {
		return c.Image, false
	}
	s.refs.mu.Lock()
	r, ok := s.refs.m[c.ID]
	s.refs.mu.Unlock()
	if !ok {
		var err error
		if r, err = s.lookupRef(c.ID); err != nil {
			return c.Image, false // tried again next time
		}
		s.refs.mu.Lock()
		if s.refs.m == nil || len(s.refs.m) > 500 { // containers come and go
			s.refs.m = map[string]pulledRef{}
		}
		s.refs.m[c.ID] = r
		s.refs.mu.Unlock()
	}
	if r.ref == "" {
		return c.Image, false
	}
	return r.ref, r.pulled
}

func (s *Server) lookupRef(id string) (pulledRef, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := s.docker.ContainerInspect(ctx, id)
	if err != nil {
		return pulledRef{}, err
	}
	var in struct {
		Config struct {
			Image string `json:"Image"`
		} `json:"Config"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return pulledRef{}, err
	}
	ref := in.Config.Image
	// Started from an image ID or a digest: there's no name to pull anew.
	if ref == "" || strings.HasPrefix(ref, "sha256:") || strings.Contains(ref, "@") {
		return pulledRef{}, nil
	}
	// The name points at another image now; if it's gone altogether (removed
	// by hand), there's nothing newer here to put to use.
	if _, err := s.docker.ImageRepoDigests(ctx, ref); docker.IsNotFound(err) {
		return pulledRef{ref: ref}, nil
	} else if err != nil {
		return pulledRef{}, err
	}
	return pulledRef{ref: ref, pulled: true}, nil
}
