package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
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
	"go.laravel.com/storage"
	"go.laravel.com/str"
	"go.laravel.com/urls"
	"go.laravel.com/validation"
	"go.laravel.com/validation/rule"
	"go.laravel.com/web"

	"app/actions"
	"app/channels"
	"app/factors"
	"app/handlers/lookups"
	"app/handlers/messages"
	"app/mailboxes"
	"app/models"
	"app/money"
	"app/notifications"
	"app/services"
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
	Name         string               `json:"name"`
	Workspace    string               `json:"workspace"`
	Currency     string               `json:"currency" transform:"uppercase"`
	Plan         *models.Plan         `json:"plan"`
	BillingCycle *models.BillingCycle `json:"billing_cycle"`
}

func (f *SignUp) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Workspace, rule.Required, rule.Max(128)).Label("workspace name"),
		rule.Field(&f.Currency, rule.Required, rule.In(money.Codes()...)),
		rule.Field(&f.Plan, rule.In(models.SelfServePlans...)),
		rule.Field(&f.BillingCycle, rule.In(models.BillingCycles...)),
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
		rule.Field(&f.Password, rule.Required, rule.Password, hash.Password),
	)
}

type ResetLink struct {
	Email string `json:"email"`
}

type SocialReturn struct {
	To string `json:"to"`
}

type Profile struct {
	Name  string  `json:"name"`
	Phone *string `json:"phone"`
}

func (Profile) Authorize(r *web.Request) error {
	return auth.Authenticated(r)
}

func (f *Profile) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(128)),
		rule.Field(&f.Phone, rule.Max(32), rule.Func(lookups.Phone)),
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
		rule.Field(&f.Password, rule.Required, rule.Password, hash.Password),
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

	if _, err := rate.Attempt(r, key, limit); err != nil {
		return web.Fail(err)
	}

	user, err := auth.Validate[models.User](r, form.Email, form.Password)
	if err != nil {
		return web.Fail(err)
	}

	if err := rate.Clear(r, key); err != nil {
		return web.Fail(err)
	}

	return secondStepAfterPassword(r, *user)
}

func secondStepAfterPassword(r *web.Request, user models.User) *web.Response {
	r.Session().Put(pendingFactorKey, user.ID.String())
	r.Session().Put(pendingAfterPassword, true)

	if !user.HasTwoFactor() {
		hasPasskeys, err := model.Query[models.Passkey]().WhereEq("user_id", user.ID).Exists(r)
		if err != nil {
			return web.Fail(err)
		}
		if !hasPasskeys {
			if response := sendFactorCode(r, user); response != nil {
				return response
			}
		}
	}

	return web.Redirect(urls.To(r, "/login/two-factor"))
}

func emailCodeOffered(r *web.Request, user models.User) bool {
	afterPassword, _ := r.Session().Value[bool](pendingAfterPassword)

	return afterPassword && !user.HasTwoFactor()
}

func factorCodeKey(user models.User) string {
	return "two-factor-email:" + user.ID.String()
}

func sendFactorCode(r *web.Request, user models.User) *web.Response {
	if _, err := rate.Attempt(r, "two-factor-email:send:"+user.ID.String(), rate.Per(3, 10*time.Minute)); err != nil {
		if _, over := errors.AsType[*rate.TooManyAttemptsError](err); over {
			return web.Invalid("email_code", "Too many codes asked for. Wait a few minutes, then try again.")
		}

		return web.Fail(err)
	}

	code := generateCode()
	if err := cache.Put(r, factorCodeKey(user), actions.HashToken(code), codeMinutes*time.Minute); err != nil {
		return web.Fail(err)
	}
	if err := notifications.SignInCode(r, user.Email, code, codeMinutes, urls.To(r, "/login/two-factor")); err != nil {
		return web.Fail(err)
	}

	return nil
}

func SendFactorCode(r *web.Request) *web.Response {
	user, ok, err := pendingUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if !ok || !emailCodeOffered(r, user) {
		return web.RedirectRoute("login")
	}

	if response := sendFactorCode(r, user); response != nil {
		return response
	}

	inertia.Flash(r, "status", "A new code is on its way to "+user.Email+".")

	return web.Redirect(urls.To(r, "/login/two-factor"))
}

