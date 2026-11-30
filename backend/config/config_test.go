package config

import "testing"

func TestPublicOrigin(t *testing.T) {
	cases := []struct {
		origin string
		local  bool
		valid  bool
		secure bool
	}{
		{"https://example.test:8443/", false, true, true},
		{"http://127.0.0.1:5173", true, true, false},
		{"http://127.0.0.1:5173", false, false, false},
		{"http://example.test", true, false, false},
		{"https://example.test/admin", false, false, false},
		{"https://name@example.test", false, false, false},
	}
	for _, test := range cases {
		_, secure, err := validateOrigin(test.origin, test.local)
		if (err == nil) != test.valid || secure != test.secure {
			t.Errorf("%s: validity=%t, secure=%t", test.origin, err == nil, secure)
		}
	}
}
