package factors

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"time"
)

const (
	totpPeriod = 30
	totpDigits = 6
)

var plainBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func NewSecret() string {
	secret := make([]byte, 20)
	_, _ = rand.Read(secret)

	return plainBase32.EncodeToString(secret)
}

func ProvisioningURI(secret, issuer, account string) string {
	label := url.PathEscape(issuer + ":" + account)
	query := url.Values{"secret": {secret}, "issuer": {issuer}, "digits": {"6"}, "period": {"30"}}

	return "otpauth://totp/" + label + "?" + query.Encode()
}

func Code(secret string, step int64) (string, error) {
	key, err := plainBase32.DecodeString(strings.ToUpper(strings.ReplaceAll(secret, " ", "")))
	if err != nil {
		return "", err
	}

	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff

	return fmt.Sprintf("%06d", value%1_000_000), nil
}

func Step(now time.Time) int64 {
	return now.Unix() / totpPeriod
}

func Verify(secret, code string, now time.Time, lastStep *int64) (int64, bool) {
	code = strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(code) != totpDigits {
		return 0, false
	}

	current := Step(now)
	for _, step := range []int64{current, current - 1, current + 1} {
		if lastStep != nil && step <= *lastStep {
			continue
		}
		expected, err := Code(secret, step)
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(expected), []byte(code)) == 1 {
			return step, true
		}
	}

	return 0, false
}

func RecoveryCodes() []string {
	codes := make([]string, 0, 10)
	for range 10 {
		raw := make([]byte, 5)
		_, _ = rand.Read(raw)
		text := strings.ToLower(plainBase32.EncodeToString(raw))
		codes = append(codes, text[:4]+"-"+text[4:])
	}

	return codes
}

func UseRecoveryCode(codes []string, given string) ([]string, bool) {
	given = strings.ToLower(strings.TrimSpace(given))
	for index, code := range codes {
		if subtle.ConstantTimeCompare([]byte(code), []byte(given)) == 1 {
			return append(codes[:index:index], codes[index+1:]...), true
		}
	}

	return codes, false
}

func Challenge() string {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw)

	return base64.RawURLEncoding.EncodeToString(raw)
}

type Party struct {
	ID     string
	Origin string
}

func PartyFor(appURL string) (Party, error) {
	parsed, err := url.Parse(appURL)
	if err != nil || parsed.Host == "" {
		return Party{}, fmt.Errorf("passkeys need APP_URL: %w", err)
	}

	return Party{ID: parsed.Hostname(), Origin: parsed.Scheme + "://" + parsed.Host}, nil
}

type Registration struct {
	ClientDataJSON    string `json:"client_data_json"`
	AttestationObject string `json:"attestation_object"`
}

type Assertion struct {
	CredentialID      string `json:"credential_id"`
	ClientDataJSON    string `json:"client_data_json"`
	AuthenticatorData string `json:"authenticator_data"`
	Signature         string `json:"signature"`
}

type Credential struct {
	ID        string
	PublicKey string
	Algorithm int32
	SignCount int64
}

var ErrInvalid = errors.New("the passkey response could not be verified")

func VerifyRegistration(party Party, challenge string, registration Registration) (Credential, error) {
	clientData, err := decode(registration.ClientDataJSON)
	if err != nil {
		return Credential{}, ErrInvalid
	}
	if err := checkClientData(clientData, "webauthn.create", challenge, party.Origin); err != nil {
		return Credential{}, err
	}

	attestation, err := decode(registration.AttestationObject)
	if err != nil {
		return Credential{}, ErrInvalid
	}
	object, _, err := readCBOR(attestation)
	if err != nil {
		return Credential{}, ErrInvalid
	}
	fields, ok := object.(map[any]any)
	if !ok {
		return Credential{}, ErrInvalid
	}
	authData, ok := fields["authData"].([]byte)
	if !ok {
		return Credential{}, ErrInvalid
	}

	parsed, err := parseAuthData(party, authData)
	if err != nil {
		return Credential{}, err
	}
	if parsed.flags&0x40 == 0 || len(parsed.rest) < 18 {
		return Credential{}, ErrInvalid
	}

	idLength := int(binary.BigEndian.Uint16(parsed.rest[16:18]))
	if len(parsed.rest) < 18+idLength {
		return Credential{}, ErrInvalid
	}
	credentialID := parsed.rest[18 : 18+idLength]
	publicKey := parsed.rest[18+idLength:]

	key, _, err := readCBOR(publicKey)
	if err != nil {
		return Credential{}, ErrInvalid
	}
	coseKey, ok := key.(map[any]any)
	if !ok {
		return Credential{}, ErrInvalid
	}
	algorithm, ok := coseKey[int64(3)].(int64)
	if !ok {
		return Credential{}, ErrInvalid
	}
	if _, err := verifier(coseKey); err != nil {
		return Credential{}, err
	}

	return Credential{
		ID:        base64.RawURLEncoding.EncodeToString(credentialID),
		PublicKey: base64.RawURLEncoding.EncodeToString(publicKey),
		Algorithm: int32(algorithm),
		SignCount: int64(parsed.signCount),
	}, nil
}

