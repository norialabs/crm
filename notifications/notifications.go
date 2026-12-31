package notifications

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/mail"
	"go.laravel.com/model"
	"go.laravel.com/notification"
	"go.laravel.com/urls"

	"app/channels"
	"app/mails"
	"app/models"
	"app/money"
	"app/telegram"
	"app/tenancy"
)

type WorkspaceAlert struct {
	Message telegram.Message
}

func (n WorkspaceAlert) Messages(ctx context.Context, workspace *models.Workspace) (notification.Messages, error) {
	return notification.Messages{Channels: []any{n.Message}}, nil
}

func Settle(ctx context.Context, err error) {
	if err != nil {
		laravel.Report(ctx, err)
	}
}

func Alert(ctx context.Context, workspace models.Workspace, topic models.AlertTopic, message telegram.Message) error {
	if workspace.TelegramChat == nil || strings.TrimSpace(*workspace.TelegramChat) == "" {
		return nil
	}

	return notification.Queue(ctx, WorkspaceAlert{Message: message.InTopic(workspace.TelegramThread(topic))}, &workspace)
}

func TelegramCheck(ctx context.Context, workspace models.Workspace, open telegram.Button) (string, error) {
	if workspace.TelegramChat == nil || strings.TrimSpace(*workspace.TelegramChat) == "" {
		return "telegram_chat", errors.New("Save a Telegram chat first.")
	}
	chat := *workspace.TelegramChat

	routed := 0
	for _, topic := range models.AlertTopics() {
		if workspace.TelegramThread(topic) > 0 {
			routed++
		}
	}
	line := "Deals won and lost, new deals, commission and new team members will be posted here."
	if routed > 0 {
		line = "Each kind of alert is posted in its own topic; anything without one comes here."
	}
	connected := telegram.Titled("🔔", "Noria CRM is connected").Headline(workspace.Name).Line(line).Button(open.Label, open.URL)
	if err := telegram.SendNow(ctx, chat, connected); err != nil {
		return "telegram_chat", err
	}

	for _, topic := range models.AlertTopics() {
		thread := workspace.TelegramThread(topic)
		if thread == 0 || !workspace.PartnersEnabled && topic.ForPartners() {
			continue
		}
		message := telegram.Titled("📌", "This topic gets Noria CRM alerts").Line(topic.Describe()).InTopic(thread)
		if err := telegram.SendNow(ctx, chat, message); err != nil {
			return topic.Column(), err
		}
	}

	return "", nil
}

func Welcome(ctx context.Context, user models.User, workspace models.Workspace) error {
	return mail.To(recipient(user)).Queue(ctx, mails.WelcomeEmail{
		From:      mails.From(ctx, workspace.Name),
		Name:      firstName(user.Name),
		Email:     user.Email,
		Workspace: workspace.Name,
		URL:       link(ctx, workspace, ""),
	})
}

func Invitation(ctx context.Context, invitation models.Invitation, token string, inviter models.User, workspace models.Workspace) error {
	role := roleName(invitation.Role)
	article := "a"
	if strings.IndexAny(role, "aeiou") == 0 {
		article = "an"
	}

	return mail.Use("secure").To(mail.Addr(invitation.Email)).Queue(ctx, mails.InvitationEmail{
		From:      mails.From(ctx, workspace.Name),
		Inviter:   inviter.Name,
		Workspace: workspace.Name,
		Role:      role,
		Article:   article,
		Email:     invitation.Email,
		Expires:   day(invitation.ExpiresAt, workspace.Timezone),
		URL:       urls.To(ctx, "/invitations/"+token),
	})
}

func SignInCode(ctx context.Context, email, code string, minutes int, url string) error {
	return mail.Use("signin").To(mail.Addr(email)).Queue(ctx, mails.SignInCodeEmail{
		Code:    code,
		Email:   email,
		Minutes: minutes,
		URL:     url,
	})
}

func ResetLink(ctx context.Context, user models.User, url string) error {
	return mail.Use("secure").To(recipient(user)).Queue(ctx, mails.ResetPasswordEmail{
		Name:    firstName(user.Name),
		Email:   user.Email,
		Minutes: 60,
		URL:     url,
	})
}

func AccountDeleted(ctx context.Context, user models.User) error {
	return mail.Use("secure").To(recipient(user)).Queue(ctx, mails.AccountDeletedEmail{
		Name:      firstName(user.Name),
		Email:     user.Email,
		DeletedAt: date.Now(ctx).UTC().Format("2 Jan 2006, 15:04") + " UTC",
	})
}

func PasswordChanged(ctx context.Context, user models.User, change string) error {
	return mail.To(recipient(user)).Queue(ctx, mails.PasswordChangedEmail{
		Name:      firstName(user.Name),
		Change:    change,
		Email:     user.Email,
		ChangedAt: date.Now(ctx).UTC().Format("2 Jan 2006, 15:04") + " UTC",
		ResetURL:  urls.To(ctx, "/forgot-password"),
	})
}

