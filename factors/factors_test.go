package factors_test

import (
	"encoding/base32"
	"errors"
	"testing"
	"time"

	"app/factors"
	"app/tests"
)

func TestCodesMatchTheRFC6238Vector(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))

	code, err := factors.Code(secret, factors.Step(time.Unix(59, 0)))
	if err != nil {
		t.Fatal(err)
	}
	if code != "287082" {
		t.Errorf("code = %s, want 287082", code)
	}
}

func TestACodeIsAcceptedOnceAndOnlyNearItsWindow(t *testing.T) {
	secret := factors.NewSecret()
	now := time.Unix(1_800_000_000, 0)
	code, _ := factors.Code(secret, factors.Step(now))

	step, ok := factors.Verify(secret, code, now.Add(25*time.Second), nil)
	if !ok {
		t.Fatal("a code from the previous window should pass")
	}
	if _, again := factors.Verify(secret, code, now, &step); again {
		t.Error("a used code must not pass twice")
	}
	if _, late := factors.Verify(secret, code, now.Add(2*time.Minute), nil); late {
		t.Error("a stale code must not pass")
	}
}

func TestRecoveryCodesAreSpentOnUse(t *testing.T) {
	codes := factors.RecoveryCodes()
	left, ok := factors.UseRecoveryCode(codes, " "+codes[3]+" ")
	if !ok || len(left) != 9 {
		t.Fatalf("ok = %v, left = %d", ok, len(left))
	}
	if _, again := factors.UseRecoveryCode(left, codes[3]); again {
		t.Error("a spent code must not pass")
	}
}

func TestAPasskeyRegistersAndSignsIn(t *testing.T) {
	party := factors.Party{ID: "crm.example.com", Origin: "https://crm.example.com"}
	device := tests.NewAuthenticator(t, party)
	registerChallenge := factors.Challenge()

	credential, err := factors.VerifyRegistration(party, registerChallenge, device.Register(registerChallenge))
	if err != nil {
		t.Fatal(err)
	}
	if credential.ID != device.CredentialID() || credential.Algorithm != -7 {
		t.Fatalf("credential = %+v", credential)
	}

	signIn := factors.Challenge()
	device.SignCount = 6
	assertion := device.Assert(signIn)

	count, err := factors.VerifyAssertion(party, signIn, credential, assertion)
	if err != nil || count != 7 {
		t.Fatalf("count = %d, err = %v", count, err)
	}

	credential.SignCount = 7
	if _, err := factors.VerifyAssertion(party, signIn, credential, assertion); !errors.Is(err, factors.ErrInvalid) {
		t.Error("a replayed sign count must fail")
	}
	if _, err := factors.VerifyAssertion(factors.Party{ID: "evil.example", Origin: party.Origin}, signIn, factors.Credential{PublicKey: credential.PublicKey}, assertion); err == nil {
		t.Error("another relying party must fail")
	}
	if _, err := factors.VerifyRegistration(party, factors.Challenge(), device.Register(registerChallenge)); err == nil {
		t.Error("a registration answering another challenge must fail")
	}
}
