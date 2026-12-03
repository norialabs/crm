package sso

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"

	"go.laravel.com/httpclient"
)

type Provider struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
}

var ErrRejected = errors.New("the identity provider's answer could not be trusted")

func Discover(ctx context.Context, issuer string) (Provider, error) {
	provider, err := httpclient.Timeout(10 * time.Second).
		GetJSON[Provider](ctx, strings.TrimRight(issuer, "/")+"/.well-known/openid-configuration")
	if err != nil {
		return provider, fmt.Errorf("discover %s: %w", issuer, err)
	}
	if strings.TrimRight(provider.Issuer, "/") != strings.TrimRight(issuer, "/") || provider.AuthorizationEndpoint == "" ||
		provider.TokenEndpoint == "" || provider.JWKSURI == "" {
		return provider, fmt.Errorf("%w: discovery for %s is incomplete or names another issuer", ErrRejected, issuer)
	}

	return provider, nil
}

type Attempt struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
	Issuer   string `json:"issuer"`
}

func Begin(issuer string) Attempt {
	return Attempt{State: random(), Nonce: random(), Verifier: random() + random(), Issuer: issuer}
}

func (a Attempt) AuthorizationURL(provider Provider, clientID, redirect, loginHint string) string {
	challenge := sha256.Sum256([]byte(a.Verifier))
	query := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirect},
		"scope":                 {"openid email profile"},
		"state":                 {a.State},
		"nonce":                 {a.Nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}
	if loginHint != "" {
		query.Set("login_hint", loginHint)
	}

	separator := "?"
	if strings.Contains(provider.AuthorizationEndpoint, "?") {
		separator = "&"
	}

	return provider.AuthorizationEndpoint + separator + query.Encode()
}

type Identity struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified *bool  `json:"email_verified"`
	Name          string `json:"name"`
	GivenName     string `json:"given_name"`
	FamilyName    string `json:"family_name"`
}

func (i Identity) DisplayName() string {
	if i.Name != "" {
		return i.Name
	}
	if full := strings.TrimSpace(i.GivenName + " " + i.FamilyName); full != "" {
		return full
	}

	return strings.Split(i.Email, "@")[0]
}

func Finish(ctx context.Context, provider Provider, attempt Attempt, clientID, clientSecret, redirect, code string, now time.Time) (Identity, error) {
	response, err := httpclient.Timeout(10*time.Second).
		AcceptJSON().
		Form(url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {redirect},
			"client_id":     {clientID},
			"client_secret": {clientSecret},
			"code_verifier": {attempt.Verifier},
		}).
		Post(ctx, provider.TokenEndpoint)
	if err != nil {
		return Identity{}, err
	}
	if !response.Successful() {
		return Identity{}, fmt.Errorf("%w: the token endpoint answered %d", ErrRejected, response.Status)
	}

	tokens, err := response.JSON[struct {
		IDToken string `json:"id_token"`
	}]()
	if err != nil || tokens.IDToken == "" {
		return Identity{}, fmt.Errorf("%w: no ID token came back", ErrRejected)
	}

	keys, err := httpclient.Timeout(10 * time.Second).GetJSON[KeySet](ctx, provider.JWKSURI)
	if err != nil {
		return Identity{}, err
	}

	return Verify(tokens.IDToken, keys, attempt.Issuer, clientID, attempt.Nonce, now)
}

type Key struct {
	KeyType string `json:"kty"`
	ID      string `json:"kid"`
	Use     string `json:"use"`
	N       string `json:"n"`
	E       string `json:"e"`
	Curve   string `json:"crv"`
	X       string `json:"x"`
	Y       string `json:"y"`
}

type KeySet struct {
	Keys []Key `json:"keys"`
}

type claims struct {
	Identity
	Issuer    string          `json:"iss"`
	Audience  json.RawMessage `json:"aud"`
	AZP       string          `json:"azp"`
	Expires   float64         `json:"exp"`
	NotBefore float64         `json:"nbf"`
	IssuedAt  float64         `json:"iat"`
	Nonce     string          `json:"nonce"`
}

