package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
	"uuid"

	"go.laravel.com/auth"
	"go.laravel.com/auth/social"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/hash"
	"go.laravel.com/inertia"
	"go.laravel.com/model"
	"go.laravel.com/rate"
	"go.laravel.com/str"
	"go.laravel.com/urls"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/handlers/lookups"
	"app/models"
	"app/notifications"
	"app/tenancy"
)

const (
	codeMinutes      = 10
	pendingSignUpKey = "pending_sign_up"
	returnToKey      = "social_return_to"
)

type signInProvider struct {
	Name  social.Provider `json:"name"`
	Label string          `json:"label"`
}

var signInProviderList = []signInProvider{{Name: social.Google, Label: "Google"}}

type pendingSignUp struct {
	Email    string  `json:"email"`
	Name     *string `json:"name"`
	Provider *string `json:"provider"`
	Subject  *string `json:"subject"`
}

type Credentials struct {
	Email    string `json:"email" transform:"lowercase"`
	Password string `json:"password"`
}

func (f *Credentials) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email),
		rule.Field(&f.Password, rule.Required),
	)
}

type SignUp struct {
	Name      string `json:"name"`
	Workspace string `json:"workspace"`
	Currency  string `json:"currency" transform:"uppercase"`
}

func (f *SignUp) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Workspace, rule.Required, rule.Max(128)).Label("workspace name"),
		rule.Field(&f.Currency, rule.Required, lookups.Matches(`\A[A-Z]{3}\z`)),
	)
}

type CodeRequest struct {
	Email string `json:"email" transform:"lowercase"`
}

func (f *CodeRequest) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)),
	)
}

type CodeAttempt struct {
	Email string `json:"email" transform:"lowercase"`
	Code  string `json:"code"`
}

func (f *CodeAttempt) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email, rule.Max(256)),
		rule.Field(&f.Code, rule.Required, rule.Regex(`\A\d{6}\z`)).Label("code"),
	)
}

type CodeLink struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type ForgotPassword struct {
	Email string `json:"email" transform:"lowercase"`
}

func (f *ForgotPassword) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Email, rule.Required, rule.Email),
	)
}

type NewPasswordReset struct {
	Token    string `json:"token"`
	Email    string `json:"email" transform:"lowercase"`
	Password string `json:"password"`
}

func (f *NewPasswordReset) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Token, rule.Required),
		rule.Field(&f.Email, rule.Required, rule.Email),
		rule.Field(&f.Password, rule.Required, rule.Password, hash.Password, rule.Confirmed),
	)
}

type ResetLink struct {
	Email string `json:"email"`
}

type SocialReturn struct {
	To string `json:"to"`
}

type Profile struct {
	Name string `json:"name"`
}

func (Profile) Authorize(r *web.Request) error {
	return auth.Authenticated(r)
}

func (f *Profile) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
	)
}

type NewPassword struct {
	CurrentPassword *string `json:"current_password"`
	Password        string  `json:"password"`
}

func (NewPassword) Authorize(r *web.Request) error {
	return auth.Authenticated(r)
}

func (f *NewPassword) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Password, rule.Required, rule.Password, hash.Password, rule.Confirmed),
	)
}

type PasswordRemoval struct {
	CurrentPassword *string `json:"current_password"`
}

func (PasswordRemoval) Authorize(r *web.Request) error {
	return auth.Authenticated(r)
}

type linkedIdentity struct {
	ID       uuid.UUID `json:"id"`
	Provider string    `json:"provider"`
	Label    string    `json:"label"`
	Email    *string   `json:"email"`
}

func ShowLogin(r *web.Request) *web.Response {
	return inertia.Render("auth/Login", inertia.Props{"providers": signInProviders(r)})
}

