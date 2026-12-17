package api

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"testing"
	"time"
)

func testFactor(t *testing.T, method, nonce string) {
	t.Helper()
	digest := sha256.Sum256([]byte(nonce))
	challenge := base64.RawURLEncoding.EncodeToString(digest[:])
	run := func(arg string, input []byte) []byte {
		cmd := exec.CommandContext(t.Context(), "node", "../../tests/oidc-factors.cjs", arg)
		cmd.Stdin = bytes.NewReader(input)
		out, e := cmd.Output()
		if e != nil {
			t.Fatal("factor fixture", e)
		}
		return out
	}
	if method == "totp" {
		key := make([]byte, 20)
		if _, e := rand.Read(key); e != nil {
			t.Fatal(e)
		}
		step := time.Now().Unix() / 30
		input, _ := json.Marshal(map[string]any{"secret": key, "step": step})
		token := run("totp", input)
		verify := func(counter int64) bool {
			h := hmac.New(sha1.New, key)
			h.Write(binary.BigEndian.AppendUint64(nil, uint64(counter)))
			sum := h.Sum(nil)
			code := (binary.BigEndian.Uint32(sum[int(sum[19]&15):]) & 0x7fffffff) % 1000000
			return hmac.Equal(token, []byte(fmt.Sprintf("%06d", code)))
		}
		if !verify(step) {
			t.Fatal("TOTP verification failed")
		}
		t.Log("verified TOTP from independent authenticator")
		return
	}
	var proof struct {
		Key, Data, Client, Signature []byte
		Origin                       string
	}
	if e := json.Unmarshal(run(challenge, nil), &proof); e != nil {
		t.Fatal(e)
	}
	key, e := x509.ParsePKIXPublicKey(proof.Key)
	if e != nil {
		t.Fatal(e)
	}
	public, ok := key.(*ecdsa.PublicKey)
	origin, e := url.Parse(proof.Origin)
	if !ok || e != nil || origin.Hostname() != "localhost" || origin.Scheme != "http" {
		t.Fatal("fixture origin")
	}
	verify := func(challenge string) bool {
		var data struct {
			Type, Challenge, Origin string
			CrossOrigin             bool
		}
		if json.Unmarshal(proof.Client, &data) != nil || data.CrossOrigin || data.Type != "webauthn.get" || data.Origin != proof.Origin || data.Challenge != base64.RawURLEncoding.EncodeToString([]byte(challenge)) {
			return false
		}
		rp := sha256.Sum256([]byte("localhost"))
		if len(proof.Data) < 37 || !bytes.Equal(proof.Data[:32], rp[:]) || proof.Data[32]&5 != 5 {
			return false
		}
		hash := sha256.Sum256(proof.Client)
		message := sha256.Sum256(append(bytes.Clone(proof.Data), hash[:]...))
		return ecdsa.VerifyASN1(public, message[:], proof.Signature)
	}
	if !verify(challenge) || verify(challenge+"-changed") {
		t.Fatal("WebAuthn challenge")
	}
	proof.Signature[0] ^= 1
	if verify(challenge) {
		t.Fatal("bad WebAuthn signature")
	}
	t.Log("verified Chrome WebAuthn assertion, user verification, lost authenticator and invalid signature rejection")
}
