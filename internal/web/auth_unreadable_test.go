package web

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const damagedJSON = `{"ada": {"salt": "00", "ha`

func damage(t *testing.T, s *Store, file string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Dir, file), []byte(damagedJSON), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertUntouched(t *testing.T, s *Store, file string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(s.Dir, file))
	if err != nil || !bytes.Equal(got, []byte(damagedJSON)) {
		t.Errorf("%s was written over: %q %v", file, got, err)
	}
}

func TestDamagedLoginsAreNeverWrittenOver(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	ada, _ := addLogin(s, "ada", testPassword, "")
	adaSession := sessionValue(s, "ada", ada.Gen)
	adaLogin, _ := s.Session(adaSession)
	invite := s.MakeInvite("ada")
	whole, _ := os.ReadFile(filepath.Join(s.Dir, "users.json"))
	damage(t, s, "users.json")

	if hasUsers, err := s.HasUsers(); err == nil {
		t.Errorf("damaged logins read as hasUsers=%v with no error", hasUsers)
	}
	if _, err := addLogin(s, "mo", testPassword, ""); err == nil {
		t.Error("a login was saved over damaged logins")
	}
	if _, err := s.SetPassword(adaLogin, "another long password"); err == nil {
		t.Error("a password was saved over damaged logins")
	}
	if _, err := s.SetAccess("ada", Member, nil); err == nil {
		t.Error("access was saved over damaged logins")
	}
	if _, err := s.Remove("ada"); err == nil {
		t.Error("a removal was saved over damaged logins")
	}
	if _, err := s.RedeemInvite(invite, "mo", testPassword); err == nil {
		t.Error("an invite was redeemed over damaged logins")
	}
	if _, err := s.Merge(UsersExport{Users: map[string]User{"sam": {Hash: "ee", Updated: stamp()}}}); err == nil {
		t.Error("a linked server's logins were saved over damaged logins")
	}
	if _, err := s.Export(); err == nil {
		t.Error("damaged logins were exported as none")
	}
	if sessionWorks(s, adaSession) || passwordWorks(s, "ada", testPassword) {
		t.Error("someone was let in while logins couldn't be read")
	}
	assertUntouched(t, s, "users.json")
	if s.InviteValid(invite) {
		t.Error("an invite passed while its maker's login couldn't be read")
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "users.json"), whole, 0o600); err != nil {
		t.Fatal(err)
	}
	if !s.InviteValid(invite) {
		t.Error("the invite was spent although no login could be saved")
	}
}

func TestDamagedUsedInvitesRefuseEveryInvite(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	invite := s.MakeInvite("")
	damage(t, s, "used-invites.json")
	if s.InviteValid(invite) {
		t.Error("an invite passed while the used invites couldn't be read")
	}
	if _, err := s.RedeemInvite(invite, "mo", testPassword); err == nil {
		t.Error("an invite was redeemed while the used invites couldn't be read")
	}
	assertUntouched(t, s, "used-invites.json")
}

func TestDamagedTombstonesBlockRemoval(t *testing.T) {
	s, _ := OpenStore(t.TempDir())
	addLogin(s, "ada", testPassword, "")
	damage(t, s, "removed.json")
	if _, err := s.Remove("ada"); err == nil {
		t.Error("a login was removed while its tombstone couldn't be saved safely")
	}
	if !passwordWorks(s, "ada", testPassword) {
		t.Error("the login is gone")
	}
	assertUntouched(t, s, "removed.json")
}

func TestUnreadableSecretIsNotReplaced(t *testing.T) {
	dir := t.TempDir()
	// a folder where the secret should be: it exists, and can't be read as a file, root included
	if err := os.Mkdir(filepath.Join(dir, "secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(dir); err == nil {
		t.Fatal("the store opened with a new secret in place of one it couldn't read")
	}
}

func TestMissingFilesAreEmptyState(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if hasUsers, err := s.HasUsers(); hasUsers || err != nil {
		t.Fatalf("a new store: hasUsers=%v %v", hasUsers, err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "users.json"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RedeemInvite(s.MakeInvite(""), "ada", testPassword); err != nil {
		t.Fatalf("first login on a new store: %v", err)
	}
}
