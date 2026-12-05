package feature_test

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"go.laravel.com/auth/social"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/mailtest"
	"go.laravel.com/model"
	"go.laravel.com/webtest"

	"app/actions"
	"app/database/factories"
	"app/factors"
	"app/mails"
	"app/models"
	"app/tests"
)

var signInCodeSubject = regexp.MustCompile(`\A(\d{6}) is your Noria CRM sign-in code\z`)

func TestAnEmailedCodeSignsAPersonIn(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	emails := mailtest.New(client)

	code := sendCode(t, client, emails, strings.ToUpper(user.Email))
	assertQueuedWhere(t, emails, func(email mail.QueuedEmail) bool {
		return email.HasTo(user.Email) && email.Subject == code+" is your Noria CRM sign-in code"
	})

	client.Get("/login/code?email="+url.QueryEscape(user.Email)).
		AssertInertia("auth/Code").
		AssertProp("email", user.Email)

	client.Post("/login/code/verify", url.Values{"email": {user.Email}, "code": {code}}).
		AssertRedirect("/workspaces").
		AssertAuthenticatedAs(&user)
}

func TestACodeWorksOnce(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	emails := mailtest.New(client)
	code := sendCode(t, client, emails, user.Email)
	attempt := url.Values{"email": {user.Email}, "code": {code}}

	client.NewBrowser().Post("/login/code/verify", attempt).AssertAuthenticated()

	client.NewBrowser().Post("/login/code/verify", attempt).
		AssertInvalid("code").
		AssertGuest()
}

func TestFiveWrongCodesLockOutEvenTheRightOne(t *testing.T) {
	client := tests.New(t)
	user := client.Create(factories.User)
	emails := mailtest.New(client)
	code := sendCode(t, client, emails, user.Email)
	wrong := "000000"
	if code == "000000" {
		wrong = "111111"
	}

	for range 5 {
		client.NewBrowser().Post("/login/code/verify", url.Values{"email": {user.Email}, "code": {wrong}}).
			AssertInvalid("code")
	}

	client.NewBrowser().Post("/login/code/verify", url.Values{"email": {user.Email}, "code": {code}}).
		AssertInvalid("code").
		AssertGuest()
}

func TestCodesCannotBeAskedForEndlessly(t *testing.T) {
	client := tests.New(t)
	mailtest.New(client)

	for range 3 {
		client.NewBrowser().Post("/login/code", url.Values{"email": {"someone@example.com"}}).
			AssertRedirectContains("/login/code?email=")
	}

	client.NewBrowser().Post("/login/code", url.Values{"email": {"someone@example.com"}}).
		AssertInvalid("email")
}

func TestANewEmailConfirmedByCodeSetsUpAWorkspaceWithoutAPassword(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	code := sendCode(t, client, emails, "wanjiku@example.com")

	client.Post("/login/code/verify", url.Values{"email": {"wanjiku@example.com"}, "code": {code}}).
		AssertRedirect("/register").
		AssertGuest()

	client.Get("/register").
		AssertInertia("auth/Register").
		AssertProp("email", "wanjiku@example.com")

	client.Post("/register", url.Values{
		"name":      {"Wanjiku Kamau"},
		"workspace": {"Noria Technologies"},
		"currency":  {"KES"},
	}).
		AssertRedirect("/").
		AssertAuthenticated()

	user := userWithEmail(t, client, "wanjiku@example.com")
	if user.Password != nil {
		t.Error("the new user has a password")
	}
	if user.EmailVerifiedAt == nil {
		t.Error("the new user's email is not verified")
	}
}

func TestFinishingSignUpNeedsAConfirmedEmail(t *testing.T) {
	client := tests.New(t)

	client.Post("/register", url.Values{"name": {"Mallory"}, "workspace": {"Mallory Ltd"}, "currency": {"KES"}}).
		AssertRedirect("/register").
		AssertGuest()

	client.AssertDatabaseCount("users", 0)
}

func TestConfirmingAnUnverifiedAddressClearsThePasswordSomeoneElseChose(t *testing.T) {
	client := tests.New(t)
	squatted := client.Create(factories.User)
	if err := model.Update(client.Context(), &squatted, db.Values{"email_verified_at": nil}); err != nil {
		t.Fatal(err)
	}
	emails := mailtest.New(client)
	code := sendCode(t, client, emails, squatted.Email)

	client.Post("/login/code/verify", url.Values{"email": {squatted.Email}, "code": {code}}).
		AssertAuthenticatedAs(&squatted)

	owner := findUser(t, client, squatted)
	if owner.Password != nil {
		t.Error("the squatter's password survived")
	}
	if owner.EmailVerifiedAt == nil {
		t.Error("the confirmed email is not verified")
	}
}

