package mailpreviews

import (
	"fmt"
	"net/http"
	"strings"

	"go.laravel.com/config"
	"go.laravel.com/mail"
	"go.laravel.com/web"

	"app/mails"
)

func Index(r *web.Request) *web.Response {
	if isProduction(r) {
		return web.Abort(http.StatusNotFound)
	}

	var links strings.Builder
	for _, name := range mails.Samples {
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

	mailable := mails.Sample(r, r.PathValue("name"))
	if mailable == nil {
		return web.Abort(http.StatusNotFound)
	}

	email, err := mail.Render(r, mailable)
	if err != nil {
		return web.Fail(err)
	}

	return web.HTML(email.HTML)
}

func isProduction(r *web.Request) bool {
	return config.From(r).App.Env == config.Production
}