func ShowRegister(r *web.Request) *web.Response {
	props := inertia.Props{
		"currency":     "KES",
		"email":        nil,
		"name":         nil,
		"provider":     nil,
		"providers":    signInProviders(r),
		"plans":        models.SelfServePlanCatalog(),
		"default_plan": models.PlanMicro,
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

	plan := models.PlanMicro
	if form.Plan != nil {
		plan = *form.Plan
	}
	cycle := models.BillingCycleMonthly
	if form.BillingCycle != nil {
		cycle = *form.BillingCycle
	}

	workspace, err := actions.CreateWorkspaceWithPlan(r, user, form.Workspace, form.Currency, plan, cycle, models.SubscriptionTrial)
	if err != nil {
		return web.Fail(err)
	}

	notifications.Settle(r, notifications.Welcome(r, user, workspace))

	r.Session().Forget(pendingSignUpKey)
	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}
	if err := tenancy.SwitchTo(r, user.ID, workspace.ID); err != nil {
		return web.Fail(err)
	}

	return web.Redirect("/")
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

	if _, err := rate.Attempt(r, attempts, limit); err != nil {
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

	inertia.Flash(r, "toast", "Password changed. Every other device has been signed out.")

	return finishSignIn(r, *user)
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

		return finishSignIn(r, user)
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

	current, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}

	security, err := securityOf(r, *current)
	if err != nil {
		return web.Fail(err)
	}

	workspace, err := model.Find[models.Workspace](r, tenant.WorkspaceID)
	if err != nil {
		return web.Fail(err)
	}
	preferences, err := notifications.PreferencesOf(r, tenant.WorkspaceID, user.ID)
	if err != nil {
		return web.Fail(err)
	}
	if !workspace.PartnersEnabled {
		preferences = slices.DeleteFunc(preferences, func(preference notifications.Preference) bool {
			return preference.Kind == notifications.KindCommissionApproval
		})
	}

	booking, err := messages.Booking(r, tenant)
	if err != nil {
		return web.Fail(err)
	}

	connections, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) ([]models.MailboxConnection, error) {
		return model.Query[models.MailboxConnection]().
			WhereEq("workspace_id", tenant.WorkspaceID).
			WhereEq("user_id", user.ID).
			Scope(models.LiveMailboxes).
			OrderBy("created_at").
			Get(ctx)
	})
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("account/Show", inertia.Props{
		"mailboxes": connections,
		"mailbox_providers": map[string]bool{
			mailboxes.Google: mailboxes.Configured(r, mailboxes.Google),
		},
		"account":       map[string]any{"name": user.Name, "email": user.Email, "phone": current.Phone},
		"has_password":  user.Password != nil,
		"identities":    identities,
		"providers":     signInProviders(r),
		"path":          tenant.Path("/account"),
		"security":      security,
		"notifications": preferences,
		"text_channels": notifications.TextChannelsFor(r, workspace, *current),
		"booking":       booking,
		"assistant": map[string]bool{
			"telegram_linked":    current.TelegramChat != nil,
			"whatsapp_linked":    current.WhatsAppPhone != nil,
			"telegram_available": services.From(r).AssistantTelegramBot() != "",
			"whatsapp_available": channels.AssistantWhatsAppNumber(r) != "",
		},
	})
}

func UpdateAccount(r *web.Request) *web.Response {
	form, err := r.Validate[Profile]()
	if err != nil {
		return web.Fail(err)
	}

	values := db.Values{"name": form.Name, "phone": nil}
	if form.Phone != nil {
		values["phone"], _ = models.NormalizePhone(*form.Phone)
	}

	user := models.CurrentUser(r)
	if err := model.Update(r, user, values); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Profile saved.")

	return web.Back()
}

type NewAvatar struct {
	Photo *web.Upload `json:"photo"`
}

func (f *NewAvatar) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Photo, rule.Required, rule.File, rule.Mimes("jpg", "png", "webp"), rule.Max(4*1024)).Label("photo"),
	)
}

func StoreAvatar(r *web.Request) *web.Response {
	form, err := r.Validate[NewAvatar]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := model.Find[models.User](r, models.CurrentUser(r).ID)
	if err != nil {
		return web.Fail(err)
	}
	disk := storage.From(r)
	path, err := form.Photo.Store(r, disk, "avatars/"+user.ID.String())
	if err != nil {
		return web.Fail(err)
	}
	previous := user.AvatarPath
	if err := model.Update(r, &user, db.Values{"avatar_path": path}); err != nil {
		return web.Fail(err)
	}
	if previous != nil {
		_ = disk.Delete(r, *previous)
	}

	inertia.Flash(r, "toast", "Photo saved.")

	return web.Back()
}

