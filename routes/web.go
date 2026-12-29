package routes

import (
	"net/http"
	"time"

	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/middleware"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"app/ai"
	"app/events"
	"app/handlers/access"
	"app/handlers/accounts"
	"app/handlers/activities"
	"app/handlers/agents"
	"app/handlers/api"
	"app/handlers/assistant"
	authhandlers "app/handlers/auth"
	automationhandlers "app/handlers/automations"
	"app/handlers/billing"
	"app/handlers/dashboard"
	"app/handlers/deals"
	"app/handlers/forecast"
	"app/handlers/forms"
	"app/handlers/imports"
	"app/handlers/mailpreviews"
	"app/handlers/mcp"
	"app/handlers/messages"
	notificationhandlers "app/handlers/notifications"
	"app/handlers/objects"
	"app/handlers/partners"
	"app/handlers/pipelines"
	"app/handlers/platform"
	"app/handlers/portal"
	"app/handlers/privacy"
	"app/handlers/products"
	"app/handlers/prospects"
	"app/handlers/quotes"
	"app/handlers/records"
	"app/handlers/reports"
	"app/handlers/status"
	"app/handlers/workspaces"
	"app/models"
	"app/telegram"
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
		route.Get("/login/two-factor", authhandlers.ShowChallenge)
		route.Post("/login/two-factor", authhandlers.VerifyChallenge)
		route.Post("/login/two-factor/email", authhandlers.SendFactorCode)
		route.Post("/login/passkey/options", authhandlers.PasskeyOptions)
		route.Post("/login/passkey", authhandlers.PasskeySignIn)
	})

	route.Get("/dev/mail", mailpreviews.Index)
	route.Get("/dev/mail/{name}", mailpreviews.Show)

	route.Get("/auth/{provider}/redirect", authhandlers.SocialRedirect)
	route.Get("/auth/{provider}/callback", authhandlers.SocialCallback)

	route.Get("/p/{workspace}/login", portal.ShowLogin)
	route.Post("/p/{workspace}/login", portal.SendCode)
	route.Get("/p/{workspace}/login/code", portal.ShowCode)
	route.Post("/p/{workspace}/login/code", portal.VerifyCode)
	route.Post("/p/{workspace}/logout", portal.Logout)
	route.Prefix("/p/{workspace}").Middleware(web.MiddlewareFunc(portal.Resolve)).Group(func(route *routing.Router) {
		route.Get("/", portal.Home)
		route.Get("/statement", portal.Statement)
		route.Post("/registrations", portal.Register)
	})

	route.Get("/t/{workspace}/{token}/open.gif", messages.TrackOpen)
	route.Get("/t/{workspace}/{token}/{signature}/{link}", messages.TrackClick)
	route.Get("/logos/{workspace}", workspaces.Logo)
	route.Get("/f/{token}", forms.Show)
	route.Post("/f/{token}", forms.Submit).Without(middleware.ValidateCSRFToken{})
	route.Get("/q/{token}", quotes.ShowPublic)
	route.Get("/q/{token}/pdf", quotes.DownloadPublicDocument)
	route.Post("/q/{token}", quotes.AnswerPublic)

	route.Get("/invitations/{token}", workspaces.ShowInvitation)
	route.Post("/invitations/{token}", workspaces.AcceptInvitation)

	route.Middleware(auth.Authenticate{}).Group(func(route *routing.Router) {
		route.Post("/logout", authhandlers.Logout)
		route.Get("/workspaces", workspaces.Index).Name("home")
		route.Get("/mailboxes/callback", messages.Callback)
		route.Post("/workspaces", workspaces.Store)
		route.Post("/workspaces/{workspace}/switch", workspaces.Switch)
		route.Get("/workspaces/{workspace}/open", workspaces.Open)
		route.Post("/workspaces/{workspace}/keeping", workspaces.Keep)
		route.Get("/oauth/authorize", access.Authorize)
		route.Post("/oauth/authorize", access.Consented)

		route.Middleware(web.MiddlewareFunc(platform.Gate)).Group(platformRoutes)
		route.Middleware(web.MiddlewareFunc(tenancy.Resolve)).Group(workspaceRoutes)
	})

	route.Fallback(func(*web.Request) *web.Response {
		return web.Abort(http.StatusNotFound)
	})
}