func Login(r *web.Request) *web.Response {
	form, err := r.Validate[Credentials]()
	if err != nil {
		return web.Fail(err)
	}

	limit := rate.PerMinute(5)
	key := "login:" + form.Email + "|" + r.IP()

	if _, err := rate.Check(r, key, limit); err != nil {
		return web.Fail(err)
	}

	if err := auth.Attempt(r, form.Email, form.Password, true); err != nil {
		if err := rate.Hit(r, key, limit); err != nil {
			return web.Fail(err)
		}

		return web.Fail(err)
	}

	if err := rate.Clear(r, key); err != nil {
		return web.Fail(err)
	}

	return auth.RedirectIntendedRoute("home")
}

func ShowRegister(r *web.Request) *web.Response {
	props := inertia.Props{
		"currency":  "KES",
		"email":     nil,
		"name":      nil,
		"provider":  nil,
		"providers": signInProviders(r),
	}

	if pending, ok := r.Session().Value[pendingSignUp](pendingSignUpKey); ok {
		props["email"] = pending.Email
		props["name"] = pending.Name
		if pending.Provider != nil {
			props["provider"] = providerLabel(*pending.Provider)
		}
	}

	return inertia.Render("auth/Register", props)
}

func Register(r *web.Request) *web.Response {
	form, err := r.Validate[SignUp]()
	if err != nil {
		return web.Fail(err)
	}

	pending, ok := r.Session().Value[pendingSignUp](pendingSignUpKey)
	if !ok {
		return web.Redirect(urls.To(r, "/register"))
	}

	taken, err := model.Query[models.User]().WhereEq("email", pending.Email).Exists(r)
	if err != nil {
		return web.Fail(err)
	}
	if taken {
		r.Session().Forget(pendingSignUpKey)

		return web.Invalid("name", "This email already has an account. Sign in instead.")
	}

	now := date.Now(r)
	user := models.User{Name: form.Name, Email: pending.Email, EmailVerifiedAt: &now}
	if err := model.Create(r, &user); err != nil {
		return web.Fail(err)
	}

	if pending.Provider != nil && pending.Subject != nil {
		if err := linkIdentity(r, user, *pending.Provider, *pending.Subject, &pending.Email); err != nil {
			return web.Fail(err)
		}
	}

	workspace, err := actions.CreateWorkspace(r, user, form.Workspace, form.Currency)
	if err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.Welcome(r, user, workspace))

	r.Session().Forget(pendingSignUpKey)
	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}

	return web.Redirect("/w/" + workspace.Slug)
}

func Logout(r *web.Request) *web.Response {
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}

	inertia.ClearHistory(r)

	return web.RedirectRoute("login")
}

func SendCode(r *web.Request) *web.Response {
	form, err := r.Validate[CodeRequest]()
	if err != nil {
		return web.Fail(err)
	}

	limits := []struct {
		key   string
		limit rate.Limit
	}{
		{"sign-in-code:send:" + form.Email, rate.Per(3, 10*time.Minute)},
		{"sign-in-code:send-ip:" + r.IP(), rate.PerHour(30)},
	}
	for _, attempt := range limits {
		if _, err := rate.Attempt(r, attempt.key, attempt.limit); err != nil {
			if _, over := errors.AsType[*rate.TooManyAttemptsError](err); over {
				return web.Invalid("email", "Too many codes asked for. Wait a few minutes, then try again.")
			}

			return web.Fail(err)
		}
	}

	code := generateCode()
	if err := cache.Put(r, codeCacheKey(form.Email), actions.HashToken(code), codeMinutes*time.Minute); err != nil {
		return web.Fail(err)
	}

	link := urls.To(r, "/login/code?email="+url.QueryEscape(form.Email)+"&code="+url.QueryEscape(code))
	if err := notifications.SignInCode(r, form.Email, code, codeMinutes, link); err != nil {
		return web.Fail(err)
	}

	return web.Redirect(urls.To(r, "/login/code?email="+url.QueryEscape(form.Email)))
}

