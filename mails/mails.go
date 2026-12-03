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
	return mail.Message{Subject: "Welcome to Noria CRM", View: "mail.welcome", Data: m}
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
	return mail.Message{
		Subject: fmt.Sprintf("%s invited you to %s on Noria CRM", m.Inviter, m.Workspace),
		View:    "mail.invitation",
		Data:    m,
	}
}

type SignInCodeEmail struct {
	Code    string
	Email   string
	Minutes int
	URL     string
}

func (m SignInCodeEmail) Build() mail.Message {
	return mail.Message{Subject: m.Code + " is your Noria CRM sign-in code", View: "mail.sign-in-code", Data: m}
}

type ResetPasswordEmail struct {
	Name    string
	Email   string
	Minutes int
	URL     string
}

func (m ResetPasswordEmail) Build() mail.Message {
	return mail.Message{Subject: "Reset your Noria CRM password", View: "mail.reset-password", Data: m}
}

type PasswordChangedEmail struct {
	Name      string
	Change    string
	Email     string
	ChangedAt string
	ResetURL  string
}

func (m PasswordChangedEmail) Build() mail.Message {
	return mail.Message{Subject: "Your Noria CRM password was " + m.Change, View: "mail.password-changed", Data: m}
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
	return mail.Message{Subject: m.Member + " joined " + m.Workspace, View: "mail.member-joined", Data: m}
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
	return mail.Message{Subject: "You now own " + m.Deal, View: "mail.deal-assigned", Data: m}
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
	return mail.Message{Subject: "Won: " + m.Deal, View: "mail.deal-won", Data: m}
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
	return mail.Message{Subject: "Commission to approve for " + m.Partner, View: "mail.commission-approval", Data: m}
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
	return mail.Message{Subject: "Commission paid: " + m.Amount, View: "mail.commission-paid", Data: m}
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
	return mail.Message{Subject: "Your tasks today in " + m.Workspace, View: "mail.task-digest", Data: m}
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