func TestTheSignInPageOffersOnlyTheProvidersThatAreConfigured(t *testing.T) {
	tests.New(t).Get("/login").
		AssertInertia("auth/Login").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("providers", 0)
		})

	withGoogle(t).Get("/login").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("providers", 1)
		}).
		AssertProp("providers.0.name", "google").
		AssertProp("providers.0.label", "Google")
}

func TestGoogleSignsInThePersonWithThatVerifiedEmailAndLinksThem(t *testing.T) {
	client := withGoogle(t)
	user := client.Create(factories.User)
	profile := &social.Profile{ID: "google-123", Name: "Wanjiku", Email: user.Email, EmailVerified: true}
	google := client.FakeSocial(social.Google, profile)

	google.Get("/auth/google/redirect").AssertRedirect("https://social.fake/google/authorize")

	google.Get("/auth/google/callback").
		AssertRedirect("/workspaces").
		AssertAuthenticatedAs(&user)

	identity := identityWhere(t, client, "subject", "google-123")
	if identity.UserID != user.ID {
		t.Errorf("the identity belongs to %s, want %s", identity.UserID, user.ID)
	}
	if identity.Provider != "google" {
		t.Errorf("the identity's provider is %q, want google", identity.Provider)
	}

	client.NewBrowser().FakeSocial(social.Google, profile).
		Get("/auth/google/callback").
		AssertAuthenticatedAs(&user)
	client.AssertDatabaseCount("user_identities", 1)
}

func TestALinkedGoogleAccountSignsInAfterItsEmailChanges(t *testing.T) {
	client := withGoogle(t)
	user := client.Create(factories.User)

	client.NewBrowser().
		FakeSocial(social.Google, &social.Profile{ID: "google-123", Email: user.Email, EmailVerified: true}).
		Get("/auth/google/callback").
		AssertAuthenticatedAs(&user)

	client.NewBrowser().
		FakeSocial(social.Google, &social.Profile{ID: "google-123", Email: "renamed@example.com", EmailVerified: true}).
		Get("/auth/google/callback").
		AssertAuthenticatedAs(&user)
}

func TestANewGoogleUserFinishesSignUpWithTheirNameFilledIn(t *testing.T) {
	client := withGoogle(t)
	google := client.FakeSocial(social.Google, &social.Profile{
		ID:            "google-456",
		Name:          "Baraka Otieno",
		Email:         "Baraka@Example.com",
		EmailVerified: true,
	})

	google.Get("/auth/google/callback").
		AssertRedirect("/register").
		AssertGuest()

	client.Get("/register").
		AssertProp("email", "baraka@example.com").
		AssertProp("name", "Baraka Otieno").
		AssertProp("provider", "Google")

	client.Post("/register", url.Values{
		"name":      {"Baraka Otieno"},
		"workspace": {"Otieno Traders"},
		"currency":  {"KES"},
	}).AssertRedirect("/")

	user := userWithEmail(t, client, "baraka@example.com")
	identity := identityWhere(t, client, "user_id", user.ID)
	if identity.Subject != "google-456" {
		t.Errorf("the identity's subject is %q, want google-456", identity.Subject)
	}
}

func TestGoogleWithoutAVerifiedEmailIsSentBackToSignIn(t *testing.T) {
	client := withGoogle(t)
	user := client.Create(factories.User)
	google := client.FakeSocial(social.Google, &social.Profile{ID: "google-789", Email: user.Email})

	google.Get("/auth/google/callback").
		AssertRedirect("/login").
		AssertGuest()

	client.AssertDatabaseCount("user_identities", 0)
}

func TestCancellingAtGoogleReturnsToSignIn(t *testing.T) {
	client := withGoogle(t)

	client.FakeSocialDenied(social.Google).
		Get("/auth/google/callback").
		AssertRedirect("/login").
		AssertGuest()
}

func TestProvidersOutsideTheListAreNotFound(t *testing.T) {
	client := withGoogle(t)

	client.Get("/auth/github/redirect").AssertNotFound()
	client.Get("/auth/github/callback").AssertNotFound()
}

