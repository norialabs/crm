package notifications

import (
	"cmp"
	"context"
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

	"app/mails"
	"app/models"
	"app/money"
	"app/telegram"
	"app/tenancy"
)

type WorkspaceAlert struct {
	Message telegram.Message
}

func (n WorkspaceAlert) Messages(workspace *models.Workspace) (notification.Messages, error) {
	return notification.Messages{Channels: []any{n.Message}}, nil
}

func Settle(ctx context.Context, err error) {
	if err != nil {
		laravel.Report(ctx, err)
	}
}

func Alert(ctx context.Context, workspace models.Workspace, message telegram.Message) error {
	if workspace.TelegramChat == nil || strings.TrimSpace(*workspace.TelegramChat) == "" {
		return nil
	}

	return notification.Queue(ctx, WorkspaceAlert{Message: message}, &workspace)
}

func Welcome(ctx context.Context, user models.User, workspace models.Workspace) error {
	return mail.To(recipient(user)).Queue(ctx, mails.WelcomeEmail{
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
		err := mail.To(recipient(inviter)).Queue(ctx, mails.MemberJoinedEmail{
			Name:        firstName(inviter.Name),
			Member:      member.Name,
			MemberEmail: member.Email,
			Role:        roleName(role),
			Workspace:   workspace.Name,
			URL:         link(ctx, workspace, "/settings"),
		})
		if err != nil {
			return err
		}
	}

	return Alert(ctx, workspace, telegram.Titled("👋", "New team member").
		Headline(member.Name).
		Field("Role", roleName(role)).
		Field("Email", member.Email).
		Button("View team", link(ctx, workspace, "/settings")))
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
		Line(cmp.Or(deal.organization, "No organization yet")).
		Gap().
		Figure("Value", money.Display(deal.ValueMinor, deal.Currency)).
		Field("Stage", deal.PipelineStage.Name).
		Field("Owner", deal.Owner.Name)

	if deal.Partner != nil {
		message = message.Field("Sourced by", deal.Partner.Name)
	}

	return Alert(ctx, workspace, message.Button("Open deal", deal.url))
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

		err := mail.To(recipient(user)).Queue(ctx, mails.DealWonEmail{
			Name:         firstName(user.Name),
			Owner:        deal.Owner.Name,
			Deal:         deal.Title,
			Organization: deal.organization,
			Value:        value,
			ClosedOn:     closedOn,
			Partner:      partnerName,
			Commission:   commissionText,
			Workspace:    workspace.Name,
			URL:          deal.url,
		})
		if err != nil {
			return err
		}
	}

	message := telegram.Titled("🏆", "Deal won").
		Headline(deal.Title).
		Line(cmp.Or(deal.organization, "No organization")).
		Gap().
		Figure("Value", value).
		Field("Owner", deal.Owner.Name)

	if deal.Partner != nil && commission != nil {
		message = message.Field("Partner", fmt.Sprintf("%s (commission %s)", deal.Partner.Name, commissionText))
	}

	if err := Alert(ctx, workspace, message.Button("Open deal", deal.url)); err != nil {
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
		Line(cmp.Or(deal.organization, "No organization")).
		Gap().
		Figure("Value", money.Display(deal.ValueMinor, deal.Currency)).
		Field("Owner", deal.Owner.Name)

	if deal.LostReason != nil {
		message = message.Field("Reason", *deal.LostReason)
	}

	return Alert(ctx, workspace, message.Button("Open deal", deal.url))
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
			Partner:      commission.Partner.Name,
			Workspace:    workspace.Name,
			Deal:         commission.Deal.Title,
			Organization: deal.organization,
			Amount:       amount,
			Reference:    reference,
			PaidOn:       day(paidAt, workspace.Timezone),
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

	return Alert(ctx, workspace, message.Button("Open commissions", link(ctx, workspace, "/commissions")))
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
			With("deal", "organization", "contact", "partner").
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

		err := mail.To(recipient(*membership.User)).Queue(ctx, mails.TaskDigestEmail{
			Name:      firstName(membership.User.Name),
			Workspace: workspace.Name,
			Timezone:  workspace.Timezone,
			Overdue:   overdue,
			Today:     today,
			URL:       link(ctx, workspace, "/activities"),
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
	organization string
	contact      string
	url          string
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
		err := mail.To(recipient(user)).Queue(ctx, mails.QuoteAcceptedEmail{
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

	return Alert(ctx, workspace, telegram.Titled("✅", "Quote accepted").
		Headline(quote.Reference()+" for "+deal.Title).
		Figure("Total", total).
		Field("Signed by", signer).
		Button("Open quote", url))
}

func loadDeal(ctx context.Context, workspace models.Workspace, dealID uuid.UUID) (dealContext, error) {
	deal, err := tenancy.RunValue(ctx, workspace.ID, func(ctx context.Context) (models.Deal, error) {
		return model.Query[models.Deal]().
			With("owner", "organization", "contact", "partner", "pipeline_stage").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("id", dealID).
			First(ctx)
	})
	if err != nil {
		return dealContext{}, err
	}

	loaded := dealContext{Deal: deal, url: link(ctx, workspace, "/deals/"+deal.ID.String())}
	if deal.Organization != nil {
		loaded.organization = deal.Organization.Name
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

	return mail.To(recipient(*deal.Owner)).Queue(ctx, mails.DealAssignedEmail{
		Name:          firstName(deal.Owner.Name),
		Assigner:      actor.Name,
		Deal:          deal.Title,
		Organization:  deal.organization,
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
		err := mail.To(recipient(manager)).Queue(ctx, mails.CommissionApprovalEmail{
			Name:         firstName(manager.Name),
			Partner:      deal.Partner.Name,
			Deal:         deal.Title,
			Organization: deal.organization,
			Amount:       amount,
			Rate:         rate,
			Base:         base,
			Workspace:    workspace.Name,
			URL:          url,
		})
		if err != nil {
			return err
		}
	}

	return Alert(ctx, workspace, telegram.Titled("💰", "Commission accrued").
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
	case task.Organization != nil:
		return task.Organization.Name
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
	case task.OrganizationID != nil:
		return "/organizations/" + task.OrganizationID.String()
	case task.ContactID != nil:
		return "/contacts/" + task.ContactID.String()
	case task.PartnerID != nil:
		return "/partners/" + task.PartnerID.String()
	}

	return "/activities"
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
