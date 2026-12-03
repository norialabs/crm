package mails

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"go.laravel.com/mail"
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

func message(subject, view string, data any) mail.Message {
	return mail.Message{
		Subject: subject,
		View:    view,
		Data:    data,
		Inline:  map[string]mail.Attachment{"logo": mail.AttachFile("public/brand/logo-mail.png")},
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
