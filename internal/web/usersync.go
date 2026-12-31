package web

// Keeping logins in step between linked servers (#111): each server keeps its own copy of every login, so a
// broken link or a server out of step never locks anyone out; while linked, the newest copy of each wins.
// Removals are kept as dated tombstones, so a removed login isn't brought back by a server that still had it.

import (
	"encoding/json"
	"path/filepath"

	"github.com/sparkstonepdx/nook/internal/config"
)

func (s *Store) removed() (map[string]string, error) {
	m := map[string]string{}
	return m, s.readState("removed.json", &m)
}

func (s *Store) saveRemoved(m map[string]string) error {
	b, _ := json.Marshal(m)
	return config.WriteAtomic(filepath.Join(s.Dir, "removed.json"), b, 0o600)
}

func (s *Store) changed() {
	if s.OnChange != nil {
		go s.OnChange()
	}
}

// UsersExport is every login and every removal, for a linked server.
type UsersExport struct {
	Users   map[string]User   `json:"users"`
	Removed map[string]string `json:"removed"`
}

func (s *Store) Export() (UsersExport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	users, err := s.users()
	if err != nil {
		return UsersExport{}, err
	}
	removed, err := s.removed()
	return UsersExport{Users: users, Removed: removed}, err
}