func ShowCode(r *web.Request) *web.Response {
	link, err := r.Query[CodeLink]()
	if err != nil {
		return web.Fail(err)
	}

	if link.Email == "" {
		return web.RedirectRoute("login")
	}

	return inertia.Render("auth/Code", inertia.Props{
		"email":   link.Email,
		"code":    link.Code,
		"minutes": codeMinutes,
	})
}

func VerifyCode(r *web.Request) *web.Response {
	form, err := r.Validate[CodeAttempt]()
	if err != nil {
		return web.Fail(err)
	}

	attempts := "sign-in-code:verify:" + form.Email
	limit := rate.Per(5, 10*time.Minute)

	if _, err := rate.Check(r, attempts, limit); err != nil {
		if _, over := errors.AsType[*rate.TooManyAttemptsError](err); over {
			return web.Invalid("code", "Too many wrong codes. Ask for a new one in a few minutes.")
		}

		return web.Fail(err)
	}

	expected, found, err := cache.Get[string](r, codeCacheKey(form.Email))
	if err != nil {
		return web.Fail(err)
	}

	if !found || expected != actions.HashToken(form.Code) {
		if err := rate.Hit(r, attempts, limit); err != nil {
			return web.Fail(err)
		}

		return web.Invalid("code", "That code is wrong or has expired.")
	}

	if err := cache.Forget(r, codeCacheKey(form.Email)); err != nil {
		return web.Fail(err)
	}
	if err := rate.Clear(r, attempts); err != nil {
		return web.Fail(err)
	}

	return signInVerified(r, pendingSignUp{Email: form.Email})
}

func ShowForgotPassword(r *web.Request) *web.Response {
	return inertia.Render("auth/ForgotPassword")
}

func SendResetLink(r *web.Request) *web.Response {
	form, err := r.Validate[ForgotPassword]()
	if err != nil {
		return web.Fail(err)
	}

	err = auth.SendResetLinkWith(r, form.Email, func(ctx context.Context, user *models.User, link string) error {
		return notifications.ResetLink(ctx, *user, link)
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "status", "If that email has an account, a reset link is on its way. It works for 60 minutes.")

	return web.Back()
}

func ShowResetPassword(r *web.Request) *web.Response {
	link, err := r.Query[ResetLink]()
	if err != nil {
		return web.Fail(err)
	}

	token := r.PathValue("token")
	user, err := auth.ValidateResetToken[models.User](r, link.Email, token)
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("auth/ResetPassword", inertia.Props{
		"token":   token,
		"email":   link.Email,
		"expired": user == nil,
	})
}

func ResetPassword(r *web.Request) *web.Response {
	form, err := r.Validate[NewPasswordReset]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := auth.ResetPassword[models.User](r, form.Email, form.Token, form.Password)
	if err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.PasswordChanged(r, *user, "changed"))

	if err := auth.Login(r, user, false); err != nil {
		return web.Fail(err)
	}
	inertia.Flash(r, "toast", "Password changed. Every other device has been signed out.")

	return web.RedirectRoute("home")
}

func SocialRedirect(r *web.Request) *web.Response {
	provider, ok := offeredProvider(r)
	if !ok {
		return web.Abort(http.StatusNotFound)
	}

	back, err := r.Query[SocialReturn]()
	if err != nil {
		return web.Fail(err)
	}

	if strings.HasPrefix(back.To, "/") && !strings.HasPrefix(back.To, "//") {
		r.Session().Put(returnToKey, back.To)
	}

	return social.Redirect(r, provider)
}

