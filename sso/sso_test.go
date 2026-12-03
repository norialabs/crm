package sso

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"testing"
	"time"
)

func TestASignedIDTokenIsTrustedOnlyWhenEveryClaimFits(t *testing.T) {
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	keys := KeySet{Keys: []Key{{
		KeyType: "RSA", ID: "k1", Use: "sig",
		N: base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		E: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	now := time.Unix(1_800_000_000, 0)
	claims := map[string]any{
		"iss": "https://idp.example.com", "aud": "crm", "sub": "u1", "email": "Wanjiru@Acme.co.ke",
		"email_verified": true, "exp": now.Add(time.Hour).Unix(), "nonce": "n1", "name": "Wanjiru Kamau",
	}

	identity, err := Verify(sign(t, key, "k1", claims), keys, "https://idp.example.com", "crm", "n1", now)
	if err != nil {
		t.Fatal(err)
	}
	if identity.Email != "wanjiru@acme.co.ke" || identity.DisplayName() != "Wanjiru Kamau" {
		t.Errorf("identity = %+v", identity)
	}

	cases := map[string]func(map[string]any){
		"another audience": func(c map[string]any) { c["aud"] = []string{"other"} },
		"another issuer":   func(c map[string]any) { c["iss"] = "https://evil.example.com" },
		"expired":          func(c map[string]any) { c["exp"] = now.Add(-time.Hour).Unix() },
		"another nonce":    func(c map[string]any) { c["nonce"] = "n2" },
		"unverified email": func(c map[string]any) { c["email_verified"] = false },
	}
	for name, change := range cases {
		changed := map[string]any{}
		for field, value := range claims {
			changed[field] = value
		}
		change(changed)
		if _, err := Verify(sign(t, key, "k1", changed), keys, "https://idp.example.com", "crm", "n1", now); !errors.Is(err, ErrRejected) {
			t.Errorf("%s: err = %v, want rejection", name, err)
		}
	}

	stranger, _ := rsa.GenerateKey(rand.Reader, 2048)
	if _, err := Verify(sign(t, stranger, "k1", claims), keys, "https://idp.example.com", "crm", "n1", now); !errors.Is(err, ErrRejected) {
		t.Error("a token signed by another key must be rejected")
	}
}

func sign(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid, "typ": "JWT"})
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signed := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(signed))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}

	return signed + "." + base64.RawURLEncoding.EncodeToString(signature)
}
