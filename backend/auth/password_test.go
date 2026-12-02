package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPasswordHashVerification(t *testing.T) {
	first, err := hashPassword("user passwords are unique")
	if err != nil {
		t.Fatal(err)
	}
	second, err := hashPassword("user passwords are unique")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("password hashes must have independently generated salts")
	}
	if !verifyPassword("user passwords are unique", first) {
		t.Fatal("a valid password was rejected")
	}
	if verifyPassword("different password", first) || verifyPassword("user passwords are unique", "malformed") {
		t.Fatal("an invalid password or digest was accepted")
	}
}

func TestInstallerAccountPassword(t *testing.T) {
	if _, err := NewInstallerAccount("host-admin", "æøå1234"); err == nil {
		t.Fatal("a seven-character password was accepted")
	}
	const password = " æøå:x7\\"
	account, err := NewInstallerAccount("host-admin", password)
	if err != nil {
		t.Fatal(err)
	}
	record := "{\"username\":\"host-admin\",\"passwordHash\":\"" + account.PasswordHash + "\"}"
	parsed, err := ParseInstallerAccount(record)
	if err != nil || parsed == nil || *parsed != account {
		t.Fatalf("the installer account could not be loaded: %v", err)
	}
	if !verifyPassword(password, parsed.PasswordHash) || verifyPassword(strings.TrimSpace(password), parsed.PasswordHash) {
		t.Fatal("the first login did not use the literal installer password")
	}
	if _, err := ParseInstallerAccount(strings.Replace(record, account.PasswordHash, "invalid", 1)); err == nil {
		t.Fatal("a malformed installer digest was accepted")
	}
	service, err := New(nil, strings.Repeat("x", 32), nil, parsed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Bootstrap(context.Background(), "another-admin", password, strings.Repeat("x", 32), nil); !errors.Is(err, ErrCredentials) {
		t.Fatal("a different account could proceed to first-run provisioning")
	}
}