func DestroyAvatar(r *web.Request) *web.Response {
	user, err := model.Find[models.User](r, models.CurrentUser(r).ID)
	if err != nil {
		return web.Fail(err)
	}
	if user.AvatarPath != nil {
		previous := *user.AvatarPath
		if err := model.Update(r, &user, db.Values{"avatar_path": nil}); err != nil {
			return web.Fail(err)
		}
		_ = storage.From(r).Delete(r, previous)
	}

	inertia.Flash(r, "toast", "Photo removed.")

	return web.Back()
}

func ShowAvatar(r *web.Request) *web.Response {
	id, err := lookups.RouteID(r, "user")
	if err != nil {
		return web.Fail(err)
	}

	viewer := models.CurrentUser(r)
	if id != viewer.ID {
		tenant, err := tenancy.Current(r)
		if err != nil {
			return web.Fail(err)
		}
		shared, err := tenancy.RunValue(r, tenant.WorkspaceID, func(ctx context.Context) (bool, error) {
			return model.Query[models.Membership]().
				WhereEq("workspace_id", tenant.WorkspaceID).
				WhereEq("user_id", id).
				Exists(ctx)
		})
		if err != nil {
			return web.Fail(err)
		}
		if !shared {
			return web.Abort(http.StatusNotFound)
		}
	}

	owner, err := model.Find[models.User](r, id)
	if err != nil {
		return web.Fail(err)
	}
	if owner.AvatarPath == nil {
		return web.Abort(http.StatusNotFound)
	}

	return web.DiskFile(storage.From(r), *owner.AvatarPath)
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

	if !user.HasVerifiedEmail() {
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

	return finishSignIn(r, user)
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

const (
	pendingFactorKey     = "two_factor_user"
	pendingAfterPassword = "two_factor_after_password"
	passkeyChallenge     = "passkey_challenge"
	passkeyAttempts      = 5
	passkeyRegistered    = "passkey_registration"
)

func finishSignIn(r *web.Request, user models.User) *web.Response {
	needsFactor, err := secondFactorRequired(r, user)
	if err != nil {
		return web.Fail(err)
	}

	if needsFactor {
		r.Session().Put(pendingFactorKey, user.ID.String())
		r.Session().Forget(pendingAfterPassword)

		return web.Redirect(urls.To(r, "/login/two-factor"))
	}

	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}

	return auth.RedirectIntendedRoute("home")
}

func secondFactorRequired(ctx context.Context, user models.User) (bool, error) {
	if user.HasTwoFactor() {
		return true, nil
	}

	return model.Query[models.Passkey]().WhereEq("user_id", user.ID).Exists(ctx)
}

func pendingUser(r *web.Request) (models.User, bool, error) {
	raw, ok := r.Session().Value[string](pendingFactorKey)
	if !ok {
		return models.User{}, false, nil
	}

	id, err := uuid.Parse(raw)
	if err != nil {
		return models.User{}, false, nil
	}

	user, err := model.Find[models.User](r, id)
	if db.IsNotFound(err) {
		return user, false, nil
	}

	return user, err == nil, err
}

func freshUser(r *web.Request) (*models.User, error) {
	user, err := model.Find[models.User](r, models.CurrentUser(r).ID)

	return &user, err
}

func ShowChallenge(r *web.Request) *web.Response {
	user, ok, err := pendingUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		return web.RedirectRoute("login")
	}

	hasPasskeys, err := model.Query[models.Passkey]().WhereEq("user_id", user.ID).Exists(r)
	if err != nil {
		return web.Fail(err)
	}

	codeSent, _, err := cache.Get[string](r, factorCodeKey(user))
	if err != nil {
		return web.Fail(err)
	}

	return inertia.Render("auth/TwoFactor", inertia.Props{
		"email":        user.Email,
		"has_code":     user.HasTwoFactor(),
		"has_passkeys": hasPasskeys,
		"email_code":   emailCodeOffered(r, user),
		"code_sent":    codeSent != "",
		"minutes":      codeMinutes,
	})
}