func TestASignedInPersonLinksAndUnlinksGoogleFromTheirAccount(t *testing.T) {
	client := withGoogle(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	account := tests.Path(workspace, "/account")
	signedIn := client.ActingAs(&owner).
		FakeSocial(social.Google, &social.Profile{ID: "google-321", Email: "personal@gmail.com", EmailVerified: true})

	signedIn.Get("/auth/google/redirect?to=" + account)

	signedIn.Get("/auth/google/callback").AssertRedirect(account)

	client.NewBrowser().ActingAs(&owner).Get(account).
		AssertInertia("account/Show").
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("identities", 1)
		}).
		AssertProp("identities.0.email", "personal@gmail.com").
		AssertProp("has_password", true)

	identity := identityWhere(t, client, "user_id", owner.ID)

	client.NewBrowser().ActingAs(&owner).From(account).
		Delete(fmt.Sprintf("%s/identities/%s", account, identity.ID)).
		AssertRedirectBack()

	client.AssertDatabaseCount("user_identities", 0)
}

func TestAGoogleAccountLinkedToSomeoneElseIsNotMoved(t *testing.T) {
	client := withGoogle(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other := client.Create(factories.User)
	profile := &social.Profile{ID: "google-999", Email: other.Email, EmailVerified: true}

	client.NewBrowser().FakeSocial(social.Google, profile).
		Get("/auth/google/callback").
		AssertAuthenticatedAs(&other)

	client.NewBrowser().ActingAs(&owner).FakeSocial(social.Google, profile).
		Get("/auth/google/callback").
		AssertRedirect("/workspaces")

	identity := identityWhere(t, client, "subject", "google-999")
	if identity.UserID != other.ID {
		t.Errorf("the identity moved to %s, want it kept by %s", identity.UserID, other.ID)
	}

	client.NewBrowser().ActingAs(&owner).Get(tests.Path(workspace, "/account")).
		AssertInertiaMatches(func(props *webtest.JSON) {
			props.Count("identities", 0)
		})
}

func TestAPasswordIsOptionalAndCanBeSetChangedAndRemoved(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	if err := model.Update(client.Context(), &owner, db.Values{"password": nil}); err != nil {
		t.Fatal(err)
	}
	account := tests.Path(workspace, "/account")
	password := tests.Path(workspace, "/account/password")

	client.NewBrowser().ActingAs(&owner).From(account).
		Put(password, url.Values{
			"password": {"first-long-passphrase"},
		}).
		AssertRedirectBack()
	assertQueuedSubject(t, emails, "Your Noria CRM password was set")

	signInWithPassword(t, client, emails, owner, "first-long-passphrase")

	owner = findUser(t, client, owner)

	client.NewBrowser().ActingAs(&owner).From(account).
		Put(password, url.Values{
			"password": {"second-long-passphrase"},
		}).
		AssertInvalid("current_password")

	client.NewBrowser().ActingAs(&owner).From(account).
		Put(password, url.Values{
			"current_password": {"first-long-passphrase"},
			"password":         {"second-long-passphrase"},
		}).
		AssertRedirectBack()

	owner = findUser(t, client, owner)

	deleteForm(client.NewBrowser().ActingAs(&owner).From(account), password, url.Values{"current_password": {"wrong-passphrase"}}).
		AssertInvalid("current_password")

	deleteForm(client.NewBrowser().ActingAs(&owner).From(account), password, url.Values{"current_password": {"second-long-passphrase"}}).
		AssertRedirectBack()
	assertQueuedSubject(t, emails, "Your Noria CRM password was removed")

	if findUser(t, client, owner).Password != nil {
		t.Error("the password was not removed")
	}

	client.NewBrowser().Post("/login", url.Values{"email": {owner.Email}, "password": {"second-long-passphrase"}}).
		AssertGuest()
}

func TestAnInvitedPersonJoinsWithoutAPassword(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, "amina@example.com", models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}

	client.Post("/invitations/"+token, url.Values{"name": {"Amina"}}).
		AssertRedirect(tests.Path(workspace, "")).
		AssertAuthenticated()

	if userWithEmail(t, client, "amina@example.com").Password != nil {
		t.Error("the invited person has a password")
	}
}

