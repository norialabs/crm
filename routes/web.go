package routes

import (
	"net/http"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/handlers/accounts"
	"app/handlers/activities"
	authhandlers "app/handlers/auth"
	"app/handlers/dashboard"
	"app/handlers/deals"
	"app/handlers/imports"
	"app/handlers/mailpreviews"
	"app/handlers/partners"
	"app/handlers/pipelines"
	"app/handlers/products"
	"app/handlers/workspaces"
	"app/tenancy"
)

func Web(route *routing.Router, cfg *config.Config) {
	route.Redirect("/", "/workspaces")

	route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(route *routing.Router) {
		route.Get("/login", authhandlers.ShowLogin).Name("login")
		route.Post("/login", authhandlers.Login)
		route.Post("/login/code", authhandlers.SendCode)
		route.Get("/login/code", authhandlers.ShowCode)
		route.Post("/login/code/verify", authhandlers.VerifyCode)
		route.Get("/register", authhandlers.ShowRegister)
		route.Post("/register", authhandlers.Register)
		route.Get("/forgot-password", authhandlers.ShowForgotPassword)
		route.Post("/forgot-password", authhandlers.SendResetLink)
		route.Get("/reset-password/{token}", authhandlers.ShowResetPassword).Name("password.reset")
		route.Post("/reset-password", authhandlers.ResetPassword)
	})

	route.Get("/dev/mail", mailpreviews.Index)
	route.Get("/dev/mail/{name}", mailpreviews.Show)

	route.Get("/auth/{provider}/redirect", authhandlers.SocialRedirect)
	route.Get("/auth/{provider}/callback", authhandlers.SocialCallback)

	route.Get("/invitations/{token}", workspaces.ShowInvitation)
	route.Post("/invitations/{token}", workspaces.AcceptInvitation)

	route.Middleware(auth.Authenticate{}).Group(func(route *routing.Router) {
		route.Post("/logout", authhandlers.Logout)
		route.Get("/workspaces", workspaces.Index).Name("home")
		route.Post("/workspaces", workspaces.Store)

		route.Prefix("/w/{workspace}").
			Middleware(web.MiddlewareFunc(tenancy.Resolve)).
			Group(workspaceRoutes)
	})

	route.Fallback(func(*web.Request) *web.Response {
		return web.Abort(http.StatusNotFound)
	})
}

func workspaceRoutes(route *routing.Router) {
	route.Get("/", dashboard.Show)

	route.Get("/deals", deals.Index)
	route.Get("/deals/export", deals.Export)
	route.Post("/deals", deals.Store)
	route.Get("/deals/{deal}", deals.Show)
	route.Put("/deals/{deal}", deals.Update)
	route.Delete("/deals/{deal}", deals.Destroy)
	route.Put("/deals/{deal}/stage", deals.UpdateStage)
	route.Post("/deals/{deal}/outcome", deals.StoreOutcome)
	route.Delete("/deals/{deal}/outcome", deals.DestroyOutcome)
	route.Post("/deals/{deal}/products", deals.StoreLine)
	route.Put("/deals/{deal}/products/{line}", deals.UpdateLine)
	route.Delete("/deals/{deal}/products/{line}", deals.DestroyLine)

	route.Get("/organizations", accounts.IndexOrganizations)
	route.Get("/organizations/export", accounts.ExportOrganizations)
	route.Post("/organizations", accounts.StoreOrganization)
	route.Get("/organizations/{organization}", accounts.ShowOrganization)
	route.Put("/organizations/{organization}", accounts.UpdateOrganization)
	route.Delete("/organizations/{organization}", accounts.DestroyOrganization)

	route.Get("/contacts", accounts.IndexContacts)
	route.Get("/contacts/export", accounts.ExportContacts)
	route.Post("/contacts", accounts.StoreContact)
	route.Get("/contacts/{contact}", accounts.ShowContact)
	route.Put("/contacts/{contact}", accounts.UpdateContact)
	route.Delete("/contacts/{contact}", accounts.DestroyContact)

	route.Get("/partners", partners.Index)
	route.Get("/partners/export", partners.Export)
	route.Post("/partners", partners.Store)
	route.Get("/partners/{partner}", partners.Show)
	route.Put("/partners/{partner}", partners.Update)
	route.Delete("/partners/{partner}", partners.Destroy)
	route.Post("/partners/{partner}/products", partners.StoreAuthorisation)
	route.Put("/partners/{partner}/products/{authorisation}", partners.UpdateAuthorisation)
	route.Delete("/partners/{partner}/products/{authorisation}", partners.DestroyAuthorisation)

	route.Get("/commissions", partners.IndexCommissions)
	route.Get("/commissions/export", partners.ExportCommissions)
	route.Put("/commissions/{commission}", partners.UpdateCommission)

	route.Get("/products", products.Index)
	route.Get("/products/export", products.Export)
	route.Post("/products", products.Store)
	route.Put("/products/{product}", products.Update)
	route.Delete("/products/{product}", products.Destroy)

	route.Get("/activities", activities.Index)
	route.Get("/activities/export", activities.Export)
	route.Post("/activities", activities.Store)
	route.Put("/activities/{activity}", activities.Update)
	route.Delete("/activities/{activity}", activities.Destroy)
	route.Post("/activities/{activity}/completion", activities.StoreCompletion)
	route.Delete("/activities/{activity}/completion", activities.DestroyCompletion)

	route.Get("/account", authhandlers.ShowAccount)
	route.Put("/account", authhandlers.UpdateAccount)
	route.Put("/account/password", authhandlers.SetPassword)
	route.Delete("/account/password", authhandlers.RemovePassword)
	route.Delete("/account/identities/{identity}", authhandlers.UnlinkIdentity)

	route.Get("/settings", workspaces.ShowSettings)
	route.Put("/settings", workspaces.UpdateSettings)
	route.Post("/telegram-test", workspaces.StoreTelegramTest)
	route.Put("/members/{member}", workspaces.UpdateMember)
	route.Delete("/members/{member}", workspaces.DestroyMember)
	route.Post("/invitations", workspaces.StoreInvitation)
	route.Delete("/invitations/{invitation}", workspaces.DestroyInvitation)

	route.Get("/settings/pipelines", pipelines.Index)
	route.Get("/settings/imports", imports.History)
	route.Delete("/imports/{import}", imports.Undo)

	route.Get("/import/{kind}", imports.New)
	route.Get("/import/{kind}/template", imports.Template)
	route.Post("/import/{kind}", imports.Upload)
	route.Get("/import/{kind}/{draft}", imports.Review)
	route.Post("/import/{kind}/{draft}/check", imports.Check).Limits(web.Limits{Body: 10 << 20, Fields: web.NoLimit})
	route.Post("/import/{kind}/{draft}", imports.Commit).Limits(web.Limits{Body: 10 << 20, Fields: web.NoLimit}).Timeout(2 * time.Minute)
	route.Post("/pipelines", pipelines.Store)
	route.Put("/pipelines/{pipeline}", pipelines.Update)
	route.Delete("/pipelines/{pipeline}", pipelines.Destroy)
	route.Post("/pipelines/{pipeline}/stages", pipelines.StoreStage)
	route.Put("/pipelines/{pipeline}/stage-order", pipelines.ReorderStages)
	route.Put("/stages/{stage}", pipelines.UpdateStage)
	route.Delete("/stages/{stage}", pipelines.DestroyStage)
}