func SocialCallback(r *web.Request) *web.Response {
	provider, ok := offeredProvider(r)
	if !ok {
		return web.Abort(http.StatusNotFound)
	}

	label := providerLabel(string(provider))
	returnTo, hasReturn := r.Session().Pull[string](returnToKey)

	profile, err := social.User(r, provider)
	if errors.Is(err, social.ErrDenied) {
		if hasReturn {
			return web.Redirect(returnTo)
		}

		return web.RedirectRoute("login")
	}
	if err != nil {
		return web.Fail(err)
	}

	linked, err := model.Query[models.UserIdentity]().
		WhereEq("provider", string(provider)).
		WhereEq("subject", profile.ID).
		First(r)
	isLinked := err == nil
	if err != nil && !db.IsNotFound(err) {
		return web.Fail(err)
	}

	if user := models.CurrentUser(r); user != nil {
		back := "/workspaces"
		if hasReturn {
			back = returnTo
		}

		switch {
		case isLinked && linked.UserID != user.ID:
			inertia.Flash(r, "toast", fmt.Sprintf("That %s account is linked to someone else.", label))
		case isLinked:
		default:
			if err := linkIdentity(r, *user, string(provider), profile.ID, optional(profile.Email)); err != nil {
				return web.Fail(err)
			}
			inertia.Flash(r, "toast", fmt.Sprintf("%s linked. You can sign in with it from now on.", label))
		}

		return web.Redirect(back)
	}

	if isLinked {
		user, err := model.Find[models.User](r, linked.UserID)
		if err != nil {
			return web.Fail(err)
		}
		if err := auth.Login(r, &user, true); err != nil {
			return web.Fail(err)
		}

		return auth.RedirectIntendedRoute("home")
	}

	email := profile.VerifiedEmail()
	if email == "" {
		inertia.Flash(r, "status", fmt.Sprintf("%s didn't confirm an email address. Sign in with a code instead.", label))

		return web.RedirectRoute("login")
	}

	name := string(provider)

	return signInVerified(r, pendingSignUp{
		Email:    strings.ToLower(email),
		Name:     optional(profile.Name),
		Provider: &name,
		Subject:  &profile.ID,
	})
}

func ShowAccount(r *web.Request) *web.Response {
	tenant, err := tenancy.Current(r)
	if err != nil {
		return web.Fail(err)
	}
	user := models.CurrentUser(r)

	found, err := model.Query[models.UserIdentity]().
		WhereEq("user_id", user.ID).
		OrderBy("created_at").
		OrderBy("id").
		Get(r)
	if err != nil {
		return web.Fail(err)
	}

	identities := make([]linkedIdentity, 0, len(found))
	for _, identity := range found {
		identities = append(identities, linkedIdentity{
			ID:       identity.ID,
			Provider: identity.Provider,
			Label:    providerLabel(identity.Provider),
			Email:    identity.Email,
		})
	}

	return inertia.Render("account/Show", inertia.Props{
		"account":      map[string]string{"name": user.Name, "email": user.Email},
		"has_password": user.Password != nil,
		"identities":   identities,
		"providers":    signInProviders(r),
		"path":         tenant.Path("/account"),
	})
}

func UpdateAccount(r *web.Request) *web.Response {
	form, err := r.Validate[Profile]()
	if err != nil {
		return web.Fail(err)
	}

	user := models.CurrentUser(r)
	if err := model.Update(r, user, db.Values{"name": form.Name}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Profile saved.")

	return web.Back()
}

func SetPassword(r *web.Request) *web.Response {
	form, err := r.Validate[NewPassword]()
	if err != nil {
		return web.Fail(err)
	}

	user := models.CurrentUser(r)
	if res := confirmCurrent(*user, form.CurrentPassword); res != nil {
		return res
	}

	change := "set"
	if user.Password != nil {
		change = "changed"
	}
	if err := auth.UpdatePassword(r, form.Password); err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.PasswordChanged(r, *user, change))
	inertia.Flash(r, "toast", fmt.Sprintf("Password %s. Other devices have been signed out.", change))

	return web.Back()
}