func TestOpeningAnInvitationSignedOutReturnsThereAfterSignIn(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	invitee := client.Create(factories.User)
	_, token, err := actions.Invite(client.Context(), workspace.ID, owner.ID, invitee.Email, models.RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	emails := mailtest.New(client)

	client.Get("/invitations/" + token)

	client.Post("/login/code", url.Values{"email": {invitee.Email}})
	codes := signInCodes(emails)
	if len(codes) == 0 {
		t.Fatal("no sign-in code email was queued")
	}

	client.Post("/login/code/verify", url.Values{"email": {invitee.Email}, "code": {codes[0]}}).
		AssertRedirect("/invitations/" + token)
}

func withGoogle(t *testing.T) *laraveltest.Client {
	return tests.New(t, laraveltest.Env(map[string]string{
		"GOOGLE_CLIENT_ID":     "client-id",
		"GOOGLE_CLIENT_SECRET": "client-secret",
	}))
}

func sendCode(t *testing.T, client *laraveltest.Client, emails *mailtest.Fake, email string) string {
	t.Helper()

	client.NewBrowser().Post("/login/code", url.Values{"email": {email}}).
		AssertRedirectContains("/login/code?email=")

	codes := signInCodes(emails)
	if len(codes) == 0 {
		t.Fatal("no sign-in code email was queued")
	}

	return codes[len(codes)-1]
}

func signInWithPassword(t *testing.T, client *laraveltest.Client, emails *mailtest.Fake, user models.User, password string) (*laraveltest.Client, *webtest.Response) {
	t.Helper()

	browser := client.NewBrowser()
	sent := len(signInCodes(emails))
	browser.Post("/login", url.Values{"email": {user.Email}, "password": {password}}).AssertRedirect("/login/two-factor").AssertGuest()
	codes := signInCodes(emails)
	if len(codes) != sent+1 {
		t.Fatalf("signing in with a password queued %d codes, want 1", len(codes)-sent)
	}

	return browser, browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"email_code": {codes[len(codes)-1]}}).
		AssertAuthenticatedAs(&user)
}

func signInCodes(emails *mailtest.Fake) []string {
	var codes []string
	for _, email := range emails.QueuedEmails() {
		if match := signInCodeSubject.FindStringSubmatch(email.Subject); match != nil {
			codes = append(codes, match[1])
		}
	}

	return codes
}

func assertQueuedWhere(t *testing.T, emails *mailtest.Fake, match func(email mail.QueuedEmail) bool) {
	t.Helper()

	if slices.ContainsFunc(emails.QueuedEmails(), match) {
		return
	}
	t.Error("no queued email matches")
}

func assertQueuedSubject(t *testing.T, emails *mailtest.Fake, subject string) {
	t.Helper()

	assertQueuedWhere(t, emails, func(email mail.QueuedEmail) bool {
		return email.Subject == subject
	})
}

func deleteForm(client *laraveltest.Client, path string, form url.Values) *webtest.Response {
	request := httptest.NewRequest(http.MethodDelete, path, strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	return client.Do(request)
}

func userWithEmail(t *testing.T, client *laraveltest.Client, email string) models.User {
	t.Helper()

	user, err := model.Query[models.User]().WhereEq("email", email).First(client.Context())
	if err != nil {
		t.Fatal(err)
	}

	return user
}

func findUser(t *testing.T, client *laraveltest.Client, user models.User) models.User {
	t.Helper()

	found, err := model.Find[models.User](client.Context(), user.ID)
	if err != nil {
		t.Fatal(err)
	}

	return found
}

func identityWhere(t *testing.T, client *laraveltest.Client, column string, value any) models.UserIdentity {
	t.Helper()

	identity, err := model.Query[models.UserIdentity]().WhereEq(column, value).First(client.Context())
	if err != nil {
		t.Fatal(err)
	}

	return identity
}

func enableTwoFactor(t *testing.T, client *laraveltest.Client, user models.User, workspace models.Workspace) (models.User, []string) {
	t.Helper()
	account := tests.Path(workspace, "/account")

	client.NewBrowser().ActingAs(&user).From(account).Post(tests.Path(workspace, "/account/two-factor"), nil).AssertRedirectBack()
	pending := findUser(t, client, user)
	if pending.TwoFactorSecret == nil || pending.TwoFactorConfirmedAt != nil {
		t.Fatal("setting up should store an unconfirmed secret")
	}

	code, err := factors.Code(pending.TwoFactorSecret.Value, factors.Step(client.Now()))
	if err != nil {
		t.Fatal(err)
	}
	client.NewBrowser().ActingAs(&user).From(account).Put(tests.Path(workspace, "/account/two-factor"), url.Values{"code": {"000000"}}).
		AssertInvalid("code")
	client.NewBrowser().ActingAs(&user).From(account).Put(tests.Path(workspace, "/account/two-factor"), url.Values{"code": {code}}).
		AssertRedirectBack()

	confirmed := findUser(t, client, user)
	if !confirmed.HasTwoFactor() || len(confirmed.TwoFactorRecoveryCodes.Value) != 10 {
		t.Fatal("confirming should turn two-factor on with ten recovery codes")
	}

	return confirmed, confirmed.TwoFactorRecoveryCodes.Value
}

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

func TestTwoFactorAsksForACodeAfterThePassword(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	owner, _ = enableTwoFactor(t, client, owner, workspace)

	browser := client.NewBrowser()
	browser.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor")
	browser.Get("/workspaces").AssertRedirect("/login")

	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"code": {"123456"}}).AssertInvalid("code")

	client.Travel(31 * time.Second)
	code, _ := factors.Code(owner.TwoFactorSecret.Value, factors.Step(client.Now()))
	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"code": {code}}).AssertAuthenticatedAs(&owner)

	second := client.NewBrowser()
	second.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor")
	second.From("/login/two-factor").Post("/login/two-factor", url.Values{"code": {code}}).AssertInvalid("code")
}

