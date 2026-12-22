package mails

import (
	"bufio"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.laravel.com/config"
	"go.laravel.com/httpclient"
	"go.laravel.com/mail"
	"go.laravel.com/urls"
)

func From(ctx context.Context, workspace string) mail.Address {
	cfg := config.From(ctx)
	app := cmp.Or(strings.TrimSpace(cfg.Mail.FromName), strings.TrimSpace(cfg.App.Name), "Noria CRM")
	name := strings.TrimSpace(workspace)
	switch {
	case name == "" || strings.EqualFold(name, app):
		name = app
	default:
		name = name + " via " + app
	}

	return mail.Address{Name: name, Email: cfg.Mail.FromAddress}
}

type WelcomeEmail struct {
	From      mail.Address
	Name      string
	Email     string
	Workspace string
	URL       string
}

func (m WelcomeEmail) Build(ctx context.Context) mail.Message {
	return message("Welcome to Noria CRM", "mail.welcome", m, m.From)
}

type InvitationEmail struct {
	From      mail.Address
	Inviter   string
	Workspace string
	Role      string
	Article   string
	Email     string
	Expires   string
	URL       string
}

func (m InvitationEmail) Build(ctx context.Context) mail.Message {
	return message(fmt.Sprintf("%s invited you to %s on Noria CRM", m.Inviter, m.Workspace), "mail.invitation", m, m.From)
}

type SignInCodeEmail struct {
	Code    string
	Email   string
	Minutes int
	URL     string
}

func (m SignInCodeEmail) Build(ctx context.Context) mail.Message {
	return message(m.Code+" is your Noria CRM sign-in code", "mail.sign-in-code", m)
}

type ResetPasswordEmail struct {
	Name    string
	Email   string
	Minutes int
	URL     string
}

func (m ResetPasswordEmail) Build(ctx context.Context) mail.Message {
	return message("Reset your Noria CRM password", "mail.reset-password", m)
}

type PasswordChangedEmail struct {
	Name      string
	Change    string
	Email     string
	ChangedAt string
	ResetURL  string
}

func (m PasswordChangedEmail) Build(ctx context.Context) mail.Message {
	return message("Your Noria CRM password was "+m.Change, "mail.password-changed", m)
}

type AccountDeletedEmail struct {
	Name      string
	Email     string
	DeletedAt string
}

func (m AccountDeletedEmail) Build(ctx context.Context) mail.Message {
	return message("Your Noria CRM account is deleted", "mail.account-deleted", m)
}

type NoticeEmail struct {
	From      mail.Address
	Name      string
	Title     string
	Body      string
	Workspace string
	URL       string
}

func (m NoticeEmail) Build(ctx context.Context) mail.Message {
	return message(m.Title, "mail.notice", m, m.From)
}

type WorkspaceClosingEmail struct {
	From      mail.Address
	Name      string
	Requester string
	Workspace string
	PurgeOn   string
	URL       string
}

func (m WorkspaceClosingEmail) Build(ctx context.Context) mail.Message {
	return message(m.Workspace+" will be deleted on "+m.PurgeOn, "mail.workspace-closing", m, m.From)
}

type MemberJoinedEmail struct {
	From        mail.Address
	Name        string
	Member      string
	MemberEmail string
	Role        string
	Workspace   string
	URL         string
}

func (m MemberJoinedEmail) Build(ctx context.Context) mail.Message {
	return message(m.Member+" joined "+m.Workspace, "mail.member-joined", m, m.From)
}

type DealAssignedEmail struct {
	From          mail.Address
	Name          string
	Assigner      string
	Deal          string
	Company       string
	Contact       string
	Partner       string
	Value         string
	Stage         string
	ExpectedClose string
	Workspace     string
	URL           string
}

func (m DealAssignedEmail) Build(ctx context.Context) mail.Message {
	return message("You now own "+m.Deal, "mail.deal-assigned", m, m.From)
}

type DealWonEmail struct {
	From       mail.Address
	Name       string
	Owner      string
	Deal       string
	Company    string
	Value      string
	ClosedOn   string
	Partner    string
	Commission string
	Workspace  string
	URL        string
}

func (m DealWonEmail) Build(ctx context.Context) mail.Message {
	return message("Won: "+m.Deal, "mail.deal-won", m, m.From)
}

