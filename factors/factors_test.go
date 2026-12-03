package factors

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestCodesMatchTheRFC6238Vector(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))

	code, err := Code(secret, Step(time.Unix(59, 0)))
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Errorf("code = %s, want 287082", code)
	}
}

func TestACodeIsAcceptedOnceAndOnlyNearItsWindow(t *testing.T) {
	secret := NewSecret()
	now := time.Unix(1_800_000_000, 0)
	code, _ := Code(secret, Step(now))

	step, ok := Verify(secret, code, now.Add(25*time.Second), nil)
	if !ok {
		t.Fatal("a code from the previous window should pass")
	}
	if _, again := Verify(secret, code, now, &step); again {
		t.Error("a used code must not pass twice")
	}
	if _, late := Verify(secret, code, now.Add(2*time.Minute), nil); late {
		t.Error("a stale code must not pass")
	}
}

func TestRecoveryCodesAreSpentOnUse(t *testing.T) {
	codes := RecoveryCodes()
	left, ok := UseRecoveryCode(codes, " "+codes[3]+" ")
	if !ok || len(left) != 9 {
		t.Fatalf("ok = %v, left = %d", ok, len(left))
	}
	if _, again := UseRecoveryCode(left, codes[3]); again {
		t.Error("a spent code must not pass")
	}
}

func TestAPasskeyRegistersAndSignsIn(t *testing.T) {
	party := Party{ID: "crm.example.com", Origin: "https://crm.example.com"}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	credentialID := []byte("credential-1")

	coseKey := cborMap(
		[2]any{int64(1), int64(2)}, [2]any{int64(3), int64(-7)}, [2]any{int64(-1), int64(1)},
		[2]any{int64(-2), pad(key.X.Bytes())}, [2]any{int64(-3), pad(key.Y.Bytes())},
	)
	attested := append(make([]byte, 16), byte(0), byte(len(credentialID)))
	attested = append(append(attested, credentialID...), coseKey...)
	registerChallenge := Challenge()

	credential, err := VerifyRegistration(party, registerChallenge, Registration{
		ClientDataJSON:    clientData(t, "webauthn.create", registerChallenge, party.Origin),
		AttestationObject: b64(cborMap([2]any{"fmt", "none"}, [2]any{"attStmt", cborMapValue{}}, [2]any{"authData", authData(party, 0x41, 0, attested)})),
	})
	if err != nil {
		t.Fatal(err)
	}
	if credential.ID != b64(credentialID) || credential.Algorithm != -7 {
		t.Fatalf("credential = %+v", credential)
	}

	signIn := Challenge()
	data := authData(party, 0x05, 7, nil)
	client := clientData(t, "webauthn.get", signIn, party.Origin)
	rawClient, _ := base64.RawURLEncoding.DecodeString(client)
	hash := sha256.Sum256(rawClient)
	digest := sha256.Sum256(append(bytes.Clone(data), hash[:]...))
	signature, _ := ecdsa.SignASN1(rand.Reader, key, digest[:])
	assertion := Assertion{CredentialID: credential.ID, ClientDataJSON: client, AuthenticatorData: b64(data), Signature: b64(signature)}

	count, err := VerifyAssertion(party, signIn, credential, assertion)
	if err != nil || count != 7 {
		t.Fatalf("count = %d, err = %v", count, err)
	}

	credential.SignCount = 7
	if _, err := VerifyAssertion(party, signIn, credential, assertion); !errors.Is(err, ErrInvalid) {
		t.Error("a replayed sign count must fail")
	}
	if _, err := VerifyAssertion(Party{ID: "evil.example", Origin: party.Origin}, signIn, Credential{PublicKey: credential.PublicKey}, assertion); err == nil {
		t.Error("another relying party must fail")
	}
}

type cborMapValue struct{}

func clientData(t *testing.T, kind, challenge, origin string) string {
	raw, err := json.Marshal(map[string]string{"type": kind, "challenge": challenge, "origin": origin})
	if err != nil {
		t.Fatal(err)
	}

	return b64(raw)
}

func authData(party Party, flags byte, count uint32, attested []byte) []byte {
	hash := sha256.Sum256([]byte(party.ID))
	data := append(hash[:], flags)
	data = binary.BigEndian.AppendUint32(data, count)

	return append(data, attested...)
}

func b64(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }

func pad(value []byte) []byte { return append(make([]byte, 32-len(value)), value...) }

func cborHead(major byte, length int) []byte {
	if length < 24 {
		return []byte{major<<5 | byte(length)}
	}

	return []byte{major<<5 | 24, byte(length)}
}

func cborItem(value any) []byte {
	switch typed := value.(type) {
	case int64:
		if typed >= 0 {
			return cborHead(0, int(typed))
		}
		return cborHead(1, int(-1-typed))
	case string:
		return append(cborHead(3, len(typed)), typed...)
	case []byte:
		if len(typed) > 255 {
			return append([]byte{2<<5 | 25, byte(len(typed) >> 8), byte(len(typed))}, typed...)
		}
		return append(cborHead(2, len(typed)), typed...)
	case cborMapValue:
		return cborHead(5, 0)
	}

	return nil
}

func cborMap(pairs ...[2]any) []byte {
	out := cborHead(5, len(pairs))
	for _, pair := range pairs {
		out = append(out, cborItem(pair[0])...)
		out = append(out, cborItem(pair[1])...)
	}

	return out
}