type FactorAttempt struct {
	Code         *string `json:"code"`
	RecoveryCode *string `json:"recovery_code"`
	EmailCode    *string `json:"email_code"`
}

func (f *FactorAttempt) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Code, rule.Max(16)),
		rule.Field(&f.RecoveryCode, rule.Max(32)),
		rule.Field(&f.EmailCode, rule.Max(16)),
	)
}

func VerifyChallenge(r *web.Request) *web.Response {
	form, err := r.Validate[FactorAttempt]()
	if err != nil {
		return web.Fail(err)
	}

	user, ok, err := pendingUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if !ok {
		return web.RedirectRoute("login")
	}
	byEmail := form.EmailCode != nil
	if (byEmail && !emailCodeOffered(r, user)) || (!byEmail && !user.HasTwoFactor()) {
		return web.RedirectRoute("login")
	}

	key := "two-factor:" + user.ID.String()
	limit := rate.Per(5, 10*time.Minute)
	if _, err := rate.Attempt(r, key, limit); err != nil {
		if _, over := errors.AsType[*rate.TooManyAttemptsError](err); over {
			return web.Invalid("code", "Too many wrong codes. Try again in a few minutes.")
		}

		return web.Fail(err)
	}

	passed, change := false, db.Values{}
	switch {
	case byEmail:
		expected, found, err := cache.Get[string](r, factorCodeKey(user))
		if err != nil {
			return web.Fail(err)
		}
		passed = found && expected == actions.HashToken(strings.TrimSpace(*form.EmailCode))
		if passed {
			if err := cache.Forget(r, factorCodeKey(user)); err != nil {
				return web.Fail(err)
			}
		}
	case form.RecoveryCode != nil && user.TwoFactorRecoveryCodes != nil:
		left, used := factors.UseRecoveryCode(user.TwoFactorRecoveryCodes.Value, *form.RecoveryCode)
		passed, change["two_factor_recovery_codes"] = used, left
	case form.Code != nil:
		step, valid := factors.Verify(user.TwoFactorSecret.Value, *form.Code, date.Now(r), user.TwoFactorLastStep)
		passed, change["two_factor_last_step"] = valid, step
	}

	if !passed {
		field := "code"
		switch {
		case byEmail:
			field = "email_code"
		case form.RecoveryCode != nil:
			field = "recovery_code"
		}

		return web.Invalid(field, "That code didn't work.")
	}

	if len(change) > 0 {
		if err := model.Update(r, &user, change); err != nil {
			return web.Fail(err)
		}
	}
	if err := rate.Clear(r, key); err != nil {
		return web.Fail(err)
	}

	return completeFactor(r, user)
}

func completeFactor(r *web.Request, user models.User) *web.Response {
	r.Session().Forget(pendingFactorKey)
	r.Session().Forget(pendingAfterPassword)
	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}

	return auth.RedirectIntendedRoute("home")
}

func party(ctx context.Context) (factors.Party, error) {
	return factors.PartyFor(config.From(ctx).App.URL)
}

type credentialDescriptor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func PasskeyOptions(r *web.Request) *web.Response {
	relying, err := party(r)
	if err != nil {
		return web.Fail(err)
	}

	challenge := factors.Challenge()
	r.Session().Put(passkeyChallenge, challenge)

	allowed := []credentialDescriptor{}
	if user, ok, err := pendingUser(r); err != nil {
		return web.Fail(err)
	} else if ok {
		keys, err := model.Query[models.Passkey]().WhereEq("user_id", user.ID).Get(r)
		if err != nil {
			return web.Fail(err)
		}
		for _, key := range keys {
			allowed = append(allowed, credentialDescriptor{Type: "public-key", ID: key.CredentialID})
		}
	}

	return web.JSON(map[string]any{
		"challenge":        challenge,
		"rpId":             relying.ID,
		"timeout":          60000,
		"userVerification": "preferred",
		"allowCredentials": allowed,
	})
}