func WorkspaceClosing(ctx context.Context, workspace models.Workspace, requester models.User, purgeOn time.Time) error {
	owners, err := tenancy.RunValue(tenancy.Without(ctx), workspace.ID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("role", models.RoleOwner).
			Scope(models.LiveMemberships).
			Get(ctx)
	})
	if err != nil {
		return err
	}

	for _, owner := range owners {
		err := mail.To(recipient(*owner.User)).Queue(ctx, mails.WorkspaceClosingEmail{
			From:      mails.From(ctx, workspace.Name),
			Name:      firstName(owner.User.Name),
			Requester: requester.Name,
			Workspace: workspace.Name,
			PurgeOn:   purgeOn.Format("2 Jan 2006"),
			URL:       urls.To(ctx, "/workspaces?all=1"),
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func MemberJoined(ctx context.Context, workspaceID uuid.UUID, member models.User, role models.Role, inviterID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	inviter, err := model.Find[models.User](ctx, inviterID)
	if err != nil && !db.IsNotFound(err) {
		return err
	}

	if err == nil && inviter.ID != member.ID {
		err := notify(ctx, workspace, inviter, KindMemberJoined, Notice{
			Title: member.Name + " joined " + workspace.Name,
			Body:  "As " + roleName(role),
			Path:  "/settings/workspace",
		}, mails.MemberJoinedEmail{
			From:        mails.From(ctx, workspace.Name),
			Name:        firstName(inviter.Name),
			Member:      member.Name,
			MemberEmail: member.Email,
			Role:        roleName(role),
			Workspace:   workspace.Name,
			URL:         link(ctx, workspace, "/settings/workspace"),
		})
		if err != nil {
			return err
		}
	}

	return Alert(ctx, workspace, models.AlertTeam, telegram.Titled("👋", "New team member").
		Headline(member.Name).
		Field("Role", roleName(role)).
		Field("Email", member.Email).
		Button("View team", link(ctx, workspace, "/settings/workspace")))
}

func DealCreated(ctx context.Context, workspaceID, dealID, actorID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, dealID)
	if err != nil {
		return err
	}

	actor, err := model.Find[models.User](ctx, actorID)
	if err != nil {
		return err
	}

	if deal.OwnerID != actorID {
		if err := assigned(ctx, workspace, deal, actor); err != nil {
			return err
		}
	}

	message := telegram.Titled("📥", "New deal").
		Headline(deal.Title).
		Line(cmp.Or(deal.company, "No company yet")).
		Gap().
		Figure("Value", money.Display(deal.ValueMinor, deal.Currency)).
		Field("Stage", deal.PipelineStage.Name).
		Field("Owner", deal.Owner.Name)

	if deal.Partner != nil {
		message = message.Field("Sourced by", deal.Partner.Name)
	}

	return Alert(ctx, workspace, models.AlertDeals, message.Button("Open deal", deal.url))
}

func DealReassigned(ctx context.Context, workspaceID, dealID, actorID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, dealID)
	if err != nil {
		return err
	}

	if deal.OwnerID == actorID {
		return nil
	}

	actor, err := model.Find[models.User](ctx, actorID)
	if err != nil {
		return err
	}

	return assigned(ctx, workspace, deal, actor)
}

func DealWon(ctx context.Context, workspaceID, dealID, actorID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, dealID)
	if err != nil {
		return err
	}

	commission, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (*models.Commission, error) {
		commission, err := model.Query[models.Commission]().
			WhereEq("workspace_id", workspaceID).
			WhereEq("deal_id", dealID).
			Scope(models.LiveCommissions).
			OrderByDesc("created_at").
			OrderByDesc("id").
			First(ctx)
		if db.IsNotFound(err) {
			return nil, nil
		}

		return &commission, err
	})
	if err != nil {
		return err
	}

	value := money.Display(deal.ValueMinor, deal.Currency)
	var commissionText string
	if commission != nil {
		commissionText = fmt.Sprintf("%s at %s", money.Display(commission.AmountMinor, commission.Currency), money.DisplayBps(commission.RateBps))
	}
	closedAt := date.Now(ctx)
	if deal.ClosedAt != nil {
		closedAt = *deal.ClosedAt
	}
	closedOn := day(closedAt, workspace.Timezone)

	recipients, err := managers(ctx, workspaceID)
	if err != nil {
		return err
	}
	if !containsUser(recipients, deal.Owner.ID) {
		recipients = append(recipients, *deal.Owner)
	}

	var partnerName string
	if deal.Partner != nil {
		partnerName = deal.Partner.Name
	}

	for _, user := range recipients {
		if user.ID == actorID {
			continue
		}

		err := notify(ctx, workspace, user, KindDealWon, Notice{
			Title: deal.Owner.Name + " won " + deal.Title,
			Body:  value,
			Path:  "/deals/" + deal.ID.String(),
		}, mails.DealWonEmail{
			From:       mails.From(ctx, workspace.Name),
			Name:       firstName(user.Name),
			Owner:      deal.Owner.Name,
			Deal:       deal.Title,
			Company:    deal.company,
			Value:      value,
			ClosedOn:   closedOn,
			Partner:    partnerName,
			Commission: commissionText,
			Workspace:  workspace.Name,
			URL:        deal.url,
		})
		if err != nil {
			return err
		}
	}

	message := telegram.Titled("🏆", "Deal won").
		Headline(deal.Title).
		Line(cmp.Or(deal.company, "No company")).
		Gap().
		Figure("Value", value).
		Field("Owner", deal.Owner.Name)

	if deal.Partner != nil && commission != nil {
		message = message.Field("Partner", fmt.Sprintf("%s (commission %s)", deal.Partner.Name, commissionText))
	}

	if err := Alert(ctx, workspace, models.AlertDeals, message.Button("Open deal", deal.url)); err != nil {
		return err
	}

	if commission != nil {
		return commissionAccrued(ctx, workspace, deal, *commission)
	}

	return nil
}