func VerifyAssertion(party Party, challenge string, stored Credential, assertion Assertion) (int64, error) {
	clientData, err := decode(assertion.ClientDataJSON)
	if err != nil {
		return 0, ErrInvalid
	}
	if err := checkClientData(clientData, "webauthn.get", challenge, party.Origin); err != nil {
		return 0, err
	}

	authData, err := decode(assertion.AuthenticatorData)
	if err != nil {
		return 0, ErrInvalid
	}
	parsed, err := parseAuthData(party, authData)
	if err != nil {
		return 0, err
	}

	signature, err := decode(assertion.Signature)
	if err != nil {
		return 0, ErrInvalid
	}
	rawKey, err := decode(stored.PublicKey)
	if err != nil {
		return 0, ErrInvalid
	}
	key, _, err := readCBOR(rawKey)
	if err != nil {
		return 0, ErrInvalid
	}
	coseKey, ok := key.(map[any]any)
	if !ok {
		return 0, ErrInvalid
	}
	verify, err := verifier(coseKey)
	if err != nil {
		return 0, err
	}

	clientHash := sha256.Sum256(clientData)
	signed := append(bytes.Clone(authData), clientHash[:]...)
	if !verify(signed, signature) {
		return 0, ErrInvalid
	}

	count := int64(parsed.signCount)
	if count != 0 && count <= stored.SignCount {
		return 0, fmt.Errorf("%w: the sign count went backwards, so the key may have been copied", ErrInvalid)
	}

	return count, nil
}

func decode(text string) ([]byte, error) {
	text = strings.TrimRight(text, "=")
	if decoded, err := base64.RawURLEncoding.DecodeString(text); err == nil {
		return decoded, nil
	}

	return base64.RawStdEncoding.DecodeString(text)
}

func checkClientData(raw []byte, kind, challenge, origin string) error {
	var data struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		return ErrInvalid
	}
	if data.Type != kind || strings.TrimRight(data.Challenge, "=") != challenge || data.Origin != origin {
		return ErrInvalid
	}

	return nil
}

type authenticatorData struct {
	flags     byte
	signCount uint32
	rest      []byte
}

func parseAuthData(party Party, data []byte) (authenticatorData, error) {
	if len(data) < 37 {
		return authenticatorData{}, ErrInvalid
	}

	expected := sha256.Sum256([]byte(party.ID))
	if subtle.ConstantTimeCompare(expected[:], data[:32]) != 1 {
		return authenticatorData{}, ErrInvalid
	}
	flags := data[32]
	if flags&0x01 == 0 {
		return authenticatorData{}, ErrInvalid
	}

	return authenticatorData{flags: flags, signCount: binary.BigEndian.Uint32(data[33:37]), rest: data[37:]}, nil
}

func verifier(key map[any]any) (func(message, signature []byte) bool, error) {
	algorithm, _ := key[int64(3)].(int64)

	switch algorithm {
	case -7:
		x, okX := key[int64(-2)].([]byte)
		y, okY := key[int64(-3)].([]byte)
		if !okX || !okY {
			return nil, ErrInvalid
		}
		public := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !public.Curve.IsOnCurve(public.X, public.Y) {
			return nil, ErrInvalid
		}
		return func(message, signature []byte) bool {
			digest := sha256.Sum256(message)
			return ecdsa.VerifyASN1(public, digest[:], signature)
		}, nil
	case -257:
		n, okN := key[int64(-1)].([]byte)
		e, okE := key[int64(-2)].([]byte)
		if !okN || !okE || len(n) < 256 {
			return nil, ErrInvalid
		}
		public := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
		return func(message, signature []byte) bool {
			digest := sha256.Sum256(message)
			return rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], signature) == nil
		}, nil
	case -8:
		x, ok := key[int64(-2)].([]byte)
		if !ok || len(x) != ed25519.PublicKeySize {
			return nil, ErrInvalid
		}
		return func(message, signature []byte) bool {
			return ed25519.Verify(ed25519.PublicKey(x), message, signature)
		}, nil
	}

	return nil, fmt.Errorf("%w: unsupported key algorithm %d", ErrInvalid, algorithm)
}

func readCBOR(data []byte) (any, []byte, error) {
	if len(data) == 0 {
		return nil, nil, ErrInvalid
	}
	major, info := data[0]>>5, data[0]&0x1f
	data = data[1:]

	length, data, err := cborLength(info, data)
	if err != nil {
		return nil, nil, err
	}

	switch major {
	case 0:
		return int64(length), data, nil
	case 1:
		return -1 - int64(length), data, nil
	case 2, 3:
		if uint64(len(data)) < length {
			return nil, nil, ErrInvalid
		}
		value := bytes.Clone(data[:length])
		if major == 3 {
			return string(value), data[length:], nil
		}
		return value, data[length:], nil
	case 4:
		if length > 1024 {
			return nil, nil, ErrInvalid
		}
		items := make([]any, 0, length)
		for range length {
			var item any
			if item, data, err = readCBOR(data); err != nil {
				return nil, nil, err
			}
			items = append(items, item)
		}
		return items, data, nil
	case 5:
		if length > 1024 {
			return nil, nil, ErrInvalid
		}
		entries := make(map[any]any, length)
		for range length {
			var key, value any
			if key, data, err = readCBOR(data); err != nil {
				return nil, nil, err
			}
			if value, data, err = readCBOR(data); err != nil {
				return nil, nil, err
			}
			if _, hashable := key.([]byte); hashable {
				return nil, nil, ErrInvalid
			}
			entries[key] = value
		}
		return entries, data, nil
	case 7:
		switch info {
		case 20:
			return false, data, nil
		case 21:
			return true, data, nil
		case 22, 23:
			return nil, data, nil
		}
	}

	return nil, nil, ErrInvalid
}

func cborLength(info byte, data []byte) (uint64, []byte, error) {
	switch {
	case info < 24:
		return uint64(info), data, nil
	case info == 24 && len(data) >= 1:
		return uint64(data[0]), data[1:], nil
	case info == 25 && len(data) >= 2:
		return uint64(binary.BigEndian.Uint16(data)), data[2:], nil
	case info == 26 && len(data) >= 4:
		return uint64(binary.BigEndian.Uint32(data)), data[4:], nil
	case info == 27 && len(data) >= 8:
		return binary.BigEndian.Uint64(data), data[8:], nil
	}

	return 0, nil, ErrInvalid
}
