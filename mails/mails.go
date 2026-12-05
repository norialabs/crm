package mails

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.laravel.com/mail"
	"go.laravel.com/urls"
)

type WelcomeEmail struct {
	Name      string
	Email     string
	Workspace string
	URL       string
}

func (m WelcomeEmail) Build() mail.Message {
	return message("Welcome to Noria CRM", "mail.welcome", m)
}

type InvitationEmail struct {
	Inviter   string
	Workspace string
	Role      string
	Article   string
	Email     string
	Expires   string
	URL       string
}

func (m InvitationEmail) Build() mail.Message {
	return message(fmt.Sprintf("%s invited you to %s on Noria CRM", m.Inviter, m.Workspace), "mail.invitation", m)
}

type SignInCodeEmail struct {
	Code    string
	Email   string
	Minutes int
	URL     string
}

func (m SignInCodeEmail) Build() mail.Message {
	return message(m.Code+" is your Noria CRM sign-in code", "mail.sign-in-code", m)
}

type ResetPasswordEmail struct {
	Name    string
	Email   string
	Minutes int
	URL     string
}

func (m ResetPasswordEmail) Build() mail.Message {
	return message("Reset your Noria CRM password", "mail.reset-password", m)
}

type PasswordChangedEmail struct {
	Name      string
	Change    string
	Email     string
	ChangedAt string
	ResetURL  string
}

func (m PasswordChangedEmail) Build() mail.Message {
	return message("Your Noria CRM password was "+m.Change, "mail.password-changed", m)
}

type AccountDeletedEmail struct {
	Name      string
	Email     string
	DeletedAt string
}

func (m AccountDeletedEmail) Build() mail.Message {
	return message("Your Noria CRM account is deleted", "mail.account-deleted", m)
}

type NoticeEmail struct {
	Name      string
	Title     string
	Body      string
	Workspace string
	URL       string
}

func (m NoticeEmail) Build() mail.Message {
	return message(m.Title, "mail.notice", m)
}

type WorkspaceClosingEmail struct {
	Name      string
	Requester string
	Workspace string
	PurgeOn   string
	URL       string
}

func (m WorkspaceClosingEmail) Build() mail.Message {
	return message(m.Workspace+" will be deleted on "+m.PurgeOn, "mail.workspace-closing", m)
}

type MemberJoinedEmail struct {
	Name        string
	Member      string
	MemberEmail string
	Role        string
	Workspace   string
	URL         string
}

func (m MemberJoinedEmail) Build() mail.Message {
	return message(m.Member+" joined "+m.Workspace, "mail.member-joined", m)
}

type DealAssignedEmail struct {
	Name          string
	Assigner      string
	Deal          string
	Organization  string
	Contact       string
	Partner       string
	Value         string
	Stage         string
	ExpectedClose string
	Workspace     string
	URL           string
}

func (m DealAssignedEmail) Build() mail.Message {
	return message("You now own "+m.Deal, "mail.deal-assigned", m)
}

type DealWonEmail struct {
	Name         string
	Owner        string
	Deal         string
	Organization string
	Value        string
	ClosedOn     string
	Partner      string
	Commission   string
	Workspace    string
	URL          string
}

func (m DealWonEmail) Build() mail.Message {
	return message("Won: "+m.Deal, "mail.deal-won", m)
}

type CommissionApprovalEmail struct {
	Name         string
	Partner      string
	Deal         string
	Organization string
	Amount       string
	Rate         string
	Base         string
	Workspace    string
	URL          string
}

func (m CommissionApprovalEmail) Build() mail.Message {
	return message("Commission to approve for "+m.Partner, "mail.commission-approval", m)
}

type CommissionPaidEmail struct {
	Partner      string
	Workspace    string
	Deal         string
	Organization string
	Amount       string
	Reference    string
	PaidOn       string
}

func (m CommissionPaidEmail) Build() mail.Message {
	return message("Commission paid: "+m.Amount, "mail.commission-paid", m)
}

type TaskLine struct {
	Subject string `json:"subject"`
	About   string `json:"about"`
	Due     string `json:"due"`
	URL     string `json:"url"`
}

type TaskDigestEmail struct {
	Name      string
	Workspace string
	Timezone  string
	Overdue   []TaskLine
	Today     []TaskLine
	URL       string
}

func (m TaskDigestEmail) Build() mail.Message {
	return message("Your tasks today in "+m.Workspace, "mail.task-digest", m)
}

type QuoteEmail struct {
	Workspace string
	Sender    string
	Reference string
	Title     string
	Total     string
	ValidOn   string
	Message   string
	URL       string
	ReplyName string
	ReplyTo   string
	PDF       []byte
}