func DealLost(ctx context.Context, workspaceID, dealID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, dealID)
	if err != nil {
		return err
	}

	message := telegram.Titled("🔻", "Deal lost").
		Headline(deal.Title).
		Line(cmp.Or(deal.company, "No company")).
		Gap().
		Figure("Value", money.Display(deal.ValueMinor, deal.Currency)).
		Field("Owner", deal.Owner.Name)

	if deal.LostReason != nil {
		message = message.Field("Reason", *deal.LostReason)
	}

	return Alert(ctx, workspace, models.AlertDeals, message.Button("Open deal", deal.url))
}

func CommissionPaid(ctx context.Context, workspaceID, commissionID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	commission, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Commission, error) {
		return model.Query[models.Commission]().
			With("partner", "deal").
			WhereEq("workspace_id", workspaceID).
			WhereEq("id", commissionID).
			First(ctx)
	})
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, commission.DealID)
	if err != nil {
		return err
	}

	amount := money.Display(commission.AmountMinor, commission.Currency)
	paidAt := date.Now(ctx)
	if commission.PaidAt != nil {
		paidAt = *commission.PaidAt
	}

	var reference string
	if commission.Reference != nil {
		reference = *commission.Reference
	}

	if commission.Partner.Email != nil {
		err := mail.To(mail.Addr(*commission.Partner.Email, commission.Partner.Name)).Queue(ctx, mails.CommissionPaidEmail{
			From:      mails.From(ctx, workspace.Name),
			Partner:   commission.Partner.Name,
			Workspace: workspace.Name,
			Deal:      commission.Deal.Title,
			Company:   deal.company,
			Amount:    amount,
			Reference: reference,
			PaidOn:    day(paidAt, workspace.Timezone),
		})
		if err != nil {
			return err
		}
	}

	message := telegram.Titled("✅", "Commission paid").
		Headline(commission.Partner.Name).
		Line(commission.Deal.Title).
		Gap().
		Figure("Amount", amount)

	if commission.Reference != nil {
		message = message.Field("Reference", reference)
	}

	return Alert(ctx, workspace, models.AlertCommissions, message.Button("Open commissions", link(ctx, workspace, "/commissions")))
}

func TaskDigests(ctx context.Context, workspace models.Workspace) (int, error) {
	location, err := time.LoadLocation(workspace.Timezone)
	if err != nil {
		return 0, err
	}

	local := date.Now(ctx).In(location)
	startOfToday := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, location)
	endOfToday := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, location)

	type digestData struct {
		tasks   []models.Activity
		members []models.Membership
	}

	data, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (digestData, error) {
		tasks, err := model.Query[models.Activity]().
			With("deal", "company", "contact", "partner").
			WhereEq("workspace_id", workspace.ID).
			Scope(models.OpenTasks).
			WhereLt("due_at", endOfToday).
			OrderBy("due_at").
			OrderBy("id").
			Get(ctx)
		if err != nil {
			return digestData{}, err
		}

		members, err := model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", workspace.ID).
			Scope(models.LiveMemberships).
			Get(ctx)

		return digestData{tasks: tasks, members: members}, err
	})
	if err != nil {
		return 0, err
	}

	sent := 0

	for _, membership := range data.members {
		var overdue, today []mails.TaskLine

		for _, task := range data.tasks {
			if task.AssigneeID == nil || *task.AssigneeID != membership.UserID || task.DueAt == nil {
				continue
			}

			line := mails.TaskLine{
				Subject: task.Subject,
				About:   about(task),
				Due:     task.DueAt.In(location).Format("2 Jan, 15:04"),
				URL:     link(ctx, workspace, aboutPath(task)),
			}

			if task.DueAt.Before(startOfToday) {
				overdue = append(overdue, line)
			} else {
				today = append(today, line)
			}
		}

		if len(overdue)+len(today) == 0 {
			continue
		}
		preference, err := preferenceFor(ctx, workspace.ID, membership.UserID, KindTaskDigest)
		if err != nil {
			return sent, err
		}
		if !preference.Email {
			continue
		}

		err = mail.To(recipient(*membership.User)).Queue(ctx, mails.TaskDigestEmail{
			From:      mails.From(ctx, workspace.Name),
			Name:      firstName(membership.User.Name),
			Workspace: workspace.Name,
			Timezone:  workspace.Timezone,
			Overdue:   overdue,
			Today:     today,
			URL:       link(ctx, workspace, "/tasks"),
		})
		if err != nil {
			return sent, err
		}

		sent++
	}

	return sent, nil
}

type dealContext struct {
	models.Deal
	company string
	contact string
	url     string
}

func QuoteAccepted(ctx context.Context, workspaceID, quoteID uuid.UUID) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	quote, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Quote, error) {
		return model.Query[models.Quote]().WhereEq("workspace_id", workspaceID).WhereEq("id", quoteID).First(ctx)
	})
	if err != nil {
		return err
	}

	deal, err := loadDeal(ctx, workspace, quote.DealID)
	if err != nil {
		return err
	}

	recipients, err := managers(ctx, workspaceID)
	if err != nil {
		return err
	}
	if !containsUser(recipients, deal.Owner.ID) {
		recipients = append(recipients, *deal.Owner)
	}

	total := money.Display(quote.TotalMinor, quote.Currency)
	signer := ""
	if quote.AcceptedName != nil {
		signer = *quote.AcceptedName
	}
	url := link(ctx, workspace, "/quotes/"+quote.ID.String())

	for _, user := range recipients {
		err := notify(ctx, workspace, user, KindQuoteAnswered, Notice{
			Title: quote.Reference() + " for " + deal.Title + " was accepted",
			Body:  "Signed by " + cmp.Or(signer, "the buyer"),
			Path:  "/quotes/" + quote.ID.String(),
		}, mails.QuoteAcceptedEmail{
			From:      mails.From(ctx, workspace.Name),
			Name:      firstName(user.Name),
			Reference: quote.Reference(),
			Deal:      deal.Title,
			Total:     total,
			Signer:    signer,
			Workspace: workspace.Name,
			URL:       url,
		})
		if err != nil {
			return err
		}
	}

	return Alert(ctx, workspace, models.AlertDeals, telegram.Titled("✅", "Quote accepted").
		Headline(quote.Reference()+" for "+deal.Title).
		Figure("Total", total).
		Field("Signed by", signer).
		Button("Open quote", url))
}