func Verify(token string, keys KeySet, issuer, clientID, nonce string, now time.Time) (Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Identity{}, ErrRejected
	}

	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	if err := decodeSegment(parts[0], &header); err != nil {
		return Identity{}, ErrRejected
	}

	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Identity{}, ErrRejected
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))

	key, ok := findKey(keys, header.KeyID, header.Algorithm)
	if !ok || !verifySignature(key, header.Algorithm, digest[:], signature) {
		return Identity{}, fmt.Errorf("%w: the ID token's signature does not match the provider's keys", ErrRejected)
	}

	var body claims
	if err := decodeSegment(parts[1], &body); err != nil {
		return Identity{}, ErrRejected
	}

	skew := 2 * time.Minute
	switch {
	case strings.TrimRight(body.Issuer, "/") != strings.TrimRight(issuer, "/"):
		return Identity{}, fmt.Errorf("%w: the token names another issuer", ErrRejected)
	case !audienceIncludes(body.Audience, clientID):
		return Identity{}, fmt.Errorf("%w: the token was issued for another client", ErrRejected)
	case body.Expires == 0 || now.After(time.Unix(int64(body.Expires), 0).Add(skew)):
		return Identity{}, fmt.Errorf("%w: the token has expired", ErrRejected)
	case body.NotBefore != 0 && now.Add(skew).Before(time.Unix(int64(body.NotBefore), 0)):
		return Identity{}, fmt.Errorf("%w: the token is not valid yet", ErrRejected)
	case body.Nonce != nonce:
		return Identity{}, fmt.Errorf("%w: the token answers another sign-in", ErrRejected)
	case body.Email == "":
		return Identity{}, fmt.Errorf("%w: the provider did not share an email address", ErrRejected)
	case body.EmailVerified != nil && !*body.EmailVerified:
		return Identity{}, fmt.Errorf("%w: the provider has not verified this email address", ErrRejected)
	}

	body.Identity.Email = strings.ToLower(body.Identity.Email)

	return body.Identity, nil
}

func audienceIncludes(raw json.RawMessage, clientID string) bool {
	var single string
	if json.Unmarshal(raw, &single) == nil {
		return single == clientID
	}

	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return slices.Contains(many, clientID)
	}

	return false
}

func findKey(keys KeySet, id, algorithm string) (Key, bool) {
	wanted := map[string]string{"RS256": "RSA", "ES256": "EC"}[algorithm]
	if wanted == "" {
		return Key{}, false
	}

	for _, key := range keys.Keys {
		if key.KeyType == wanted && (id == "" || key.ID == id) && (key.Use == "" || key.Use == "sig") {
			return key, true
		}
	}

	return Key{}, false
}

func verifySignature(key Key, algorithm string, digest, signature []byte) bool {
	switch algorithm {
	case "RS256":
		n, errN := base64.RawURLEncoding.DecodeString(key.N)
		e, errE := base64.RawURLEncoding.DecodeString(key.E)
		if errN != nil || errE != nil || len(n) < 256 {
			return false
		}
		public := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}

		return rsa.VerifyPKCS1v15(public, crypto.SHA256, digest, signature) == nil
	case "ES256":
		x, errX := base64.RawURLEncoding.DecodeString(key.X)
		y, errY := base64.RawURLEncoding.DecodeString(key.Y)
		if errX != nil || errY != nil || key.Curve != "P-256" || len(signature) != 64 {
			return false
		}
		public := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !public.Curve.IsOnCurve(public.X, public.Y) {
			return false
		}

		return ecdsa.Verify(public, digest, new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:]))
	}

	return false
}

func decodeSegment(segment string, into any) error {
	raw, err := base64.RawURLEncoding.DecodeString(segment)
	if err != nil {
		return err
	}

	return json.Unmarshal(raw, into)
}

func random() string {
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)

	return base64.RawURLEncoding.EncodeToString(raw)
}