type CommissionApprovalEmail struct {
	From      mail.Address
	Name      string
	Partner   string
	Deal      string
	Company   string
	Amount    string
	Rate      string
	Base      string
	Workspace string
	URL       string
}

func (m CommissionApprovalEmail) Build(ctx context.Context) mail.Message {
	return message("Commission to approve for "+m.Partner, "mail.commission-approval", m, m.From)
}

type CommissionPaidEmail struct {
	From      mail.Address
	Partner   string
	Workspace string
	Deal      string
	Company   string
	Amount    string
	Reference string
	PaidOn    string
}

func (m CommissionPaidEmail) Build(ctx context.Context) mail.Message {
	return message("Commission paid: "+m.Amount, "mail.commission-paid", m, m.From)
}

type TaskLine struct {
	Subject string `json:"subject"`
	About   string `json:"about"`
	Due     string `json:"due"`
	URL     string `json:"url"`
}

type TaskDigestEmail struct {
	From      mail.Address
	Name      string
	Workspace string
	Timezone  string
	Overdue   []TaskLine
	Today     []TaskLine
	URL       string
}

func (m TaskDigestEmail) Build(ctx context.Context) mail.Message {
	return message("Your tasks today in "+m.Workspace, "mail.task-digest", m, m.From)
}

type QuoteEmail struct {
	From      mail.Address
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

func (m QuoteEmail) Build(ctx context.Context) mail.Message {
	built := message(m.Reference+" from "+m.Workspace+": "+m.Title, "mail.quote", m, m.From)
	if m.ReplyTo != "" {
		built.ReplyTo = []mail.Address{{Name: m.ReplyName, Email: m.ReplyTo}}
	}
	if len(m.PDF) > 0 {
		built.Attachments = []mail.Attachment{mail.AttachData(m.PDF, m.Reference+".pdf")}
	}

	return built
}

type MessageEmail struct {
	From      mail.Address
	Subject   string
	Body      string
	Sender    string
	Workspace string
	ReplyName string
	ReplyTo   string
	Pixel     string
}

func (m MessageEmail) Build(ctx context.Context) mail.Message {
	built := message(m.Subject, "mail.message", m, m.From)
	if m.ReplyTo != "" {
		built.ReplyTo = []mail.Address{{Name: m.ReplyName, Email: m.ReplyTo}}
	}

	return built
}

type AutomationEmail struct {
	From       mail.Address
	Subject    string
	Body       string
	Automation string
	Workspace  string
}

func (m AutomationEmail) Build(ctx context.Context) mail.Message {
	subject := m.Subject
	if subject == "" {
		subject = m.Automation
	}

	return message(subject, "mail.automation", m, m.From)
}

type PortalInvitationEmail struct {
	From      mail.Address
	Name      string
	Partner   string
	Workspace string
	Inviter   string
	URL       string
}

func (m PortalInvitationEmail) Build(ctx context.Context) mail.Message {
	return message(m.Workspace+" invited you to its partner portal", "mail.portal-invitation", m, m.From)
}

type PortalCodeEmail struct {
	From      mail.Address
	Code      string
	Minutes   int
	Workspace string
}

func (m PortalCodeEmail) Build(ctx context.Context) mail.Message {
	return message(m.Code+" is your "+m.Workspace+" partner portal code", "mail.portal-code", m, m.From)
}

type RegistrationDecisionEmail struct {
	From      mail.Address
	Name      string
	Company   string
	Approved  bool
	Note      string
	Workspace string
	URL       string
}

func (m RegistrationDecisionEmail) Build(ctx context.Context) mail.Message {
	verdict := "declined"
	if m.Approved {
		verdict = "approved"
	}

	return message("Your registration for "+m.Company+" was "+verdict, "mail.registration-decision", m, m.From)
}

type RegistrationReceivedEmail struct {
	From      mail.Address
	Name      string
	Partner   string
	Company   string
	Value     string
	Workspace string
	URL       string
}

func (m RegistrationReceivedEmail) Build(ctx context.Context) mail.Message {
	return message(m.Partner+" registered "+m.Company, "mail.registration-received", m, m.From)
}

type QuoteAcceptedEmail struct {
	From      mail.Address
	Name      string
	Reference string
	Deal      string
	Total     string
	Signer    string
	Workspace string
	URL       string
}

func (m QuoteAcceptedEmail) Build(ctx context.Context) mail.Message {
	return message("Accepted: "+m.Reference+" for "+m.Deal, "mail.quote-accepted", m, m.From)
}

func message(subject, view string, data any, from ...mail.Address) mail.Message {
	built := mail.Message{
		Subject: subject,
		View:    view,
		Data:    data,
	}
	if len(from) > 0 && from[0].Email != "" {
		built.From = from[0]
	}

	return built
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

type SES struct {
	region           string
	endpoint         string
	configurationSet string
	credentials      config.AWSCredentials
}

func NewSES(cfg config.SES) *SES {
	return &SES{
		region:           cmp.Or(cfg.Region, os.Getenv("AWS_REGION"), "us-east-1"),
		endpoint:         strings.TrimRight(cfg.Endpoint, "/"),
		configurationSet: cfg.ConfigurationSet,
		credentials:      cfg.Credentials,
	}
}

func (s *SES) Send(ctx context.Context, email *mail.Email) error {
	if email.HTML == "" && email.Text == "" {
		return errors.New("ses: SES needs an HTML or text body")
	}
	raw, err := email.MIME(ctx)
	if err != nil {
		return err
	}

	type sesTag struct {
		Name  string
		Value string
	}
	type sesRequest struct {
		FromEmailAddress string
		Destination      struct {
			ToAddresses  []string `json:",omitempty"`
			CcAddresses  []string `json:",omitempty"`
			BccAddresses []string `json:",omitempty"`
		}
		Content struct {
			Raw struct {
				Data []byte
			}
		}
		EmailTags            []sesTag `json:",omitempty"`
		ConfigurationSetName string   `json:",omitempty"`
	}

	var body sesRequest
	body.FromEmailAddress = email.From.String()
	body.Destination.ToAddresses = bareAddresses(email.To)
	body.Destination.CcAddresses = bareAddresses(email.CC)
	body.Destination.BccAddresses = bareAddresses(email.BCC)
	body.Content.Raw.Data = raw
	body.ConfigurationSetName = s.configurationSet
	for _, name := range slices.Sorted(maps.Keys(email.Tags)) {
		body.EmailTags = append(body.EmailTags, sesTag{Name: name, Value: email.Tags[name]})
	}

	data, err := json.Marshal(body)
	if err != nil {
		return err
	}

	creds, err := s.resolveCredentials()
	if err != nil {
		return err
	}

	endpoint := cmp.Or(s.endpoint, "https://email."+s.region+".amazonaws.com")
	payloadHash := sha256Hex(data)
	res, err := httpclient.Timeout(30*time.Second).
		Body(data, "application/json").
		BeforeSending(func(req *http.Request) error {
			signAWSv4(req, creds, s.region, "ses", payloadHash, time.Now().UTC())
			return nil
		}).
		Post(ctx, endpoint+"/v2/email/outbound-emails")
	if err != nil {
		return fmt.Errorf("ses: couldn't send the email: %w", err)
	}
	if !res.Successful() {
		var rejection struct {
			Message string `json:"message"`
		}
		msg := strings.TrimSpace(res.Text())
		if json.Unmarshal(res.Body, &rejection) == nil && rejection.Message != "" {
			msg = rejection.Message
		}
		return &mail.RejectedError{Provider: "SES", Status: res.Status, Err: fmt.Errorf("ses: SES rejected the email with HTTP %d: %s", res.Status, msg)}
	}

	return nil
}

func bareAddresses(addresses []mail.Address) []string {
	list := make([]string, len(addresses))
	for i, address := range addresses {
		list[i] = address.Email
	}

	return list
}

func (s *SES) resolveCredentials() (config.AWSCredentials, error) {
	if s.credentials.AccessKeyID != "" && s.credentials.SecretAccessKey != "" {
		return s.credentials, nil
	}
	profile := cmp.Or(os.Getenv("AWS_PROFILE"), "default")
	home, err := os.UserHomeDir()
	if err != nil {
		return config.AWSCredentials{}, errors.New("ses: AWS credentials are not configured")
	}
	file, err := os.Open(filepath.Join(home, ".aws", "credentials"))
	if err != nil {
		return config.AWSCredentials{}, errors.New("ses: AWS credentials are not configured")
	}
	defer file.Close()

	var creds config.AWSCredentials
	inSection := false
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inSection = strings.TrimSpace(line[1:len(line)-1]) == profile
			continue
		}
		if !inSection {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "aws_access_key_id":
			creds.AccessKeyID = strings.TrimSpace(val)
		case "aws_secret_access_key":
			creds.SecretAccessKey = strings.TrimSpace(val)
		case "aws_session_token":
			creds.SessionToken = strings.TrimSpace(val)
		}
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return config.AWSCredentials{}, fmt.Errorf("ses: no AWS credentials found for profile %q", profile)
	}

	return creds, nil
}

