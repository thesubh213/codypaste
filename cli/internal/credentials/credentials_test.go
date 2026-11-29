package credentials

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFileFallbackRoundTrip(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := t.TempDir()
	s := &Store{Dir: dir, Profile: "work"}
	if c, err := s.Load(); err != nil || c != nil {
		t.Fatalf("empty load = %+v err=%v", c, err)
	}
	creds := &Credentials{Token: "tok", Email: "a@b.test", UserID: "U1"}
	if err := s.Save(creds); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil || got == nil || got.Token != "tok" || got.Email != "a@b.test" {
		t.Fatalf("load = %+v err=%v", got, err)
	}
	if info, err := os.Stat(filepath.Join(dir, "credentials.json")); err != nil {
		t.Fatal(err)
	} else if os.PathSeparator != '\\' && info.Mode().Perm() != 0o600 {
		t.Fatalf("credentials mode = %o", info.Mode().Perm())
	}
	if err := s.SetSecret("device:peer", "secret-token"); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetSecret("device:peer"); err != nil || v != "secret-token" {
		t.Fatalf("secret = %q err=%v", v, err)
	}
	if err := s.DeleteSecret("device:peer"); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.GetSecret("device:peer"); v != "" {
		t.Fatalf("secret survived delete: %q", v)
	}
	if err := s.Delete(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("Delete left the file: %v", err)
	}
}

func TestCorruptCredentialsRejected(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &Store{Dir: dir}
	if _, err := s.Load(); err == nil {
		t.Fatal("corrupt credentials were accepted")
	}
}

func TestKeychainDisabledProbe(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	if KeychainAvailable() {
		t.Fatal("keychain probe should be skipped")
	}
}