func loadDeal(ctx context.Context, workspace models.Workspace, dealID uuid.UUID) (dealContext, error) {
	deal, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().
			With("owner", "company", "contact", "partner", "pipeline_stage").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("id", dealID).
			First(ctx)
	})
	if err != nil {
		return dealContext{}, err
	}

	loaded := dealContext{Deal: deal, url: link(ctx, workspace, "/deals/"+deal.ID.String())}
	if deal.Company != nil {
		loaded.company = deal.Company.Name
	}
	if deal.Contact != nil {
		loaded.contact = deal.Contact.FullName()
	}

	return loaded, nil
}

func assigned(ctx context.Context, workspace models.Workspace, deal dealContext, actor models.User) error {
	var partner, expectedClose string
	if deal.Partner != nil {
		partner = deal.Partner.Name
	}
	if deal.ExpectedCloseOn != nil {
		expectedClose = deal.ExpectedCloseOn.Format("2 Jan 2006")
	}

	return notify(ctx, workspace, *deal.Owner, KindDealAssigned, Notice{
		Title: actor.Name + " handed you " + deal.Title,
		Body:  cmp.Or(deal.company, money.Display(deal.ValueMinor, deal.Currency)),
		Path:  "/deals/" + deal.ID.String(),
	}, mails.DealAssignedEmail{
		From:          mails.From(ctx, workspace.Name),
		Name:          firstName(deal.Owner.Name),
		Assigner:      actor.Name,
		Deal:          deal.Title,
		Company:       deal.company,
		Contact:       deal.contact,
		Partner:       partner,
		Value:         money.Display(deal.ValueMinor, deal.Currency),
		Stage:         fmt.Sprintf("%s stage, %d%% likely", deal.PipelineStage.Name, deal.PipelineStage.Probability),
		ExpectedClose: expectedClose,
		Workspace:     workspace.Name,
		URL:           deal.url,
	})
}

func commissionAccrued(ctx context.Context, workspace models.Workspace, deal dealContext, commission models.Commission) error {
	if deal.Partner == nil {
		return nil
	}

	amount := money.Display(commission.AmountMinor, commission.Currency)
	rate := money.DisplayBps(commission.RateBps)
	base := money.Display(commission.BaseMinor, commission.Currency)
	url := link(ctx, workspace, "/commissions?partner="+deal.Partner.ID.String())

	recipients, err := managers(ctx, workspace.ID)
	if err != nil {
		return err
	}

	for _, manager := range recipients {
		err := notify(ctx, workspace, manager, KindCommissionApproval, Notice{
			Title: amount + " commission for " + deal.Partner.Name + " waits for approval",
			Body:  deal.Title,
			Path:  "/commissions?partner=" + deal.Partner.ID.String(),
		}, mails.CommissionApprovalEmail{
			From:      mails.From(ctx, workspace.Name),
			Name:      firstName(manager.Name),
			Partner:   deal.Partner.Name,
			Deal:      deal.Title,
			Company:   deal.company,
			Amount:    amount,
			Rate:      rate,
			Base:      base,
			Workspace: workspace.Name,
			URL:       url,
		})
		if err != nil {
			return err
		}
	}

	return Alert(ctx, workspace, models.AlertCommissions, telegram.Titled("💰", "Commission accrued").
		Headline(deal.Partner.Name).
		Line(deal.Title).
		Gap().
		Figure("Commission", amount).
		Field("Rate", rate+" of "+base).
		Muted("Waiting for an owner or admin to approve it").
		Button("Review commissions", url))
}

func managers(ctx context.Context, workspaceID uuid.UUID) ([]models.User, error) {
	memberships, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("user").
			WhereEq("workspace_id", workspaceID).
			Scope(models.LiveMemberships).
			WhereIn("role", []models.Role{models.RoleOwner, models.RoleAdmin}).
			OrderBy("created_at").
			OrderBy("id").
			Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	users := make([]models.User, 0, len(memberships))
	for _, membership := range memberships {
		users = append(users, *membership.User)
	}

	return users, nil
}

func about(task models.Activity) string {
	switch {
	case task.Deal != nil:
		return task.Deal.Title
	case task.Company != nil:
		return task.Company.Name
	case task.Contact != nil:
		return task.Contact.FullName()
	case task.Partner != nil:
		return task.Partner.Name
	}

	return ""
}

func aboutPath(task models.Activity) string {
	switch {
	case task.DealID != nil:
		return "/deals/" + task.DealID.String()
	case task.CompanyID != nil:
		return "/companies/" + task.CompanyID.String()
	case task.ContactID != nil:
		return "/contacts/" + task.ContactID.String()
	case task.PartnerID != nil:
		return "/partners/" + task.PartnerID.String()
	}

	return "/tasks"
}

func recipient(user models.User) mail.Address {
	return mail.Addr(user.Email, user.Name)
}

func containsUser(users []models.User, id uuid.UUID) bool {
	for _, user := range users {
		if user.ID == id {
			return true
		}
	}

	return false
}

func link(ctx context.Context, workspace models.Workspace, rest string) string {
	return urls.To(ctx, tenancy.Link(workspace.ID, rest))
}