func TestARecoveryCodeSignsInOnce(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	owner, codes := enableTwoFactor(t, client, owner, workspace)

	first := client.NewBrowser()
	first.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}})
	first.From("/login/two-factor").Post("/login/two-factor", url.Values{"recovery_code": {codes[0]}}).AssertAuthenticatedAs(&owner)

	again := client.NewBrowser()
	again.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}})
	again.From("/login/two-factor").Post("/login/two-factor", url.Values{"recovery_code": {codes[0]}}).AssertInvalid("recovery_code")

	if left := findUser(t, client, owner).TwoFactorRecoveryCodes.Value; len(left) != 9 {
		t.Errorf("%d recovery codes left, want 9", len(left))
	}
}

func TestTurningTwoFactorOffNeedsACurrentCode(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	owner, _ = enableTwoFactor(t, client, owner, workspace)
	account := tests.Path(workspace, "/account")

	client.NewBrowser().ActingAs(&owner).From(account).Delete(tests.Path(workspace, "/account/two-factor")).AssertInvalid("code")

	client.Travel(31 * time.Second)
	code, _ := factors.Code(owner.TwoFactorSecret.Value, factors.Step(client.Now()))
	client.NewBrowser().ActingAs(&owner).From(account).
		DeleteJSON(tests.Path(workspace, "/account/two-factor"), map[string]string{"code": code}).
		AssertRedirectBack()

	if findUser(t, client, owner).HasTwoFactor() {
		t.Error("two-factor should be off")
	}
}

type passkeyChallenge struct {
	Challenge string `json:"challenge"`
}

func TestAPasskeyIsAddedThenSignsInWithoutAPassword(t *testing.T) {
	client := tests.New(t)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	party, err := factors.PartyFor(config.From(client.Context()).App.URL)
	if err != nil {
		t.Fatal(err)
	}
	device := tests.NewAuthenticator(t, party)

	account := client.NewBrowser().ActingAs(&owner)
	challenge := account.PostJSON("/account/passkeys/options", nil).AssertOK().JSON[passkeyChallenge]().Challenge
	registration := device.Register(challenge)
	added := url.Values{"name": {"Laptop"}, "client_data_json": {registration.ClientDataJSON}, "attestation_object": {registration.AttestationObject}}
	account.From("/account").Post("/account/passkeys", added).AssertRedirectBack().AssertValid()
	account.From("/account").Post("/account/passkeys", added).AssertInvalid("name")
	client.AssertDatabaseCount("passkeys", 1)

	guest := client.NewBrowser()
	signIn := guest.PostJSON("/login/passkey/options", nil).AssertOK().JSON[passkeyChallenge]().Challenge
	assertion := device.Assert(signIn)
	guest.PostJSON("/login/passkey", assertion).AssertOK().AssertAuthenticatedAs(&owner)

	stored, err := model.Query[models.Passkey]().WhereEq("user_id", owner.ID).First(client.Context())
	if err != nil {
		t.Fatal(err)
	}
	if stored.SignCount != 1 || stored.LastUsedAt == nil {
		t.Errorf("sign count = %d, last used = %v", stored.SignCount, stored.LastUsedAt)
	}

	replay := client.NewBrowser()
	replay.PostJSON("/login/passkey/options", nil).AssertOK()
	replay.PostJSON("/login/passkey", assertion).AssertInvalid("passkey").AssertGuest()

	stranger := tests.NewAuthenticator(t, party)
	unknown := client.NewBrowser()
	unknownChallenge := unknown.PostJSON("/login/passkey/options", nil).JSON[passkeyChallenge]().Challenge
	unknown.PostJSON("/login/passkey", stranger.Assert(unknownChallenge)).AssertInvalid("passkey").AssertGuest()
}