func platformRoutes(route *routing.Router) {
	route.Get("/platform/workspaces", platform.Workspaces)
	route.Get("/platform/people", platform.People)
	route.Post("/platform/workspaces/{workspace}/suspension", platform.StoreSuspension)
	route.Delete("/platform/workspaces/{workspace}/suspension", platform.DestroySuspension)
	route.Post("/platform/workspaces/{workspace}/deletion", platform.StoreDeletion)
	route.Delete("/platform/workspaces/{workspace}/deletion", platform.DestroyDeletion)
	route.Post("/platform/workspaces/{workspace}/owners", platform.StoreOwner)
	route.Put("/platform/workspaces/{workspace}/subscription", platform.UpdateSubscription)
	route.Post("/platform/workspaces/{workspace}/topup", platform.StoreTopUp)
	route.Put("/platform/people/{user}/role", platform.UpdateRole)
}

func workspaceRoutes(route *routing.Router) {
	route.Get("/", dashboard.Show)

	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("deals"))).Group(func(route *routing.Router) {
		route.Get("/deals", deals.Index)
		route.Get("/deals/export", deals.Export)
		route.Post("/deals", deals.Store).Precognitive()
		route.Get("/deals/{deal}", deals.Show)
		route.Put("/deals/{deal}", deals.Update).Precognitive()
		route.Delete("/deals/{deal}", deals.Destroy)
		route.Put("/deals/{deal}/stage", deals.UpdateStage)
		route.Patch("/deals/{deal}", deals.Patch)
		route.Post("/deals/{deal}/outcome", deals.StoreOutcome)
		route.Delete("/deals/{deal}/outcome", deals.DestroyOutcome)
		route.Post("/deals/{deal}/products", deals.StoreLine)
		route.Put("/deals/{deal}/products/{line}", deals.UpdateLine)
		route.Delete("/deals/{deal}/products/{line}", deals.DestroyLine)
		route.Put("/deals/{deal}/forecast", forecast.UpdateCategory)
		route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("quotes"))).Post("/deals/{deal}/quotes", quotes.Store)
	})
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("quotes"))).Group(func(route *routing.Router) {
		route.Get("/quotes/{quote}", quotes.Show)
		route.Get("/quotes/{quote}/print", quotes.Print)
		route.Get("/quotes/{quote}/pdf", quotes.DownloadDocument)
		route.Put("/quotes/{quote}", quotes.Update)
		route.Delete("/quotes/{quote}", quotes.Destroy)
		route.Post("/quotes/{quote}/lines", quotes.StoreLine)
		route.Put("/quotes/{quote}/lines/{line}", quotes.UpdateLine)
		route.Delete("/quotes/{quote}/lines/{line}", quotes.DestroyLine)
		route.Post("/quotes/{quote}/sending", quotes.Send)
		route.Post("/quotes/{quote}/approval-request", quotes.RequestApproval)
		route.Post("/quotes/{quote}/approval", quotes.Approve)
		route.Delete("/quotes/{quote}/approval-request", quotes.DeclineApproval)
		route.Post("/quotes/{quote}/revision", quotes.Revise)
	})
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("forecast"))).Group(func(route *routing.Router) {
		route.Get("/forecast", forecast.Show)
		route.Put("/quotas", forecast.UpdateQuota)
	})

	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("outreach"))).Group(func(route *routing.Router) {
		route.Get("/outreach", prospects.Index)
		route.Put("/outreach/settings", prospects.Settings)
		route.Post("/outreach/places", prospects.Search)
		route.Post("/outreach/directory", prospects.Directory)
		route.Post("/outreach/discoveries/{discovery}/accept", prospects.AcceptFound)
		route.Delete("/outreach/discoveries/{discovery}", prospects.DismissFound)
		route.Post("/outreach/searches", prospects.StoreSearch)
		route.Put("/outreach/searches/{search}", prospects.UpdateSearch)
		route.Post("/outreach/searches/{search}/run", prospects.RunSearchNow)
		route.Delete("/outreach/searches/{search}", prospects.DestroySearch)
		route.Post("/outreach/imported", prospects.Adopt)
		route.Post("/outreach", prospects.Store)
		route.Post("/outreach/{outreach}/prepare", prospects.Prepare)
		route.Post("/outreach/{outreach}/sent", prospects.MarkSent)
		route.Post("/outreach/{outreach}/reply", prospects.RecordReply)
		route.Delete("/outreach/{outreach}", prospects.Dismiss)
	})
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("companies"))).Group(func(route *routing.Router) {
		route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("outreach"))).Group(func(route *routing.Router) {
			route.Post("/companies/{company}/website-check", prospects.Check)
			route.Post("/companies/{company}/website-archive", prospects.Archive)
			route.Post("/companies/{company}/website-archive/contact", prospects.SaveArchiveContact)
			route.Post("/companies/{company}/outreach-draft", prospects.Draft)
		})
		route.Get("/companies", accounts.IndexCompanies)
		route.Get("/companies/export", accounts.ExportCompanies)
		route.Post("/companies", accounts.StoreCompany).Precognitive()
		route.Get("/companies/{company}", accounts.ShowCompany)
		route.Put("/companies/{company}", accounts.UpdateCompany).Precognitive()
		route.Delete("/companies/{company}", accounts.DestroyCompany)
	})

	route.Get("/contacts", accounts.IndexContacts)
	route.Get("/contacts/export", accounts.ExportContacts)
	route.Post("/contacts", accounts.StoreContact).Precognitive()
	route.Get("/contacts/{contact}", accounts.ShowContact)
	route.Put("/contacts/{contact}", accounts.UpdateContact).Precognitive()
	route.Delete("/contacts/{contact}", accounts.DestroyContact)

	route.Middleware(web.MiddlewareFunc(tenancy.RequirePartners)).Group(func(route *routing.Router) {
		route.Get("/partners", partners.Index)
		route.Get("/partners/export", partners.Export)
		route.Post("/partners", partners.Store).Precognitive()
		route.Get("/partners/{partner}", partners.Show)
		route.Put("/partners/{partner}", partners.Update).Precognitive()
		route.Delete("/partners/{partner}", partners.Destroy)
		route.Post("/partners/{partner}/products", partners.StoreAuthorization)
		route.Put("/partners/{partner}/products/{authorization}", partners.UpdateAuthorization)
		route.Delete("/partners/{partner}/products/{authorization}", partners.DestroyAuthorization)

		route.Get("/commissions", partners.IndexCommissions)
		route.Get("/commissions/export", partners.ExportCommissions)
		route.Put("/commissions/{commission}", partners.UpdateCommission)

		route.Post("/partners/{partner}/portal-users", portal.Invite)
		route.Delete("/portal-users/{portal_user}", portal.Revoke)
		route.Put("/registrations/{registration}", portal.Decide)
	})

	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("products"))).Group(func(route *routing.Router) {
		route.Get("/products", products.Index)
		route.Get("/products/export", products.Export)
		route.Post("/products", products.Store).Precognitive()
		route.Put("/products/{product}", products.Update).Precognitive()
		route.Delete("/products/{product}", products.Destroy)
	})

	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("tasks"))).Group(func(route *routing.Router) {
		route.Get("/tasks", activities.Index)
		route.Get("/tasks/export", activities.Export)
	})
	route.Post("/timeline", activities.Store)
	route.Post("/captures", activities.Capture)
	route.Post("/captures/voice", assistant.StoreVoiceNote).Timeout(6 * time.Minute)
	route.Put("/timeline/{activity}", activities.Update)
	route.Delete("/timeline/{activity}", activities.Destroy)
	route.Post("/timeline/{activity}/completion", activities.StoreCompletion)
	route.Delete("/timeline/{activity}/completion", activities.DestroyCompletion)

	route.Get("/account", authhandlers.ShowAccount)
	route.Put("/account", authhandlers.UpdateAccount)
	route.Post("/account/avatar", authhandlers.StoreAvatar)
	route.Delete("/account/avatar", authhandlers.DestroyAvatar)
	route.Get("/avatars/{user}", authhandlers.ShowAvatar)
	route.Delete("/account", authhandlers.DestroyAccount)
	route.Post("/account/assistant-links", agents.StoreLink)
	route.Delete("/account/assistant-links/{channel}", agents.DestroyLink)
	route.Put("/account/password", authhandlers.SetPassword)
	route.Delete("/account/password", authhandlers.RemovePassword)
	route.Delete("/account/identities/{identity}", authhandlers.UnlinkIdentity)
	route.Post("/account/two-factor", authhandlers.StoreTwoFactor)
	route.Put("/account/two-factor", authhandlers.ConfirmTwoFactor)
	route.Delete("/account/two-factor", authhandlers.DestroyTwoFactor)
	route.Post("/account/recovery-codes", authhandlers.StoreRecoveryCodes)
	route.Post("/account/passkeys/options", authhandlers.PasskeyRegistrationOptions)
	route.Post("/account/passkeys", authhandlers.StorePasskey)
	route.Delete("/account/passkeys/{passkey}", authhandlers.DestroyPasskey)
	route.Delete("/account/sessions", authhandlers.DestroyOtherSessions)
	route.Delete("/account/sessions/{session}", authhandlers.DestroySession)

	route.Get("/settings/workspace", workspaces.ShowSettings)
	route.Get("/settings/billing", billing.Show)
	route.Put("/settings/billing/plan", billing.UpdatePlan)
	route.Delete("/settings/billing/plan", billing.CancelPendingPlan)
	route.Put("/settings/billing/seats", billing.UpdateExtraSeats)
	route.Put("/settings/workspace", workspaces.UpdateSettings)
	route.Put("/exchange-rates", workspaces.UpdateRate)
	route.Post("/settings/brand", workspaces.UpdateBrand)
	route.Delete("/exchange-rates/{currency}", workspaces.DestroyRate)
	route.Put("/features", workspaces.UpdateFeatures)
	route.Post("/telegram-test", workspaces.StoreTelegramTest)
	route.Put("/members/{member}", workspaces.UpdateMember)
	route.Delete("/members/{member}", workspaces.DestroyMember)
	route.Post("/members/{member}/ownership", workspaces.HandOver)
	route.Delete("/workspace", workspaces.Destroy)
	route.Post("/invitations", workspaces.StoreInvitation)
	route.Delete("/invitations/{invitation}", workspaces.DestroyInvitation)

	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("automations"))).Group(func(route *routing.Router) {
		route.Get("/automations", automationhandlers.Index)
		route.Post("/automations", automationhandlers.Store)
		route.Put("/automations/{automation}", automationhandlers.Update)
		route.Delete("/automations/{automation}", automationhandlers.Destroy)
		route.Post("/sequences", automationhandlers.StoreSequence)
		route.Put("/sequences/{sequence}", automationhandlers.UpdateSequence)
		route.Delete("/sequences/{sequence}", automationhandlers.DestroySequence)
		route.Post("/sequences/{sequence}/enrollments", automationhandlers.StoreEnrollment)
		route.Delete("/enrollments/{enrollment}", automationhandlers.DestroyEnrollment)
	})
	route.Post("/records/{entity}/{record}/ai/summary", assistant.Summarize)
	route.Post("/records/{entity}/{record}/ai/draft", assistant.Draft)
	route.Post("/records/{entity}/{record}/ai/notes", assistant.Notes)
	route.Post("/records/{entity}/{record}/ai/fit", assistant.StoreFit)
	route.Post("/records/{entity}/{record}/ai/recording", assistant.StoreRecording).Timeout(6 * time.Minute)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("deals"))).Post("/deals/{deal}/ai/health", assistant.AssessHealth)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("companies"))).Post("/companies/{company}/enrichment", assistant.Enrich)
	route.Post("/ask", agents.Ask).Timeout(3 * time.Minute)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleAgents))).Group(func(route *routing.Router) {
		route.Get("/suggestions", agents.Index)
		route.Post("/agent-actions/{action}", agents.Store)
		route.Delete("/agent-actions/{action}", agents.Destroy)
		route.Post("/agent-actions/{action}/undo", agents.StoreUndo)
		route.Get("/settings/agents", agents.Agents)
		route.Post("/agents", agents.StoreAgent)
		route.Put("/agents/{agent}", agents.UpdateAgent)
		route.Delete("/agents/{agent}", agents.DestroyAgent)
		route.Post("/agents/{agent}/runs", agents.StoreRun)
		route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleWhatsApp))).Post("/agents/{agent}/simulate", agents.Simulate).Timeout(2 * time.Minute)
	})
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleRecords))).Group(func(route *routing.Router) {
		route.Get("/settings/records", objects.Types)
		route.Post("/record-types", objects.StoreType)
		route.Put("/record-types/{type}", objects.UpdateType)
		route.Delete("/record-types/{type}", objects.DestroyType)
		route.Get("/records", objects.Index)
		route.Post("/records", objects.Store)
		route.Get("/records/{object}", objects.Show)
		route.Put("/records/{object}", objects.Update)
		route.Delete("/records/{object}", objects.Destroy)
	})
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleForms))).Group(func(route *routing.Router) {
		route.Get("/settings/forms", forms.Index)
		route.Post("/forms", forms.Store)
		route.Post("/forms/plan", forms.Plan).Timeout(2 * time.Minute)
		route.Put("/forms/{form}", forms.Update)
		route.Delete("/forms/{form}", forms.Destroy)
	})
	route.Get("/settings/templates", messages.Templates)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleKnowledge))).Group(func(route *routing.Router) {
		route.Get("/settings/knowledge", assistant.Knowledge)
		route.Post("/knowledge", assistant.StoreKnowledge).Timeout(5 * time.Minute).
			Limits(web.Limits{Body: ai.KnowledgeFileBytes + 1<<20, Uploads: ai.KnowledgeFileBytes + 1<<20})
		route.Put("/knowledge/{source}/refresh", assistant.ScheduleKnowledge)
		route.Delete("/knowledge/{source}", assistant.DestroyKnowledge)
	})
	route.Post("/message-templates", messages.StoreTemplate)
	route.Put("/message-templates/{template}", messages.UpdateTemplate)
	route.Delete("/message-templates/{template}", messages.DestroyTemplate)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature("reports"))).Group(func(route *routing.Router) {
		route.Get("/reports", reports.Index)
		route.Post("/reports", reports.Store)
		route.Post("/reports/preview", reports.Preview)
		route.Post("/reports/plan", reports.Plan).Timeout(2 * time.Minute)
		route.Get("/reports/{report}", reports.Show)
		route.Put("/reports/{report}", reports.Update)
		route.Delete("/reports/{report}", reports.Destroy)
	})
	route.Put("/ai", assistant.UpdateSettings)
	route.Post("/setup/plan", assistant.StorePlan).Timeout(3 * time.Minute)
	route.Post("/setup", assistant.StoreSetup)
	route.Post("/contacts/{contact}/consents", privacy.StoreConsent)
	route.Get("/contacts/{contact}/personal-data", privacy.Export)
	route.Delete("/contacts/{contact}/personal-data", privacy.Erase)
	route.Put("/privacy", privacy.UpdateSettings)
	route.Get("/inbox", messages.Inbox)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleWhatsApp))).Group(func(route *routing.Router) {
		route.Get("/inbox/threads/{thread}", messages.ShowThread)
		route.Post("/inbox/threads/{thread}/reply", messages.ReplyThread)
		route.Post("/inbox/threads/{thread}/ai/pause", messages.PauseThreadAI)
		route.Post("/inbox/threads/{thread}/ai/resume", messages.ResumeThreadAI)
		route.Put("/inbox/threads/{thread}/status", messages.UpdateThreadStatus)
		route.Put("/inbox/threads/{thread}/assignment", messages.UpdateThreadAssignment)
	})
	route.Get("/notifications", notificationhandlers.Index)
	route.Get("/notifications/latest", notificationhandlers.Latest)
	route.Post("/notifications/reading", notificationhandlers.ReadAll)
	route.Post("/notifications/{notification}/reading", notificationhandlers.Read)
	route.Delete("/notifications/{notification}/reading", notificationhandlers.Unread)
	route.Put("/notification-preferences", notificationhandlers.UpdatePreference)
	route.Put("/text-alerts", notificationhandlers.UpdateTextAlerts)
	route.Post("/records/{entity}/{record}/messages", messages.Store)
	route.Get("/records/{entity}/{record}/messages/phone/draft", messages.PhoneDraft)
	route.Post("/records/{entity}/{record}/messages/phone", messages.StorePhone)
	route.Get("/mailboxes/{provider}/connect", messages.Connect)
	route.Post("/mailboxes/{mailbox}/sync", messages.SyncNow)
	route.Delete("/mailboxes/{mailbox}", messages.Disconnect)
	route.Put("/messaging", messages.UpdateSettings)
	route.Put("/messaging/{channel}", messages.UpdateChannel)
	route.Post("/messaging/connections", messages.StoreChannelConnection)
	route.Put("/messaging/connections/{connection}", messages.UpdateChannelConnection)
	route.Delete("/messaging/connections/{connection}", messages.DestroyChannelConnection)
	route.Get("/messaging/connections/{connection}/health", messages.WhatsAppSenderHealth)
	route.Get("/messaging/whatsapp/templates", messages.WhatsAppTemplates)
	route.Get("/messaging/whatsapp/campaigns", messages.WhatsAppCampaigns)
	route.Post("/messaging/whatsapp/campaigns", messages.DraftWhatsAppCampaign)
	route.Put("/messaging/whatsapp/campaigns/{campaign}", messages.UpdateWhatsAppCampaign)
	route.Get("/messages/{message}/attachment", messages.WhatsAppAttachment)
	route.Post("/booking-connections", messages.ConnectBooking)
	route.Delete("/booking-connections", messages.DisconnectBooking)
	route.Get("/booking-links", messages.BookingLinks)
	route.Get("/search", records.Search)
	route.Get("/duplicates", records.ShowDuplicates)
	route.Post("/merges", records.StoreMerge)
	route.Post("/bulk", records.StoreBulk)
	route.Post("/views", records.StoreView)
	route.Delete("/views/{view}", records.DestroyView)
	route.Put("/records/{entity}/{record}/fields", records.UpdateValues)
	route.Put("/records/{entity}/{record}/tags", records.UpdateTags)
	route.Post("/records/{entity}/{record}/restoration", records.Restore)
	route.Get("/settings/deleted", records.ShowTrash)
	route.Post("/records/{entity}/{record}/attachments", records.StoreAttachment).Limits(web.Limits{Uploads: 26 << 20})
	route.Get("/attachments/{attachment}", records.ShowAttachment)
	route.Delete("/attachments/{attachment}", records.DestroyAttachment)
	route.Get("/settings/fields", records.ShowFields)
	route.Post("/fields", records.StoreField)
	route.Put("/fields/{field}", records.UpdateField)
	route.Delete("/fields/{field}", records.DestroyField)
	route.Post("/tags", records.StoreTag)
	route.Put("/tags/{tag}", records.UpdateTag)
	route.Delete("/tags/{tag}", records.DestroyTag)

	route.Get("/settings/access", access.Show)
	route.Put("/visibility", access.UpdateVisibility)
	route.Post("/teams", access.StoreTeam)
	route.Put("/teams/{team}", access.UpdateTeam)
	route.Delete("/teams/{team}", access.DestroyTeam)
	route.Post("/tokens", access.StoreToken)
	route.Delete("/tokens/{token}", access.DestroyToken)
	route.Post("/webhooks", access.StoreWebhook)
	route.Put("/webhooks/{webhook}", access.UpdateWebhook)
	route.Delete("/webhooks/{webhook}", access.DestroyWebhook)
	route.Post("/webhook-deliveries/{delivery}/retry", access.RetryDelivery)

	route.Get("/settings/imports", imports.History)
	route.Delete("/imports/{import}", imports.Undo)

	route.Get("/import/{kind}", imports.New)
	route.Get("/import/{kind}/template", imports.Template)
	route.Post("/import/{kind}", imports.Upload)
	route.Get("/import/{kind}/{draft}", imports.Review)
	route.Post("/import/{kind}/{draft}/check", imports.Check).Limits(web.Limits{Body: 10 << 20, Fields: web.NoLimit})
	route.Post("/import/{kind}/{draft}", imports.Commit).Limits(web.Limits{Body: 10 << 20, Fields: web.NoLimit}).Timeout(2 * time.Minute)
	route.Middleware(web.MiddlewareFunc(tenancy.RequireFeature(models.ModuleDeals))).Group(func(route *routing.Router) {
		route.Get("/settings/pipelines", pipelines.Index)
		route.Post("/pipelines", pipelines.Store)
		route.Post("/close-reasons", pipelines.StoreReason)
		route.Post("/close-reasons/usual", pipelines.StoreUsualReasons)
		route.Delete("/close-reasons/{reason}", pipelines.DestroyReason)
		route.Put("/pipelines/{pipeline}", pipelines.Update)
		route.Delete("/pipelines/{pipeline}", pipelines.Destroy)
		route.Post("/pipelines/{pipeline}/stages", pipelines.StoreStage)
		route.Put("/pipelines/{pipeline}/stage-order", pipelines.ReorderStages)
		route.Put("/stages/{stage}", pipelines.UpdateStage)
		route.Delete("/stages/{stage}", pipelines.DestroyStage)
	})
}

