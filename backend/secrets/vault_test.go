package secrets

import (
	"bytes"
	"testing"
)

func TestCiphertextIsBoundToRecord(t *testing.T) {
	vault, err := New(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	input := []byte("a provider token")
	ciphertext, err := vault.Seal("connection:a", input)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ciphertext, input) {
		t.Fatal("plaintext found in encrypted secret")
	}
	actual, err := vault.Open("connection:a", ciphertext)
	if err != nil || !bytes.Equal(input, actual) {
		t.Fatalf("the stored secret could not be opened: %v", err)
	}
	if _, err := vault.Open("connection:b", ciphertext); err == nil {
		t.Fatal("a secret was accepted for another connection")
	}
	ciphertext[len(ciphertext)-1] ^= 1
	if _, err := vault.Open("connection:a", ciphertext); err == nil {
		t.Fatal("tampered ciphertext was accepted")
	}
}