func TestAPasskeyIsRemovedOnlyByItsOwner(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	other := tests.MemberOf(t, client, workspace, models.RoleAdmin)
	passkey := models.Passkey{UserID: owner.ID, Name: "Phone", CredentialID: "credential", PublicKey: "key", Algorithm: -7}
	if err := model.Create(client.Context(), &passkey); err != nil {
		t.Fatal(err)
	}

	client.NewBrowser().ActingAs(&other).Delete("/account/passkeys/" + passkey.ID.String()).AssertNotFound()
	client.AssertDatabaseCount("passkeys", 1)

	client.NewBrowser().ActingAs(&owner).From("/account").Delete("/account/passkeys/" + passkey.ID.String()).AssertRedirectBack()
	client.AssertDatabaseCount("passkeys", 0)
}

func TestSigningOutADeviceEndsItsSessionAndItsRememberedSignIn(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"SESSION_DRIVER": "database"}))
	emails := mailtest.New(client)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	stranger, _ := tests.OwnerWithWorkspace(t, client, "Other")
	signIn := func(user models.User) (*laraveltest.Client, string) {
		device, _ := signInWithPassword(t, client, emails, user, "password")

		return device, device.Get("/account").AssertOK().Request.Session().ID()
	}
	laptop, laptopSession := signIn(owner)
	phone, phoneSession := signIn(owner)
	tablet, _ := signIn(owner)
	_, strangerSession := signIn(stranger)

	laptop.Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Count("security.sessions", 3)
	})

	laptop.From("/account").Delete("/account/sessions/" + laptopSession).AssertInvalid("session")
	laptop.From("/account").Delete("/account/sessions/" + strangerSession).AssertRedirectBack()
	client.AssertDatabaseHas("sessions", db.Values{"id": strangerSession})

	laptop.From("/account").Delete("/account/sessions/" + phoneSession).AssertRedirectBack()
	phone.Get("/workspaces").AssertRedirect("/login")
	tablet.Get("/workspaces").AssertOK()

	laptop.From("/account").Delete("/account/sessions").AssertRedirectBack()
	tablet.Get("/workspaces").AssertRedirect("/login")
	laptop.Get("/workspaces").AssertOK()
}

func TestNewRecoveryCodesReplaceTheOldOnes(t *testing.T) {
	client := tests.New(t)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	owner, old := enableTwoFactor(t, client, owner, workspace)

	client.NewBrowser().ActingAs(&owner).From("/account").Post("/account/recovery-codes", nil).AssertInvalid("code")
	client.NewBrowser().ActingAs(&owner).From("/account").Post("/account/recovery-codes", url.Values{"code": {"000000"}}).AssertInvalid("code")
	client.Travel(31 * time.Second)
	current, _ := factors.Code(owner.TwoFactorSecret.Value, factors.Step(client.Now()))
	client.NewBrowser().ActingAs(&owner).From("/account").Post("/account/recovery-codes", url.Values{"code": {current}}).
		AssertRedirectBack().AssertValid()

	fresh := findUser(t, client, owner).TwoFactorRecoveryCodes.Value
	if len(fresh) != 10 || slices.Contains(fresh, old[0]) {
		t.Fatalf("recovery codes after renewal = %v", fresh)
	}

	browser := client.NewBrowser()
	browser.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}})
	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"recovery_code": {old[0]}}).AssertInvalid("recovery_code")
}

func TestSigningOutEndsTheSessionAndTheRememberedSignIn(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")

	browser, signedIn := signInWithPassword(t, client, emails, owner, "password")
	remembered := signedIn.AssertCookiePresent("remember_web").Cookie("remember_web")

	browser.Post("/logout", nil).AssertRedirect("/login").AssertGuest()
	browser.Get("/workspaces").AssertRedirect("/login")

	stolen := client.NewBrowser().WithCookie(remembered.Name, remembered.Value)
	stolen.Get("/workspaces").AssertRedirect("/login")
}