func (m QuoteEmail) Build() mail.Message {
	built := message(m.Reference+" from "+m.Workspace+": "+m.Title, "mail.quote", m)
	if m.ReplyTo != "" {
		built.ReplyTo = []mail.Address{{Name: m.ReplyName, Email: m.ReplyTo}}
	}
	if len(m.PDF) > 0 {
		built.Attachments = []mail.Attachment{mail.AttachData(m.PDF, m.Reference+".pdf")}
	}

	return built
}

type MessageEmail struct {
	Subject   string
	Body      string
	Sender    string
	Workspace string
	ReplyName string
	ReplyTo   string
	Pixel     string
}

func (m MessageEmail) Build() mail.Message {
	built := message(m.Subject, "mail.message", m)
	built.ReplyTo = []mail.Address{{Name: m.ReplyName, Email: m.ReplyTo}}

	return built
}

type AutomationEmail struct {
	Subject    string
	Body       string
	Automation string
}

func (m AutomationEmail) Build() mail.Message {
	subject := m.Subject
	if subject == "" {
		subject = m.Automation
	}

	return message(subject, "mail.automation", m)
}

type PortalInvitationEmail struct {
	Name      string
	Partner   string
	Workspace string
	Inviter   string
	URL       string
}

func (m PortalInvitationEmail) Build() mail.Message {
	return message(m.Workspace+" invited you to its partner portal", "mail.portal-invitation", m)
}

type PortalCodeEmail struct {
	Code      string
	Minutes   int
	Workspace string
}

func (m PortalCodeEmail) Build() mail.Message {
	return message(m.Code+" is your "+m.Workspace+" partner portal code", "mail.portal-code", m)
}

type RegistrationDecisionEmail struct {
	Name      string
	Company   string
	Approved  bool
	Note      string
	Workspace string
	URL       string
}

func (m RegistrationDecisionEmail) Build() mail.Message {
	verdict := "declined"
	if m.Approved {
		verdict = "approved"
	}

	return message("Your registration for "+m.Company+" was "+verdict, "mail.registration-decision", m)
}

type RegistrationReceivedEmail struct {
	Name      string
	Partner   string
	Company   string
	Value     string
	Workspace string
	URL       string
}

func (m RegistrationReceivedEmail) Build() mail.Message {
	return message(m.Partner+" registered "+m.Company, "mail.registration-received", m)
}

type QuoteAcceptedEmail struct {
	Name      string
	Reference string
	Deal      string
	Total     string
	Signer    string
	Workspace string
	URL       string
}

func (m QuoteAcceptedEmail) Build() mail.Message {
	return message("Accepted: "+m.Reference+" for "+m.Deal, "mail.quote-accepted", m)
}

func message(subject, view string, data any) mail.Message {
	return mail.Message{
		Subject: subject,
		View:    view,
		Data:    data,
	}
}

type Failover struct {
	Mailers []string
}

func (f Failover) Send(ctx context.Context, email *mail.Email) error {
	var errs []error
	for _, name := range f.Mailers {
		err := mail.Use(name).SendEmail(ctx, email)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return err
		}

		slog.WarnContext(ctx, "the "+name+" mailer failed, so the failover mailer is trying the next one", "id", email.ID, "error", err)
		errs = append(errs, err)
	}

	return errors.Join(errs...)
}

var Samples = []string{
	"welcome",
	"invitation",
	"sign-in-code",
	"reset-password",
	"password-changed",
	"workspace-closing",
	"notice",
	"account-deleted",
	"member-joined",
	"deal-assigned",
	"deal-won",
	"commission-approval",
	"commission-paid",
	"task-digest",
}

