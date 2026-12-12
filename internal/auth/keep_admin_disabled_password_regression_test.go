package auth

import (
	"errors"
	"path/filepath"
	"testing"
)

// F72708: UpdateUserKeepAdmin must refuse demoting the last enabled admin to a
// non-admin role, and must invalidate sessions when a user's role changes.
func TestUpdateUserKeepAdminRefusesLastAdminDemotion(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(dir, "users.json"), filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateFirstAdmin("admin1", "a1@example.com", "StrongPass!123"); err != nil {
		t.Fatal(err)
	}

	if err := m.UpdateUserKeepAdmin("admin1", &User{Role: RoleUser}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoting sole admin: got %v, want ErrLastAdmin", err)
	}
	if u, _ := m.GetUser("admin1"); u == nil || u.Role != RoleAdmin {
		t.Fatalf("sole admin role mutated: %+v", u)
	}

	if _, err := m.CreateUser("admin2", "a2@example.com", "StrongPass!456", RoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateUserKeepAdmin("admin1", &User{Role: RoleUser}); err != nil {
		t.Fatalf("demoting admin1 with admin2 present: %v", err)
	}
	if err := m.UpdateUserKeepAdmin("admin2", &User{Role: RoleReseller}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demoting remaining admin2: got %v, want ErrLastAdmin", err)
	}
}

// F72709: VerifyPassword and ChangePassword must refuse disabled accounts.
func TestVerifyAndChangePasswordRefuseDisabledUser(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(filepath.Join(dir, "users.json"), filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateFirstAdmin("admin", "admin@example.com", "AdminPass!123"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateUser("alice", "alice@example.com", "OldPass!123", RoleUser, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateUser("alice", &User{Enabled: false, EnabledSet: true}); err != nil {
		t.Fatal(err)
	}

	if err := m.VerifyPassword("alice", "OldPass!123"); err == nil {
		t.Error("VerifyPassword succeeded for disabled user")
	}
	if err := m.ChangePassword("alice", "OldPass!123", "NewPass!456"); err == nil {
		t.Error("ChangePassword succeeded for disabled user")
	}
}