func day(moment time.Time, timezone string) string {
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return moment.Format("2 Jan 2006")
	}

	return moment.In(location).Format("2 Jan 2006")
}

func firstName(name string) string {
	if fields := strings.Fields(name); len(fields) > 0 {
		return fields[0]
	}

	return name
}

func roleName(role models.Role) string {
	return string(role)
}

type Kind string

const (
	KindDealAssigned          Kind = "deal_assigned"
	KindDealWon               Kind = "deal_won"
	KindDealStalled           Kind = "deal_stalled"
	KindTaskOverdue           Kind = "task_overdue"
	KindQuoteAnswered         Kind = "quote_answered"
	KindCommissionApproval    Kind = "commission_approval"
	KindMemberJoined          Kind = "member_joined"
	KindMention               Kind = "mention"
	KindTaskDigest            Kind = "task_digest"
	KindBooking               Kind = "booking"
	KindDailyBrief            Kind = "daily_brief"
	KindMeetingPrep           Kind = "meeting_prep"
	KindAgentReport           Kind = "agent_report"
	KindLeadReceived          Kind = "lead_received"
	KindQuoteApproval         Kind = "quote_approval"
	KindWhatsAppHandoff       Kind = "whatsapp_handoff"
	KindWhatsAppLeadQualified Kind = "whatsapp_lead_qualified"
	KindBillingAlert          Kind = "billing_alert"
)

type KindInfo struct {
	Kind        Kind   `json:"kind"`
	Label       string `json:"label"`
	OffersInApp bool   `json:"offers_in_app"`
	OffersEmail bool   `json:"offers_email"`
	OffersText  bool   `json:"offers_text"`
	inApp       bool
	email       bool
}