func PasskeySignIn(r *web.Request) *web.Response {
	assertion, err := r.Bind[factors.Assertion]()
	if err != nil {
		return web.Fail(err)
	}

	challenge, ok := r.Session().Pull[string](passkeyChallenge)
	if !ok {
		return web.Invalid("passkey", "Start again: the passkey request expired.")
	}

	key := "passkey:" + r.IP()
	limit := rate.Per(passkeyAttempts*4, 10*time.Minute)
	if _, err := rate.Attempt(r, key, limit); err != nil {
		return web.Fail(err)
	}

	stored, err := model.Query[models.Passkey]().WhereEq("credential_id", assertion.CredentialID).First(r)
	if db.IsNotFound(err) {
		return web.Invalid("passkey", "This passkey isn't registered here.")
	}
	if err != nil {
		return web.Fail(err)
	}

	if pending, ok, err := pendingUser(r); err != nil {
		return web.Fail(err)
	} else if ok && pending.ID != stored.UserID {
		return web.Invalid("passkey", "This passkey belongs to another account.")
	}

	relying, err := party(r)
	if err != nil {
		return web.Fail(err)
	}

	count, err := factors.VerifyAssertion(relying, challenge, factors.Credential{
		ID: stored.CredentialID, PublicKey: stored.PublicKey, Algorithm: stored.Algorithm, SignCount: stored.SignCount,
	}, assertion)
	if err != nil {
		return web.Invalid("passkey", "The passkey could not be verified.")
	}

	if err := rate.Clear(r, key); err != nil {
		return web.Fail(err)
	}

	if err := model.Update(r, &stored, db.Values{"sign_count": count, "last_used_at": date.Now(r)}); err != nil {
		return web.Fail(err)
	}

	user, err := model.Find[models.User](r, stored.UserID)
	if err != nil {
		return web.Fail(err)
	}

	r.Session().Forget(pendingFactorKey)
	r.Session().Forget(pendingAfterPassword)
	if err := auth.Login(r, &user, true); err != nil {
		return web.Fail(err)
	}

	return web.JSON(map[string]string{"redirect": urls.To(r, "/workspaces")})
}

type passkeyView struct {
	ID         uuid.UUID  `json:"id"`
	Name       string     `json:"name"`
	LastUsedAt *time.Time `json:"last_used_at"`
	CreatedAt  time.Time  `json:"created_at"`
}

type sessionView struct {
	ID           string    `json:"id"`
	IPAddress    *string   `json:"ip_address"`
	UserAgent    *string   `json:"user_agent"`
	LastActivity time.Time `json:"last_activity"`
	Current      bool      `json:"current"`
}

type security struct {
	TwoFactor     bool          `json:"two_factor"`
	PendingSecret *string       `json:"pending_secret"`
	PendingURI    *string       `json:"pending_uri"`
	RecoveryLeft  int           `json:"recovery_left"`
	Passkeys      []passkeyView `json:"passkeys"`
	Sessions      []sessionView `json:"sessions"`
}

func securityOf(r *web.Request, user models.User) (security, error) {
	view := security{TwoFactor: user.HasTwoFactor(), Passkeys: []passkeyView{}, Sessions: []sessionView{}}

	if user.TwoFactorSecret != nil && user.TwoFactorConfirmedAt == nil {
		secret := user.TwoFactorSecret.Value
		uri := factors.ProvisioningURI(secret, config.From(r).App.Name, user.Email)
		view.PendingSecret, view.PendingURI = &secret, &uri
	}
	if user.TwoFactorRecoveryCodes != nil {
		view.RecoveryLeft = len(user.TwoFactorRecoveryCodes.Value)
	}

	keys, err := model.Query[models.Passkey]().WhereEq("user_id", user.ID).OrderBy("created_at").OrderBy("id").Get(r)
	if err != nil {
		return view, err
	}
	for _, key := range keys {
		view.Passkeys = append(view.Passkeys, passkeyView{ID: key.ID, Name: key.Name, LastUsedAt: key.LastUsedAt, CreatedAt: key.CreatedAt})
	}

	sessions, err := db.Select[sessionView](r,
		"SELECT id, ip_address, user_agent, last_activity, false AS current FROM sessions WHERE user_id = ? ORDER BY last_activity DESC LIMIT 50",
		user.ID)
	if err != nil {
		return view, err
	}
	for index := range sessions {
		sessions[index].Current = sessions[index].ID == r.Session().ID()
	}
	view.Sessions = append(view.Sessions, sessions...)

	return view, nil
}

func StoreTwoFactor(r *web.Request) *web.Response {
	user, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if user.HasTwoFactor() {
		return web.Back()
	}

	if err := model.Update(r, user, db.Values{"two_factor_secret": factors.NewSecret(), "two_factor_confirmed_at": nil}); err != nil {
		return web.Fail(err)
	}

	return web.Back()
}