func RemovePassword(r *web.Request) *web.Response {
	form, err := r.Validate[PasswordRemoval]()
	if err != nil {
		return web.Fail(err)
	}

	user := models.CurrentUser(r)
	if user.Password == nil {
		return web.Back()
	}

	if res := confirmCurrent(*user, form.CurrentPassword); res != nil {
		return res
	}

	if err := model.Update(r, user, db.Values{"password": nil}); err != nil {
		return web.Fail(err)
	}
	if err := auth.Login(r, user, true); err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.PasswordChanged(r, *user, "removed"))
	inertia.Flash(r, "toast", "Password removed. Sign in with an email code from now on.")

	return web.Back()
}

func UnlinkIdentity(r *web.Request) *web.Response {
	user := models.CurrentUser(r)

	id, err := uuid.Parse(r.PathValue("identity"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	identity, err := model.Query[models.UserIdentity]().
		WhereEq("user_id", user.ID).
		WhereEq("id", id).
		First(r)
	if err != nil {
		return web.Fail(err)
	}
	label := providerLabel(identity.Provider)

	if err := model.Delete(r, &identity); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", fmt.Sprintf("%s unlinked.", label))

	return web.Back()
}

func signInVerified(r *web.Request, pending pendingSignUp) *web.Response {
	user, err := model.Query[models.User]().WhereEq("email", pending.Email).First(r)
	if db.IsNotFound(err) {
		r.Session().Put(pendingSignUpKey, pending)

		return web.Redirect(urls.To(r, "/register"))
	}
	if err != nil {
		return web.Fail(err)
	}

	if user.EmailVerifiedAt == nil {
		if err := model.Update(r, &user, db.Values{"password": nil, "email_verified_at": date.Now(r)}); err != nil {
			return web.Fail(err)
		}
	}

	if pending.Provider != nil && pending.Subject != nil {
		if err := linkIdentity(r, user, *pending.Provider, *pending.Subject, &pending.Email); err != nil {
			return web.Fail(err)
		}
	}

	r.Session().Forget(pendingSignUpKey)
	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}

	return auth.RedirectIntendedRoute("home")
}

func linkIdentity(ctx context.Context, user models.User, provider, subject string, email *string) error {
	identity := models.UserIdentity{UserID: user.ID, Provider: provider, Subject: subject, Email: email}

	return model.Create(ctx, &identity)
}

func confirmCurrent(user models.User, current *string) *web.Response {
	if user.Password == nil {
		return nil
	}

	if current == nil {
		return web.Invalid("current_password", "Enter your current password.")
	}

	if !hash.Check(*current, *user.Password) {
		return web.Invalid("current_password", "The password is incorrect.")
	}

	return nil
}

func signInProviders(ctx context.Context) []signInProvider {
	configured := config.From(ctx).Social
	providers := []signInProvider{}

	for _, provider := range signInProviderList {
		if oauthClient(configured, provider.Name) != nil {
			providers = append(providers, provider)
		}
	}

	return providers
}

func oauthClient(configured config.Social, provider social.Provider) *config.OAuthClient {
	switch provider {
	case social.Google:
		return configured.Google
	case social.GitHub:
		return configured.GitHub
	case social.Microsoft:
		return configured.Microsoft
	}

	return nil
}

func offeredProvider(r *web.Request) (social.Provider, bool) {
	provider := social.Provider(r.PathValue("provider"))

	for _, offered := range signInProviderList {
		if offered.Name == provider {
			return provider, true
		}
	}

	return "", false
}

func providerLabel(name string) string {
	for _, provider := range signInProviderList {
		if string(provider.Name) == name {
			return provider.Label
		}
	}

	return name
}

func codeCacheKey(email string) string {
	return "sign-in-code:" + email
}

func generateCode() string {
	var code strings.Builder

	for code.Len() < 6 {
		for _, char := range str.Random(32) {
			if code.Len() == 6 {
				break
			}
			if unicode.IsDigit(char) {
				code.WriteRune(char)
			}
		}
	}

	return code.String()
}

func optional(value string) *string {
	if value == "" {
		return nil
	}

	return &value
}
