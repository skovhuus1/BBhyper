package auth

import "testing"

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