type FactorCode struct {
	Code string `json:"code"`
}

func (f *FactorCode) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Code, rule.Required, rule.Max(16)))
}

func ConfirmTwoFactor(r *web.Request) *web.Response {
	form, err := r.Validate[FactorCode]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if user.TwoFactorSecret == nil || user.HasTwoFactor() {
		return web.Back()
	}

	step, ok := factors.Verify(user.TwoFactorSecret.Value, form.Code, date.Now(r), nil)
	if !ok {
		return web.Invalid("code", "That code didn't match. Check the time on your phone and try again.")
	}

	codes := factors.RecoveryCodes()
	err = model.Update(r, user, db.Values{
		"two_factor_confirmed_at":   date.Now(r),
		"two_factor_last_step":      step,
		"two_factor_recovery_codes": codes,
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "recovery_codes", codes)
	inertia.Flash(r, "toast", "Two-factor sign-in is on.")

	return web.Back()
}

func DestroyTwoFactor(r *web.Request) *web.Response {
	form, err := r.Validate[FactorCode]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if user.TwoFactorSecret == nil {
		return web.Back()
	}
	if user.HasTwoFactor() {
		if _, ok := factors.Verify(user.TwoFactorSecret.Value, form.Code, date.Now(r), nil); !ok {
			return web.Invalid("code", "Enter a current code from your authenticator app to turn this off.")
		}
	}

	err = model.Update(r, user, db.Values{
		"two_factor_secret":         nil,
		"two_factor_confirmed_at":   nil,
		"two_factor_recovery_codes": nil,
		"two_factor_last_step":      nil,
	})
	if err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Two-factor sign-in is off.")

	return web.Back()
}

func StoreRecoveryCodes(r *web.Request) *web.Response {
	form, err := r.Validate[FactorCode]()
	if err != nil {
		return web.Fail(err)
	}

	user, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}
	if !user.HasTwoFactor() {
		return web.Back()
	}
	if _, ok := factors.Verify(user.TwoFactorSecret.Value, form.Code, date.Now(r), nil); !ok {
		return web.Invalid("code", "Enter a current code from your authenticator app to make new recovery codes.")
	}

	codes := factors.RecoveryCodes()
	if err := model.Update(r, user, db.Values{"two_factor_recovery_codes": codes}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "recovery_codes", codes)

	return web.Back()
}

func PasskeyRegistrationOptions(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	relying, err := party(r)
	if err != nil {
		return web.Fail(err)
	}

	keys, err := model.Query[models.Passkey]().WhereEq("user_id", user.ID).Get(r)
	if err != nil {
		return web.Fail(err)
	}
	excluded := make([]credentialDescriptor, 0, len(keys))
	for _, key := range keys {
		excluded = append(excluded, credentialDescriptor{Type: "public-key", ID: key.CredentialID})
	}

	challenge := factors.Challenge()
	r.Session().Put(passkeyRegistered, challenge)

	return web.JSON(map[string]any{
		"challenge": challenge,
		"rp":        map[string]string{"id": relying.ID, "name": config.From(r).App.Name},
		"user": map[string]string{
			"id":          base64.RawURLEncoding.EncodeToString(user.ID[:]),
			"name":        user.Email,
			"displayName": user.Name,
		},
		"pubKeyCredParams": []map[string]any{
			{"type": "public-key", "alg": -7},
			{"type": "public-key", "alg": -8},
			{"type": "public-key", "alg": -257},
		},
		"timeout":                60000,
		"attestation":            "none",
		"excludeCredentials":     excluded,
		"authenticatorSelection": map[string]string{"residentKey": "preferred", "userVerification": "preferred"},
	})
}

type NewPasskey struct {
	Name              string `json:"name"`
	ClientDataJSON    string `json:"client_data_json"`
	AttestationObject string `json:"attestation_object"`
}

func (f *NewPasskey) Rules() validation.Rules {
	return validation.For(f,
		rule.Field(&f.Name, rule.Required, rule.Max(64)),
		rule.Field(&f.ClientDataJSON, rule.Required, rule.Max(4096)),
		rule.Field(&f.AttestationObject, rule.Required, rule.Max(16384)),
	)
}