func TestAPasswordAloneNeverSignsIn(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")

	browser := client.NewBrowser()
	browser.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor").AssertGuest()
	browser.Get("/workspaces").AssertRedirect("/login")
	browser.Get("/login/two-factor").AssertOK().AssertInertia("auth/TwoFactor").
		AssertProp("email_code", true).AssertProp("code_sent", true).AssertProp("has_code", false)
	code := signInCodes(emails)[0]

	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"email_code": {"000000"}}).AssertInvalid("email_code").AssertGuest()
	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"code": {code}}).AssertRedirect("/login")

	retry := client.NewBrowser()
	retry.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor")
	latest := signInCodes(emails)[1]
	retry.From("/login/two-factor").Post("/login/two-factor", url.Values{"email_code": {latest}}).AssertAuthenticatedAs(&owner)

	stale := client.NewBrowser()
	stale.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}})
	stale.From("/login/two-factor").Post("/login/two-factor", url.Values{"email_code": {latest}}).AssertInvalid("email_code").AssertGuest()

	client.NewBrowser().Post("/login/two-factor/email", nil).AssertRedirect("/login")
	client.NewBrowser().From("/login/code?email=x").Post("/login/two-factor", url.Values{"email_code": {latest}}).AssertRedirect("/login")
}

func TestAPasswordWithAPasskeyOffersThePasskeyOrAnEmailedCode(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")
	passkey := models.Passkey{UserID: owner.ID, Name: "Phone", CredentialID: "credential", PublicKey: "key", Algorithm: -7}
	if err := model.Create(client.Context(), &passkey); err != nil {
		t.Fatal(err)
	}

	browser := client.NewBrowser()
	browser.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor")
	if sent := len(signInCodes(emails)); sent != 0 {
		t.Fatalf("a person with a passkey was emailed %d codes before asking", sent)
	}
	browser.Get("/login/two-factor").AssertProp("has_passkeys", true).AssertProp("email_code", true).AssertProp("code_sent", false)

	browser.From("/login/two-factor").Post("/login/two-factor/email", nil).AssertRedirect("/login/two-factor")
	browser.From("/login/two-factor").Post("/login/two-factor/email", nil).AssertRedirect("/login/two-factor")
	browser.From("/login/two-factor").Post("/login/two-factor/email", nil).AssertRedirect("/login/two-factor")
	browser.From("/login/two-factor").Post("/login/two-factor/email", nil).AssertInvalid("email_code")

	codes := signInCodes(emails)
	browser.From("/login/two-factor").Post("/login/two-factor", url.Values{"email_code": {codes[len(codes)-1]}}).AssertAuthenticatedAs(&owner)
}

func TestAPasswordWithAnAuthenticatorAppNeedsTheAppNotAnEmail(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	owner, _ = enableTwoFactor(t, client, owner, workspace)

	browser := client.NewBrowser()
	browser.Post("/login", url.Values{"email": {owner.Email}, "password": {"password"}}).AssertRedirect("/login/two-factor")
	browser.Get("/login/two-factor").AssertProp("has_code", true).AssertProp("email_code", false)
	browser.From("/login/two-factor").Post("/login/two-factor/email", nil).AssertRedirect("/login")
	if sent := len(signInCodes(emails)); sent != 0 {
		t.Errorf("a person with an authenticator app was emailed %d codes", sent)
	}
}

func TestDeletingYourAccountRemovesYouFromEveryWorkspace(t *testing.T) {
	client := tests.New(t)
	emails := mailtest.New(client)
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	seller := tests.MemberOf(t, client, workspace, models.RoleMember)
	theirs := tests.Deal(t, client, workspace, seller, "Payroll", 1_000, nil)
	client.ActingAs(&owner).From("/account").DeleteJSON("/account", map[string]string{"confirm": "DELETE"}).
		AssertInvalidMessage("confirm", "You are the only owner of Acme. Hand it to someone or delete it first.")

	device, _ := signInWithPassword(t, client, emails, seller, "password")
	passkey := models.Passkey{UserID: seller.ID, Name: "Phone", CredentialID: "credential", PublicKey: "key", Algorithm: -7}
	if err := model.Create(client.Context(), &passkey); err != nil {
		t.Fatal(err)
	}
	device.From("/account").DeleteJSON("/account", map[string]string{"confirm": "delete"}).AssertInvalid("confirm")
	device.WithoutRedirects().From("/account").DeleteJSON("/account", map[string]string{"confirm": "DELETE"}).AssertRedirect("/login")
	device.Get("/workspaces").AssertRedirect("/login")
	emails.AssertQueued(func(m mails.AccountDeletedEmail, email mail.QueuedEmail) bool { return email.HasTo(seller.Email) })

	retired := findUser(t, client, seller)
	if retired.RetiredAt == nil || retired.Name != "Deleted user" || strings.Contains(retired.Email, seller.Email) || retired.Password != nil {
		t.Fatalf("the retired account still holds %q <%s>", retired.Name, retired.Email)
	}
	client.AssertDatabaseCount("passkeys", 0)
	handed := tests.Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		return model.Find[models.Deal](ctx, theirs.ID)
	})
	if handed.OwnerID != owner.ID {
		t.Errorf("their deal belongs to %s, want the owner", handed.OwnerID)
	}
	client.ActingAs(&owner).Get("/settings/workspace").AssertInertiaMatches(func(props *webtest.JSON) { props.Count("members", 1) })

	client.NewBrowser().Post("/login", url.Values{"email": {seller.Email}, "password": {"password"}}).AssertGuest()
	code := sendCode(t, client, emails, seller.Email)
	client.NewBrowser().From("/login/code").Post("/login/code/verify", url.Values{"email": {seller.Email}, "code": {code}}).
		AssertRedirectContains("/register").AssertGuest()
}