func Bare(route *routing.Router, cfg *config.Config) {
	route.Get("/up", status.Show)
	route.Get("/status", status.Show)
	route.Post("/hooks/reach/{workspace}", messages.ReachHook)
	route.Get("/hooks/sms/noriasms/{workspace}", messages.SMSHook)
	route.Get("/hooks/whatsapp/{workspace}", messages.NativeWhatsAppVerify)
	route.Post("/hooks/whatsapp/{workspace}", messages.NativeWhatsAppHook).Limits(web.Limits{Body: 1 << 20})
	route.Get("/hooks/whatsapp/assistant", agents.WhatsAppAssistantVerify)
	route.Post("/hooks/whatsapp/assistant", agents.WhatsAppAssistantHook).Limits(web.Limits{Body: 1 << 20})
	route.Post("/hooks/assistant", agents.AssistantHook)
	route.Post(telegram.AssistantWebhookPath, agents.TelegramHook).Limits(web.Limits{Body: 1 << 20})
	route.Post("/hooks/calcom/{workspace}/{connection}", messages.CalcomHook)
	route.Get("/.well-known/oauth-protected-resource", access.ProtectedResource)
	route.Get("/.well-known/oauth-protected-resource/mcp", access.ProtectedResource)
	route.Get("/.well-known/oauth-authorization-server", access.AuthorizationServer)
	route.Post("/oauth/register", access.Register)
	route.Post("/oauth/token", access.IssueOAuthToken)
	route.Get("/mcp", mcp.Refuse)
	route.Middleware(api.Authenticate(events.SourceMCP, models.AbilityRead, models.AbilityWrite)).Post("/mcp", mcp.Handle)

}