func signAWSv4(req *http.Request, creds config.AWSCredentials, region, service, payloadHash string, now time.Time) {
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	req.Header.Set("Host", req.URL.Host)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}

	signed := []string{"content-type", "host", "x-amz-content-sha256", "x-amz-date"}
	if creds.SessionToken != "" {
		signed = append(signed, "x-amz-security-token")
	}
	slices.Sort(signed)

	var canonicalHeaders strings.Builder
	for _, h := range signed {
		value := req.Header.Get(h)
		if h == "host" {
			value = req.URL.Host
		}
		canonicalHeaders.WriteString(h + ":" + strings.TrimSpace(value) + "\n")
	}
	signedHeaders := strings.Join(signed, ";")
	canonicalPath := req.URL.EscapedPath()
	if canonicalPath == "" {
		canonicalPath = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalPath,
		req.URL.RawQuery,
		canonicalHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))

	kDate := hmacSHA256([]byte("AWS4"+creds.SecretAccessKey), dateStamp)
	kRegion := hmacSHA256(kDate, region)
	kService := hmacSHA256(kRegion, service)
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))

	req.Header.Set("Authorization", fmt.Sprintf(
		"AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		creds.AccessKeyID, scope, signedHeaders, signature,
	))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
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
	"quote",
	"quote-accepted",
	"message",
	"automation",
	"portal-invitation",
	"portal-code",
	"registration-decision",
	"registration-received",
}