func StorePasskey(r *web.Request) *web.Response {
	form, err := r.Validate[NewPasskey]()
	if err != nil {
		return web.Fail(err)
	}

	challenge, ok := r.Session().Pull[string](passkeyRegistered)
	if !ok {
		return web.Invalid("name", "Start again: the passkey request expired.")
	}

	relying, err := party(r)
	if err != nil {
		return web.Fail(err)
	}

	credential, err := factors.VerifyRegistration(relying, challenge, factors.Registration{
		ClientDataJSON:    form.ClientDataJSON,
		AttestationObject: form.AttestationObject,
	})
	if err != nil {
		return web.Invalid("name", "Your device's response could not be verified.")
	}

	user := models.CurrentUser(r)
	passkey := models.Passkey{
		UserID:       user.ID,
		Name:         strings.TrimSpace(form.Name),
		CredentialID: credential.ID,
		PublicKey:    credential.PublicKey,
		Algorithm:    credential.Algorithm,
		SignCount:    credential.SignCount,
	}
	if err := model.Create(r, &passkey); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Passkey added.")

	return web.Back()
}

func DestroyPasskey(r *web.Request) *web.Response {
	id, err := uuid.Parse(r.PathValue("passkey"))
	if err != nil {
		return web.Abort(http.StatusNotFound)
	}

	passkey, err := model.Query[models.Passkey]().WhereEq("user_id", models.CurrentUser(r).ID).WhereEq("id", id).First(r)
	if err != nil {
		return web.Fail(err)
	}
	if err := model.Delete(r, &passkey); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Passkey removed.")

	return web.Back()
}

func DestroySession(r *web.Request) *web.Response {
	id := r.PathValue("session")
	if id == r.Session().ID() {
		return web.Invalid("session", "Sign out of this device from the menu instead.")
	}

	user := models.CurrentUser(r)
	ended, err := db.Exec(r, "DELETE FROM sessions WHERE id = ? AND user_id = ?", id, user.ID)
	if err != nil {
		return web.Fail(err)
	}
	if count, _ := ended.RowsAffected(); count > 0 {
		if err := model.Update(r, user, db.Values{"remember_token": nil}); err != nil {
			return web.Fail(err)
		}
	}

	inertia.Flash(r, "toast", "That device is signed out.")

	return web.Back()
}

func DestroyOtherSessions(r *web.Request) *web.Response {
	user := models.CurrentUser(r)
	r.Session().DestroyOtherSessions(user.ID.String())

	if _, err := db.Exec(r, "DELETE FROM sessions WHERE user_id = ? AND id <> ?", user.ID, r.Session().ID()); err != nil {
		return web.Fail(err)
	}
	if err := model.Update(r, user, db.Values{"remember_token": nil}); err != nil {
		return web.Fail(err)
	}

	inertia.Flash(r, "toast", "Every other device is signed out.")

	return web.Back()
}

type AccountDeletion struct {
	Confirm string `json:"confirm"`
}

func (f *AccountDeletion) Rules() validation.Rules {
	return validation.For(f, rule.Field(&f.Confirm, rule.Required, rule.Max(16)))
}

func DestroyAccount(r *web.Request) *web.Response {
	form, err := r.Validate[AccountDeletion]()
	if err != nil {
		return web.Fail(err)
	}
	if strings.TrimSpace(form.Confirm) != "DELETE" {
		return web.Invalid("confirm", "Type DELETE to confirm.")
	}

	user, err := freshUser(r)
	if err != nil {
		return web.Fail(err)
	}

	sole, err := actions.SoleOwnerOf(r, user.ID)
	if err != nil {
		return web.Fail(err)
	}
	if len(sole) > 0 {
		return web.Invalid("confirm", "You are the only owner of "+strings.Join(sole, ", ")+". Hand it to someone or delete it first.")
	}
	last, err := actions.LastPlatformOwner(r, *user)
	if err != nil {
		return web.Fail(err)
	}
	if last {
		return web.Invalid("confirm", "You are the only platform owner. Make someone else a platform owner first.")
	}

	if err := actions.RetireUser(r, *user); err != nil {
		return web.Fail(err)
	}
	notifications.Settle(r, notifications.AccountDeleted(r, *user))
	if err := auth.Logout(r); err != nil {
		return web.Fail(err)
	}
	inertia.ClearHistory(r)
	inertia.Flash(r, "status", "Your account is deleted. Your name and email are gone from every workspace.")

	return web.RedirectRoute("login")
}