func Sample(ctx context.Context, name string) mail.Mailable {
	url := urls.To(ctx, "/")
	dealURL := url + "/deals/01a23759-402a-7a36-8431-5fd604676736"

	switch name {
	case "welcome":
		return WelcomeEmail{
			Name:      "Wanjiku",
			Email:     "wanjiku@noria.co.ke",
			Workspace: "Noria Technologies",
			URL:       url,
		}
	case "invitation":
		return InvitationEmail{
			Inviter:   "Wanjiku Kamau",
			Workspace: "Noria Technologies",
			Role:      "admin",
			Article:   "an",
			Email:     "baraka@noria.co.ke",
			Expires:   "16 Dec 2026",
			URL:       urls.To(ctx, "/invitations/preview-token"),
		}
	case "sign-in-code":
		return SignInCodeEmail{
			Code:    "482913",
			Email:   "wanjiku@noria.co.ke",
			Minutes: 10,
			URL:     urls.To(ctx, "/login/code?email=wanjiku%40noria.co.ke&code=482913"),
		}
	case "reset-password":
		return ResetPasswordEmail{
			Name:    "Wanjiku",
			Email:   "wanjiku@noria.co.ke",
			Minutes: 60,
			URL:     urls.To(ctx, "/reset-password/preview-token?email=wanjiku%40noria.co.ke"),
		}
	case "password-changed":
		return PasswordChangedEmail{
			Name:      "Wanjiku",
			Change:    "changed",
			Email:     "wanjiku@noria.co.ke",
			ChangedAt: "2 Dec 2026, 16:20 UTC",
			ResetURL:  urls.To(ctx, "/forgot-password"),
		}
	case "account-deleted":
		return AccountDeletedEmail{Name: "Wanjiku", Email: "wanjiku@noria.co.ke", DeletedAt: "3 Dec 2026, 16:20 UTC"}
	case "notice":
		return NoticeEmail{
			Name:      "Wanjiku",
			Title:     "Baraka Otieno mentioned you",
			Body:      "@wanjiku can you join the pricing call on Thursday?",
			Workspace: "Acme",
			URL:       urls.To(ctx, "/activities"),
		}
	case "workspace-closing":
		return WorkspaceClosingEmail{
			Name:      "Wanjiku",
			Requester: "Baraka Otieno",
			Workspace: "Acme",
			PurgeOn:   "2 Jan 2027",
			URL:       urls.To(ctx, "/workspaces?all=1"),
		}
	case "member-joined":
		return MemberJoinedEmail{
			Name:        "Wanjiku",
			Member:      "Baraka Otieno",
			MemberEmail: "baraka@noria.co.ke",
			Role:        "admin",
			Workspace:   "Noria Technologies",
			URL:         url + "/settings",
		}
	case "deal-assigned":
		return DealAssignedEmail{
			Name:          "Baraka",
			Assigner:      "Wanjiku Kamau",
			Deal:          "NoriaPOS for 12 branches",
			Organization:  "Mwangaza Supermarkets",
			Contact:       "Grace Wambui",
			Partner:       "Savannah Systems",
			Value:         "Ksh 540,000",
			Stage:         "Proposal stage, 50% likely",
			ExpectedClose: "19 Dec 2026",
			Workspace:     "Noria Technologies",
			URL:           dealURL,
		}
	case "deal-won":
		return DealWonEmail{
			Name:         "Wanjiku",
			Owner:        "Baraka Otieno",
			Deal:         "NoriaPOS for 12 branches",
			Organization: "Mwangaza Supermarkets",
			Value:        "Ksh 540,000",
			ClosedOn:     "2 Dec 2026",
			Partner:      "Savannah Systems",
			Commission:   "Ksh 81,000 at 15%",
			Workspace:    "Noria Technologies",
			URL:          dealURL,
		}
	case "commission-approval":
		return CommissionApprovalEmail{
			Name:         "Wanjiku",
			Partner:      "Savannah Systems",
			Deal:         "NoriaPOS for 12 branches",
			Organization: "Mwangaza Supermarkets",
			Amount:       "Ksh 81,000",
			Rate:         "15%",
			Base:         "Ksh 540,000",
			Workspace:    "Noria Technologies",
			URL:          url + "/commissions",
		}
	case "commission-paid":
		return CommissionPaidEmail{
			Partner:      "Savannah Systems",
			Workspace:    "Noria Technologies",
			Deal:         "NoriaPOS for 12 branches",
			Organization: "Mwangaza Supermarkets",
			Amount:       "Ksh 81,000",
			Reference:    "MPESA-QX12K8L",
			PaidOn:       "2 Dec 2026",
		}
	case "task-digest":
		return TaskDigestEmail{
			Name:      "Baraka",
			Workspace: "Noria Technologies",
			Timezone:  "Africa/Nairobi",
			Overdue: []TaskLine{
				{Subject: "Send the revised proposal", About: "Fresh foods POS rollout", Due: "1 Dec, 10:00", URL: dealURL},
			},
			Today: []TaskLine{
				{Subject: "Call the finance lead", About: "NoriaPOS for 12 branches", Due: "2 Dec, 11:30", URL: dealURL},
				{Subject: "Demo for the branch managers", About: "Umoja Sacco", Due: "2 Dec, 15:00", URL: dealURL},
			},
			URL: url + "/activities",
		}
	}

	return nil
}