func Sample(ctx context.Context, name string) mail.Mailable {
	url := urls.To(ctx, "/")
	dealURL := url + "/deals/01a23759-402a-7a36-8431-5fd604676736"
	noriaFrom := From(ctx, "Noria Technologies")
	acmeFrom := From(ctx, "Acme")

	switch name {
	case "welcome":
		return WelcomeEmail{
			From:      noriaFrom,
			Name:      "Wanjiku",
			Email:     "wanjiku@noria.co.ke",
			Workspace: "Noria Technologies",
			URL:       url,
		}
	case "invitation":
		return InvitationEmail{
			From:      noriaFrom,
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
			From:      acmeFrom,
			Name:      "Wanjiku",
			Title:     "Baraka Otieno mentioned you",
			Body:      "@wanjiku can you join the pricing call on Thursday?",
			Workspace: "Acme",
			URL:       urls.To(ctx, "/tasks"),
		}
	case "workspace-closing":
		return WorkspaceClosingEmail{
			From:      acmeFrom,
			Name:      "Wanjiku",
			Requester: "Baraka Otieno",
			Workspace: "Acme",
			PurgeOn:   "2 Jan 2027",
			URL:       urls.To(ctx, "/workspaces?all=1"),
		}
	case "member-joined":
		return MemberJoinedEmail{
			From:        noriaFrom,
			Name:        "Wanjiku",
			Member:      "Baraka Otieno",
			MemberEmail: "baraka@noria.co.ke",
			Role:        "admin",
			Workspace:   "Noria Technologies",
			URL:         url + "/settings/workspace",
		}
	case "deal-assigned":
		return DealAssignedEmail{
			From:          noriaFrom,
			Name:          "Baraka",
			Assigner:      "Wanjiku Kamau",
			Deal:          "NoriaPOS for 12 branches",
			Company:       "Mwangaza Supermarkets",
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
			From:       noriaFrom,
			Name:       "Wanjiku",
			Owner:      "Baraka Otieno",
			Deal:       "NoriaPOS for 12 branches",
			Company:    "Mwangaza Supermarkets",
			Value:      "Ksh 540,000",
			ClosedOn:   "2 Dec 2026",
			Partner:    "Savannah Systems",
			Commission: "Ksh 81,000 at 15%",
			Workspace:  "Noria Technologies",
			URL:        dealURL,
		}
	case "commission-approval":
		return CommissionApprovalEmail{
			From:      noriaFrom,
			Name:      "Wanjiku",
			Partner:   "Savannah Systems",
			Deal:      "NoriaPOS for 12 branches",
			Company:   "Mwangaza Supermarkets",
			Amount:    "Ksh 81,000",
			Rate:      "15%",
			Base:      "Ksh 540,000",
			Workspace: "Noria Technologies",
			URL:       url + "/commissions",
		}
	case "commission-paid":
		return CommissionPaidEmail{
			From:      noriaFrom,
			Partner:   "Savannah Systems",
			Workspace: "Noria Technologies",
			Deal:      "NoriaPOS for 12 branches",
			Company:   "Mwangaza Supermarkets",
			Amount:    "Ksh 81,000",
			Reference: "MPESA-QX12K8L",
			PaidOn:    "2 Dec 2026",
		}
	case "task-digest":
		return TaskDigestEmail{
			From:      noriaFrom,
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
			URL: url + "/tasks",
		}
	case "quote":
		return QuoteEmail{
			From:      noriaFrom,
			Workspace: "Noria Technologies",
			Sender:    "Wanjiku Kamau",
			Reference: "Q-0014",
			Title:     "NoriaPOS for 12 branches",
			Total:     "Ksh 540,000",
			ValidOn:   "19 December 2026",
			Message:   "Here is the updated rollout quote we discussed on Tuesday.",
			URL:       urls.To(ctx, "/q/preview-token"),
			ReplyName: "Wanjiku Kamau",
			ReplyTo:   "wanjiku@noria.co.ke",
		}
	case "quote-accepted":
		return QuoteAcceptedEmail{
			From:      noriaFrom,
			Name:      "Wanjiku",
			Reference: "Q-0014",
			Deal:      "NoriaPOS for 12 branches",
			Total:     "Ksh 540,000",
			Signer:    "Grace Wambui",
			Workspace: "Noria Technologies",
			URL:       dealURL,
		}
	case "message":
		return MessageEmail{
			From:      noriaFrom,
			Subject:   "Follow-up on NoriaPOS demo",
			Body:      "Hi Grace,\n\nThanks for making time for the walkthrough today. Let me know if the finance team has any questions on the rollout schedule.",
			Sender:    "Wanjiku Kamau",
			Workspace: "Noria Technologies",
			ReplyName: "Wanjiku Kamau",
			ReplyTo:   "wanjiku@noria.co.ke",
		}
	case "automation":
		return AutomationEmail{
			From:       noriaFrom,
			Subject:    "Deal stalled in Proposal for 7 days",
			Body:       "NoriaPOS for 12 branches has had no activity for 7 days. Schedule a follow-up call.",
			Automation: "Stale proposal reminder",
			Workspace:  "Noria Technologies",
		}
	case "portal-invitation":
		return PortalInvitationEmail{
			From:      noriaFrom,
			Name:      "Amina",
			Partner:   "Savannah Systems",
			Workspace: "Noria Technologies",
			Inviter:   "Wanjiku Kamau",
			URL:       urls.To(ctx, "/p/noria/login"),
		}
	case "portal-code":
		return PortalCodeEmail{
			From:      noriaFrom,
			Code:      "731904",
			Minutes:   10,
			Workspace: "Noria Technologies",
		}
	case "registration-decision":
		return RegistrationDecisionEmail{
			From:      noriaFrom,
			Name:      "Amina",
			Company:   "Mwangaza Supermarkets",
			Approved:  true,
			Note:      "Approved for 90 days. Assigned to Baraka for co-selling.",
			Workspace: "Noria Technologies",
			URL:       urls.To(ctx, "/p/noria"),
		}
	case "registration-received":
		return RegistrationReceivedEmail{
			From:      noriaFrom,
			Name:      "Wanjiku",
			Partner:   "Savannah Systems",
			Company:   "Mwangaza Supermarkets",
			Value:     "Ksh 540,000",
			Workspace: "Noria Technologies",
			URL:       url + "/partners",
		}
	}

	return nil
}