var Kinds = []KindInfo{
	{Kind: KindDealAssigned, Label: "A deal is handed to you", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindDealWon, Label: "A deal is won", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindDealStalled, Label: "Your deal goes quiet in its stage", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true},
	{Kind: KindTaskOverdue, Label: "Your task is overdue", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true},
	{Kind: KindQuoteAnswered, Label: "A quote is accepted or declined", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindCommissionApproval, Label: "Commission waits for approval", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindMemberJoined, Label: "Someone you invited joins", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindMention, Label: "Someone mentions you", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindBooking, Label: "Someone books, moves or cancels time with you", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true},
	{Kind: KindTaskDigest, Label: "Morning list of your tasks", OffersEmail: true, email: true},
	{Kind: KindDailyBrief, Label: "The assistant's morning brief", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindMeetingPrep, Label: "A brief before each of your meetings", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true},
	{Kind: KindQuoteApproval, Label: "A quote waits for approval, or yours is answered", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindLeadReceived, Label: "A new lead from a form is yours", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindAgentReport, Label: "An agent you run reports back", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true},
	{Kind: KindWhatsAppHandoff, Label: "A WhatsApp chat needs a person", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindWhatsAppLeadQualified, Label: "A WhatsApp lead is qualified", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
	{Kind: KindBillingAlert, Label: "Subscription grace period or suspension", OffersInApp: true, OffersEmail: true, OffersText: true, inApp: true, email: true},
}

func Deliver(ctx context.Context, workspace models.Workspace, user models.User, kind Kind, notice Notice) error {
	return notify(ctx, workspace, user, kind, notice, nil)
}

type Preference struct {
	KindInfo
	InApp    bool `json:"in_app"`
	Email    bool `json:"email"`
	SMS      bool `json:"sms"`
	WhatsApp bool `json:"whatsapp"`
	Telegram bool `json:"telegram"`
}

type Choice struct {
	InApp, Email, SMS, WhatsApp, Telegram bool
}

type TextChannels struct {
	SMS      bool `json:"sms"`
	WhatsApp bool `json:"whatsapp"`
	Telegram bool `json:"telegram"`
}

func TextChannelsFor(ctx context.Context, workspace models.Workspace, user models.User) TextChannels {
	hasPhone := user.Phone != nil && *user.Phone != ""

	return TextChannels{
		SMS:      workspace.SMSAlerts && hasPhone && channels.Platform(ctx, models.ChannelSMS).Provider != "",
		WhatsApp: workspace.WhatsAppAlerts && hasPhone && WhatsAppReady(ctx),
		Telegram: user.TelegramChat != nil,
	}
}

func WhatsAppReady(ctx context.Context) bool {
	return channels.WhatsAppAlert(ctx).Name != ""
}

type Notice struct {
	Title string
	Body  string
	Path  string
}

const readNotificationDays = 90

func kindInfo(kind Kind) (KindInfo, bool) {
	for _, info := range Kinds {
		if info.Kind == kind {
			return info, true
		}
	}

	return KindInfo{}, false
}

func PreferencesOf(ctx context.Context, workspaceID, userID uuid.UUID) ([]Preference, error) {
	stored, err := tenancy.RunValue(tenancy.Without(ctx), workspaceID, func(ctx context.Context) ([]models.NotificationPreference, error) {
		return model.Query[models.NotificationPreference]().WhereEq("workspace_id", workspaceID).WhereEq("user_id", userID).Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	preferences := make([]Preference, 0, len(Kinds))
	for _, info := range Kinds {
		preference := Preference{KindInfo: info, InApp: info.inApp, Email: info.email}
		for _, saved := range stored {
			if Kind(saved.Kind) == info.Kind {
				preference.InApp = saved.InApp && info.OffersInApp
				preference.Email = saved.Email && info.OffersEmail
				preference.SMS = saved.SMS && info.OffersText
				preference.WhatsApp = saved.WhatsApp && info.OffersText
				preference.Telegram = saved.Telegram && info.OffersText
			}
		}
		preferences = append(preferences, preference)
	}

	return preferences, nil
}

func preferenceFor(ctx context.Context, workspaceID, userID uuid.UUID, kind Kind) (Preference, error) {
	preferences, err := PreferencesOf(ctx, workspaceID, userID)
	if err != nil {
		return Preference{}, err
	}
	for _, preference := range preferences {
		if preference.Kind == kind {
			return preference, nil
		}
	}

	return Preference{}, fmt.Errorf("unknown notification kind %s", kind)
}

func SavePreference(ctx context.Context, workspaceID, userID uuid.UUID, kind Kind, choice Choice) error {
	info, ok := kindInfo(kind)
	if !ok {
		return fmt.Errorf("unknown notification kind %s", kind)
	}
	values := db.Values{
		"in_app":   choice.InApp && info.OffersInApp,
		"email":    choice.Email && info.OffersEmail,
		"sms":      choice.SMS && info.OffersText,
		"whatsapp": choice.WhatsApp && info.OffersText,
		"telegram": choice.Telegram && info.OffersText,
	}

	return tenancy.Run(tenancy.Without(ctx), workspaceID, func(ctx context.Context) error {
		saved, err := model.Query[models.NotificationPreference]().
			WhereEq("workspace_id", workspaceID).WhereEq("user_id", userID).WhereEq("kind", string(kind)).First(ctx)
		if err == nil {
			return model.Update(ctx, &saved, values)
		}
		if !db.IsNotFound(err) {
			return err
		}

		saved = models.NotificationPreference{
			WorkspaceID: workspaceID, UserID: userID, Kind: string(kind),
			InApp: values["in_app"].(bool), Email: values["email"].(bool), SMS: values["sms"].(bool), WhatsApp: values["whatsapp"].(bool),
			Telegram: values["telegram"].(bool),
		}

		return model.Create(ctx, &saved)
	})
}

func WhatsAppHandoff(ctx context.Context, workspace models.Workspace, thread models.WhatsAppThread, contact *models.Contact, deal *models.Deal, reason, urgency string, assigneeID *uuid.UUID) error {
	who := thread.ContactPhone
	if contact != nil && strings.TrimSpace(contact.FullName()) != "" {
		who = contact.FullName()
	} else if thread.ContactName != nil && strings.TrimSpace(*thread.ContactName) != "" {
		who = *thread.ContactName
	}
	title := "WhatsApp handoff: " + who
	body := cmp.Or(strings.TrimSpace(reason), "The conversation needs a person.")
	if urgency != "" {
		body = "[" + strings.ToUpper(urgency) + "] " + body
	}
	path := "/inbox?thread=" + thread.ID.String()
	recipients, err := whatsappRecipients(ctx, workspace.ID, assigneeID)
	if err != nil {
		return err
	}
	for _, user := range recipients {
		if err := notify(ctx, workspace, user, KindWhatsAppHandoff, Notice{Title: title, Body: body, Path: path}, nil); err != nil {
			return err
		}
	}
	message := telegram.Titled("🙋", "WhatsApp handoff").Headline(who).Line(body)
	if deal != nil {
		message = message.Gap().Field("Deal", deal.Title)
	}
	return Alert(ctx, workspace, models.AlertDeals, message.Button("Open chat", link(ctx, workspace, path)))
}

func WhatsAppLeadQualified(ctx context.Context, workspace models.Workspace, thread models.WhatsAppThread, contact *models.Contact, deal *models.Deal, score int, summary string, assigneeID *uuid.UUID) error {
	who := thread.ContactPhone
	if contact != nil && strings.TrimSpace(contact.FullName()) != "" {
		who = contact.FullName()
	} else if thread.ContactName != nil && strings.TrimSpace(*thread.ContactName) != "" {
		who = *thread.ContactName
	}
	title := fmt.Sprintf("Qualified lead: %s", who)
	if score > 0 {
		title = fmt.Sprintf("Qualified lead (%d/100): %s", score, who)
	}
	body := cmp.Or(strings.TrimSpace(summary), "Qualified through WhatsApp AI responder.")
	path := "/inbox?thread=" + thread.ID.String()
	recipients, err := whatsappRecipients(ctx, workspace.ID, assigneeID)
	if err != nil {
		return err
	}
	for _, user := range recipients {
		if err := notify(ctx, workspace, user, KindWhatsAppLeadQualified, Notice{Title: title, Body: body, Path: path}, nil); err != nil {
			return err
		}
	}
	message := telegram.Titled("✅", "Qualified WhatsApp lead").Headline(who).Line(body)
	if score > 0 {
		message = message.Gap().Field("Score", fmt.Sprintf("%d/100", score))
	}
	if deal != nil {
		message = message.Field("Deal", deal.Title)
	}
	return Alert(ctx, workspace, models.AlertDeals, message.Button("Open chat", link(ctx, workspace, path)))
}

func whatsappRecipients(ctx context.Context, workspaceID uuid.UUID, assigneeID *uuid.UUID) ([]models.User, error) {
	if assigneeID != nil {
		user, err := model.Find[models.User](tenancy.Without(ctx), *assigneeID)
		if err == nil && user.RetiredAt == nil {
			return []models.User{user}, nil
		}
	}
	return managers(ctx, workspaceID)
}

func notify(ctx context.Context, workspace models.Workspace, user models.User, kind Kind, notice Notice, email mail.Mailable) error {
	preference, err := preferenceFor(ctx, workspace.ID, user.ID, kind)
	if err != nil {
		return err
	}

	if preference.InApp {
		err := tenancy.Run(tenancy.Without(ctx), workspace.ID, func(ctx context.Context) error {
			row := models.Notification{
				WorkspaceID: workspace.ID, UserID: user.ID, Kind: string(kind),
				Title: clip(notice.Title, 256), Body: optionalText(clip(notice.Body, 512)), URL: tenancy.Link(workspace.ID, notice.Path),
			}

			return model.Create(ctx, &row)
		})
		if err != nil {
			return err
		}
	}

	if preference.Email {
		if email == nil {
			email = mails.NoticeEmail{
				From: mails.From(ctx, workspace.Name), Name: firstName(user.Name), Title: notice.Title, Body: notice.Body, Workspace: workspace.Name, URL: link(ctx, workspace, notice.Path),
			}
		}
		if err := mail.To(recipient(user)).Queue(ctx, email); err != nil {
			return err
		}
	}

	return text(ctx, workspace, user, preference, notice)
}

func text(ctx context.Context, workspace models.Workspace, user models.User, preference Preference, notice Notice) error {
	available := TextChannelsFor(ctx, workspace, user)
	url := link(ctx, workspace, notice.Path)
	details := cmp.Or(clip(notice.Body, 200), notice.Title)

	if preference.SMS && available.SMS {
		message := workspace.Name + ": " + notice.Title
		if notice.Body != "" {
			message += " - " + clip(notice.Body, 200)
		}
		if err := channels.Queue(ctx, channels.Message{Channel: "sms", To: *user.Phone, Text: message + "\n" + url, Key: "notify:" + uuid.NewV7().String()}); err != nil {
			return err
		}
	}

	if preference.Telegram && available.Telegram {
		html := "<b>" + telegram.Escape(workspace.Name+": "+notice.Title) + "</b>"
		if notice.Body != "" {
			html += "\n" + telegram.Escape(clip(notice.Body, 3000))
		}
		html += "\n" + telegram.Escape(url)
		if err := telegram.Queue(ctx, *user.TelegramChat, telegram.Message{Key: "notify:" + uuid.NewV7().String(), Lines: []string{html}}); err != nil {
			return err
		}
	}

	if preference.WhatsApp && available.WhatsApp {
		template := channels.WhatsAppAlert(ctx)
		template.Parameters = []string{workspace.Name + ": " + notice.Title, details, url}
		if err := channels.Queue(ctx, channels.Message{Channel: "whatsapp", To: *user.Phone, Key: "notify:" + uuid.NewV7().String(),
			Template: &template}); err != nil {
			return err
		}
	}

	return nil
}

type Seat struct {
	WorkspaceID uuid.UUID
	Name        string
}

func SeatsOf(ctx context.Context, userID uuid.UUID) ([]Seat, error) {
	memberships, err := tenancy.AsUser(tenancy.Without(ctx), userID, func(ctx context.Context) ([]models.Membership, error) {
		return model.Query[models.Membership]().
			With("workspace").
			WhereEq("user_id", userID).
			Scope(models.LiveMemberships).
			OrderBy("created_at").
			Get(ctx)
	})
	if err != nil {
		return nil, err
	}

	seats := make([]Seat, 0, len(memberships))
	for _, membership := range memberships {
		if membership.Workspace != nil && membership.Workspace.Available() {
			seats = append(seats, Seat{WorkspaceID: membership.WorkspaceID, Name: membership.Workspace.Name})
		}
	}

	return seats, nil
}

func Unread(ctx context.Context, userID uuid.UUID) (int, error) {
	seats, err := SeatsOf(ctx, userID)
	if err != nil {
		return 0, err
	}

	total := 0
	for _, seat := range seats {
		count, err := tenancy.RunValue(tenancy.Without(ctx), seat.WorkspaceID, func(ctx context.Context) (int, error) {
			return model.Query[models.Notification]().
				WhereEq("workspace_id", seat.WorkspaceID).WhereEq("user_id", userID).Scope(models.UnreadNotifications).Count(ctx)
		})
		if err != nil {
			return 0, err
		}
		total += count
	}

	return total, nil
}

func PruneNotifications(ctx context.Context) error {
	ctx = tenancy.Without(ctx)
	workspaces, err := db.Select[uuid.UUID](ctx, "SELECT id FROM workspaces ORDER BY id")
	if err != nil {
		return err
	}
	cutoff := date.Now(ctx).AddDate(0, 0, -readNotificationDays)

	for _, workspaceID := range workspaces {
		err := tenancy.Run(ctx, workspaceID, func(ctx context.Context) error {
			_, err := db.Exec(ctx, "DELETE FROM notifications WHERE workspace_id = ? AND read_at < ?", workspaceID, cutoff)
			return err
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func DealStalled(ctx context.Context, workspaceID, dealID uuid.UUID) error {
	workspace, err := model.Find[models.Workspace](tenancy.Without(ctx), workspaceID)
	if err != nil {
		return err
	}
	deal, err := loadDeal(ctx, workspace, dealID)
	if err != nil {
		return err
	}

	return notify(ctx, workspace, *deal.Owner, KindDealStalled, Notice{
		Title: deal.Title + " has gone quiet in " + deal.PipelineStage.Name,
		Body:  cmp.Or(deal.company, money.Display(deal.ValueMinor, deal.Currency)),
		Path:  "/deals/" + deal.ID.String(),
	}, nil)
}

func TaskOverdue(ctx context.Context, workspaceID, activityID uuid.UUID) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	task, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Activity, error) {
		return model.Query[models.Activity]().
			With("deal", "company", "contact", "partner", "assignee", "creator").
			WhereEq("workspace_id", workspaceID).WhereEq("id", activityID).First(ctx)
	})
	if err != nil {
		return err
	}
	person := task.Creator
	if task.Assignee != nil {
		person = task.Assignee
	}
	if person == nil {
		return nil
	}

	return notify(ctx, workspace, *person, KindTaskOverdue, Notice{
		Title: "Overdue: " + task.Subject,
		Body:  about(task),
		Path:  aboutPath(task),
	}, nil)
}

func QuoteDeclined(ctx context.Context, workspaceID, quoteID uuid.UUID) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	quote, err := tenancy.RunValue(ctx, workspaceID, func(ctx context.Context) (models.Quote, error) {
		return model.Query[models.Quote]().WhereEq("workspace_id", workspaceID).WhereEq("id", quoteID).First(ctx)
	})
	if err != nil {
		return err
	}
	deal, err := loadDeal(ctx, workspace, quote.DealID)
	if err != nil {
		return err
	}

	recipients, err := managers(ctx, workspaceID)
	if err != nil {
		return err
	}
	if !containsUser(recipients, deal.Owner.ID) {
		recipients = append(recipients, *deal.Owner)
	}

	body := "No reason given."
	if quote.DeclinedReason != nil && strings.TrimSpace(*quote.DeclinedReason) != "" {
		body = "Reason: " + *quote.DeclinedReason
	}
	for _, user := range recipients {
		err := notify(ctx, workspace, user, KindQuoteAnswered, Notice{
			Title: quote.Reference() + " for " + deal.Title + " was declined",
			Body:  body,
			Path:  "/quotes/" + quote.ID.String(),
		}, nil)
		if err != nil {
			return err
		}
	}

	return nil
}

func Mentioned(ctx context.Context, workspaceID uuid.UUID, task models.Activity, author models.User, mentioned []uuid.UUID) error {
	if len(mentioned) == 0 {
		return nil
	}
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	people, err := model.Query[models.User]().WhereIn("id", mentioned).Get(ctx)
	if err != nil {
		return err
	}

	body := task.Subject
	if task.Body != nil {
		body = *task.Body
	}
	for _, person := range people {
		err := notify(ctx, workspace, person, KindMention, Notice{
			Title: author.Name + " mentioned you",
			Body:  body,
			Path:  aboutPath(task),
		}, nil)
		if err != nil {
			return err
		}
	}

	return nil
}

func clip(text string, limit int) string {
	if runes := []rune(text); len(runes) > limit {
		return string(runes[:limit-3]) + "..."
	}

	return text
}

func optionalText(text string) *string {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	return &text
}

func Booking(ctx context.Context, workspaceID uuid.UUID, userID uuid.UUID, activity models.Activity, guest string, change string) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}
	user, err := model.Find[models.User](ctx, userID)
	if err != nil {
		return err
	}

	when := ""
	if activity.DueAt != nil {
		location, err := time.LoadLocation(workspace.Timezone)
		if err != nil {
			location = time.UTC
		}
		when = activity.DueAt.In(location).Format("Mon 2 Jan, 15:04")
	}
	title := map[string]string{
		"booked":      cmp.Or(guest, "Someone") + " booked " + activity.Subject,
		"rescheduled": cmp.Or(guest, "Someone") + " moved " + activity.Subject,
		"cancelled":   activity.Subject + " was canceled",
	}[change]

	return notify(ctx, workspace, user, KindBooking, Notice{Title: title, Body: when, Path: aboutPath(activity)}, nil)
}

func QuoteApproval(ctx context.Context, workspaceID, quoteID uuid.UUID, recipientID *uuid.UUID, title, body string) error {
	ctx = tenancy.Without(ctx)
	workspace, err := model.Find[models.Workspace](ctx, workspaceID)
	if err != nil {
		return err
	}

	var recipients []models.User
	if recipientID == nil {
		if recipients, err = managers(ctx, workspaceID); err != nil {
			return err
		}
	} else {
		user, err := model.Find[models.User](ctx, *recipientID)
		if err != nil {
			return err
		}
		recipients = []models.User{user}
	}

	for _, user := range recipients {
		if err := notify(ctx, workspace, user, KindQuoteApproval, Notice{Title: title, Body: body, Path: "/quotes/" + quoteID.String()}, nil); err != nil {
			return err
		}
	}

	return nil
}

func BillingGraceEntered(ctx context.Context, workspace models.Workspace, reason string, graceEndsAt time.Time) error {
	ctx = tenancy.Without(ctx)
	recipients, err := managers(ctx, workspace.ID)
	if err != nil {
		return err
	}
	until := day(graceEndsAt, workspace.Timezone)
	body := strings.TrimSpace(reason) + " Renew by " + until + " to avoid suspension."
	for _, user := range recipients {
		if err := notify(ctx, workspace, user, KindBillingAlert, Notice{
			Title: workspace.Name + " entered its 5-day grace period",
			Body:  body,
			Path:  "/settings/billing",
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func BillingSuspended(ctx context.Context, workspace models.Workspace) error {
	ctx = tenancy.Without(ctx)
	recipients, err := managers(ctx, workspace.ID)
	if err != nil {
		return err
	}
	for _, user := range recipients {
		if err := notify(ctx, workspace, user, KindBillingAlert, Notice{
			Title: workspace.Name + " has been suspended",
			Body:  "The 5-day grace period ended. Your workspace data is safe; renew your subscription to restore access.",
			Path:  "/settings/billing",
		}, nil); err != nil {
			return err
		}
	}
	return nil
}
