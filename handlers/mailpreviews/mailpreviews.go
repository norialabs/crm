package mailpreviews

import (
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/mail"
	"go.laravel.com/urls"
	"go.laravel.com/web"

	"app/mails"
)

var previews = []string{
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

func Index(r *web.Request) *web.Response {
	if isProduction(r) {
		return web.Abort(http.StatusNotFound)
	}

	var links strings.Builder
	for _, name := range previews {
		fmt.Fprintf(&links, "<li><a href=\"/dev/mail/%s\">%s</a></li>", name, name)
	}

	return web.HTML(fmt.Sprintf(
		"<!doctype html><title>Email previews</title><body style=\"font: 15px system-ui; padding: 32px\"><h1>Email previews</h1><ul>%s</ul></body>",
		links.String(),
	))
}

func Show(r *web.Request) *web.Response {
	if isProduction(r) {
		return web.Abort(http.StatusNotFound)
	}

	mailable := preview(r, r.PathValue("name"))
	if mailable == nil {
		return web.Abort(http.StatusNotFound)
	}

	email, err := mail.Render(r, mailable)
	if err != nil {
		return web.Fail(err)
	}

	return web.HTML(email.HTML)
}

func preview(r *web.Request, name string) mail.Mailable {
	url := urls.To(r, "/")
	dealURL := url + "/deals/01a23759-402a-7a36-8431-5fd604676736"

	switch name {
	case "welcome":
		return mails.WelcomeEmail{
			Name:      "Wanjiku",
			Email:     "wanjiku@noria.co.ke",
			Workspace: "Noria Technologies",
			URL:       url,
		}
	case "invitation":
		return mails.InvitationEmail{
			Inviter:   "Wanjiku Kamau",
			Workspace: "Noria Technologies",
			Role:      "admin",
			Article:   "an",
			Email:     "baraka@noria.co.ke",
			Expires:   "16 Dec 2026",
			URL:       urls.To(r, "/invitations/preview-token"),
		}
	case "sign-in-code":
		return mails.SignInCodeEmail{
			Code:    "482913",
			Email:   "wanjiku@noria.co.ke",
			Minutes: 10,
			URL:     urls.To(r, "/login/code?email=wanjiku%40noria.co.ke&code=482913"),
		}
	case "reset-password":
		return mails.ResetPasswordEmail{
			Name:    "Wanjiku",
			Email:   "wanjiku@noria.co.ke",
			Minutes: 60,
			URL:     urls.To(r, "/reset-password/preview-token?email=wanjiku%40noria.co.ke"),
		}
	case "password-changed":
		return mails.PasswordChangedEmail{
			Name:      "Wanjiku",
			Change:    "changed",
			Email:     "wanjiku@noria.co.ke",
			ChangedAt: "2 Dec 2026, 16:20 UTC",
			ResetURL:  urls.To(r, "/forgot-password"),
		}
	case "account-deleted":
		return mails.AccountDeletedEmail{Name: "Wanjiku", Email: "wanjiku@noria.co.ke", DeletedAt: "3 Dec 2026, 16:20 UTC"}
	case "notice":
		return mails.NoticeEmail{
			Name:      "Wanjiku",
			Title:     "Baraka Otieno mentioned you",
			Body:      "@wanjiku can you join the pricing call on Thursday?",
			Workspace: "Acme",
			URL:       urls.To(r, "/activities"),
		}
	case "workspace-closing":
		return mails.WorkspaceClosingEmail{
			Name:      "Wanjiku",
			Requester: "Baraka Otieno",
			Workspace: "Acme",
			PurgeOn:   "2 Jan 2027",
			URL:       urls.To(r, "/workspaces?all=1"),
		}
	case "member-joined":
		return mails.MemberJoinedEmail{
			Name:        "Wanjiku",
			Member:      "Baraka Otieno",
			MemberEmail: "baraka@noria.co.ke",
			Role:        "admin",
			Workspace:   "Noria Technologies",
			URL:         url + "/settings",
		}
	case "deal-assigned":
		return mails.DealAssignedEmail{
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
		return mails.DealWonEmail{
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
		return mails.CommissionApprovalEmail{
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
		return mails.CommissionPaidEmail{
			Partner:      "Savannah Systems",
			Workspace:    "Noria Technologies",
			Deal:         "NoriaPOS for 12 branches",
			Organization: "Mwangaza Supermarkets",
			Amount:       "Ksh 81,000",
			Reference:    "MPESA-QX12K8L",
			PaidOn:       "2 Dec 2026",
		}
	case "task-digest":
		return mails.TaskDigestEmail{
			Name:      "Baraka",
			Workspace: "Noria Technologies",
			Timezone:  "Africa/Nairobi",
			Overdue: []mails.TaskLine{
				{Subject: "Send the revised proposal", About: "Fresh foods POS rollout", Due: "1 Dec, 10:00", URL: dealURL},
			},
			Today: []mails.TaskLine{
				{Subject: "Call the finance lead", About: "NoriaPOS for 12 branches", Due: "2 Dec, 11:30", URL: dealURL},
				{Subject: "Demo for the branch managers", About: "Umoja Sacco", Due: "2 Dec, 15:00", URL: dealURL},
			},
			URL: url + "/activities",
		}
	}

	return nil
}

func isProduction(r *web.Request) bool {
	return config.From(r).App.Env == config.Production
}