func TestAPhoneNumberIsKeptInInternationalFormat(t *testing.T) {
	client := tests.New(t)
	owner, _ := tests.OwnerWithWorkspace(t, client, "Acme")

	client.ActingAs(&owner).From("/account").PutJSON("/account", map[string]string{"name": owner.Name, "phone": "0712 345 678"}).
		AssertInvalid("phone")
	client.ActingAs(&owner).From("/account").PutJSON("/account", map[string]string{"name": owner.Name, "phone": "+254 (712) 345-678"}).
		AssertRedirect("/account")
	client.AssertDatabaseHas("users", db.Values{"id": owner.ID, "phone": "+254712345678"})
	client.ActingAs(&owner).Get("/account").AssertInertiaMatches(func(props *webtest.JSON) {
		props.Equals("account.phone", "+254712345678")
	})

	owner = findUser(t, client, owner)
	client.ActingAs(&owner).From("/account").PutJSON("/account", map[string]any{"name": owner.Name, "phone": nil}).AssertRedirect("/account")
	client.AssertDatabaseHas("users", db.Values{"id": owner.ID, "phone": nil})
}

func TestAProfilePhotoIsSeenOnlyByTheWorkspaceAndGoesWithTheAccount(t *testing.T) {
	client := tests.New(t, laraveltest.FakeDisk())
	owner, workspace := tests.OwnerWithWorkspace(t, client, "Acme")
	colleague := tests.MemberOf(t, client, workspace, models.RoleMember)
	_, other := tests.OwnerWithWorkspace(t, client, "Globex")
	stranger := tests.MemberOf(t, client, other, models.RoleOwner)

	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	client.ActingAs(&owner).From("/account").Upload("/account/avatar", nil, webtest.File{
		Field: "photo", Name: "me.txt", Content: []byte("not an image"),
	}).AssertInvalid("photo")
	client.ActingAs(&owner).From("/account").Upload("/account/avatar", nil, webtest.File{
		Field: "photo", Name: "me.png", Content: photo.Bytes(),
	}).AssertRedirectBack()

	saved := findUser(t, client, owner)
	if saved.AvatarPath == nil {
		t.Fatal("the photo was not saved")
	}
	photoURL := "/avatars/" + owner.ID.String()
	client.ActingAs(&owner).Get(photoURL).AssertOK()
	client.ActingAs(&colleague).Get(photoURL).AssertOK()
	client.ActingAs(&stranger).Get(photoURL).AssertNotFound()

	client.ActingAs(&owner).From("/account").Delete("/account/avatar").AssertRedirectBack()
	if findUser(t, client, owner).AvatarPath != nil {
		t.Error("the photo was not removed")
	}
	client.ActingAs(&colleague).Get(photoURL).AssertNotFound()

	client.ActingAs(&colleague).From("/account").Upload("/account/avatar", nil, webtest.File{
		Field: "photo", Name: "me.png", Content: photo.Bytes(),
	}).AssertRedirectBack()
	client.ActingAs(&colleague).From("/account").DeleteJSON("/account", map[string]string{"confirm": "DELETE"})
	if gone := findUser(t, client, colleague); gone.RetiredAt == nil || gone.AvatarPath != nil {
		t.Errorf("a deleted account kept its photo: %+v", gone)
	}
}
