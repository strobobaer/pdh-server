package web

import (
	"context"
	"html"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"pdh/internal/modules/document"
)

// Benutzerstamm → Übersicht → E-Mail: Testmail an die Person und Schalter
// „Statusmeldungen auch per E-Mail“ (users.mail_notifications, migrations/124).
// Die Meldungen selbst kommen von PDH-System (systemNotify, pdh_system.go).

var mailBoldRe = regexp.MustCompile(`\*\*(.+?)\*\*`)

// systemMailContent: Chat-Hinweis (Markdown-light) als Betreff und HTML.
// Zeilen, die mit „/“ beginnen, sind Links auf den Vorgang.
func systemMailContent(body, baseURL, app string) (subject, htmlBody string) {
	p := systemMailParts(body, baseURL, app)
	return p.subjectApp, `<div style="font-family:Arial,sans-serif;font-size:14px;line-height:1.5;color:#222">` + p.lines +
		`<p style="color:#888;font-size:12px;margin-top:16px">` + html.EscapeString(document.NotifyHint) + `</p></div>`
}

// mailParts: die Teile einer Statusmeldung als Mail.
type mailParts struct {
	first      string // erste Zeile ohne Fettschrift, höchstens 120 Zeichen
	subjectApp string // Anwendungsname und erste Zeile
	lines      string // die Zeilen als HTML (Fettschrift, Link „Im PDH öffnen“)
	link       string // Adresse des ersten Vorgangslinks, sonst leer
}

func systemMailParts(body, baseURL, app string) mailParts {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	var p mailParts
	p.first = strings.TrimSpace(strings.ReplaceAll(lines[0], "**", ""))
	if r := []rune(p.first); len(r) > 120 {
		p.first = string(r[:119]) + "…"
	}
	p.subjectApp = p.first
	if app != "" {
		p.subjectApp = app + " – " + p.first
	}
	var b strings.Builder
	for _, l := range lines {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(l, "/") && !strings.ContainsAny(l, " \t") {
			href := baseURL + l
			if p.link == "" {
				p.link = href
			}
			b.WriteString(`<p><a href="` + html.EscapeString(href) + `" style="color:#2563eb">Im PDH öffnen</a></p>`)
			continue
		}
		b.WriteString(mailBoldRe.ReplaceAllString(html.EscapeString(l), "<b>$1</b>") + "<br>")
	}
	p.lines = b.String()
	return p
}

// notifyMail: Betreff und Text einer Statusmeldung – nach dem Dokument „Mail: Statusmeldung“, wenn es vom mitgelieferten
// abweicht, sonst wie bisher.
func (h *Handler) notifyMail(ctx context.Context, body string) (subject, htmlBody string, spec document.MailSpec, custom bool) {
	app, base := h.branding().AppName, h.passwordResetBaseURL()
	spec, custom = h.textMailSpec(ctx, document.KindMailNotify)
	if !custom {
		subject, htmlBody = systemMailContent(body, base, app)
		return subject, htmlBody, spec, false
	}
	return h.notifyMailWith(ctx, spec, body, base, app)
}

func (h *Handler) notifyMailWith(ctx context.Context, spec document.MailSpec, body, base, app string) (string, string, document.MailSpec, bool) {
	p := systemMailParts(body, base, app)
	subject, text := document.RenderMail(spec, map[string]string{"App": app, "Betreff": p.first, "BetreffApp": p.subjectApp,
		"Meldung": p.lines, "Link": p.link, "Firma": h.company(ctx).Name})
	return subject, `<div style="font-family:Arial,sans-serif;font-size:14px;line-height:1.5;color:#222">` + text + `</div>`, spec, true
}

// mailSystemNotify: Statusmeldung zusätzlich per E-Mail an alle Empfänger mit
// eingeschaltetem Schalter. Läuft im Hintergrund, damit Speichern nicht wartet.
func (h *Handler) mailSystemNotify(ctx context.Context, userIDs []string, body string) {
	if h.db == nil || len(userIDs) == 0 || !h.mailConfigured() {
		return
	}
	rows, err := h.db.Query(ctx, `SELECT email FROM users WHERE id::text = ANY($1) AND active AND NOT is_bot AND mail_notifications AND COALESCE(email, '') <> ''`, userIDs)
	if err != nil {
		componentLog("benachrichtigung").Error().Err(err).Msg("e-mail-empfänger für statusmeldung")
		return
	}
	var to []string
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			to = append(to, e)
		}
	}
	rows.Close()
	if len(to) == 0 {
		return
	}
	subject, htmlBody, spec, custom := h.notifyMail(ctx, body)
	go func() {
		// Einzeln senden: Empfänger sehen einander nicht
		for _, addr := range to {
			var err error
			if custom {
				err = h.sendMailSpec(spec, []string{addr}, subject, htmlBody, "")
			} else {
				err = h.sendMail([]string{addr}, subject, htmlBody)
			}
			if err != nil {
				componentLog("benachrichtigung").Warn().Err(err).Str("to", addr).Msg("statusmeldung per e-mail")
			}
		}
	}()
}

func mailResult(w http.ResponseWriter, ok bool, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	color, icon := "var(--green)", "ti-check"
	if !ok {
		color, icon = "var(--red)", "ti-alert-circle"
	}
	_, _ = w.Write([]byte(`<span style="color:` + color + `;font-size:12px"><i class="ti ` + icon + `"></i> ` + html.EscapeString(msg) + `</span>`))
}

// mailTarget: Person laden und prüfen, ob der Angemeldete ihre E-Mail-Einstellungen ändern darf.
func (h *Handler) mailTarget(w http.ResponseWriter, r *http.Request) (id, email, name string, ok bool) {
	id = chi.URLParam(r, "id")
	u, err := h.users.GetByID(r.Context(), id)
	if err != nil || u == nil {
		http.Error(w, "Benutzer nicht gefunden", http.StatusNotFound)
		return "", "", "", false
	}
	if id != getUser(r).ID && !h.mayManageAccount(r, id, string(u.Role)) {
		http.Error(w, "keine berechtigung", http.StatusForbidden)
		return "", "", "", false
	}
	return id, strings.TrimSpace(u.Email), strings.TrimSpace(u.FirstName + " " + u.LastName), true
}

// UserTestMailWeb: POST /users/{id}/test-mail (htmx)
func (h *Handler) UserTestMailWeb(w http.ResponseWriter, r *http.Request) {
	id, email, name, ok := h.mailTarget(w, r)
	if !ok {
		return
	}
	if email == "" {
		mailResult(w, false, "Keine E-Mail-Adresse im Benutzerstamm")
		return
	}
	if !h.mailConfigured() {
		mailResult(w, false, "E-Mail-Versand ist nicht eingerichtet (Server-Einstellungen → E-Mail)")
		return
	}
	app := h.branding().AppName
	if app == "" {
		app = "PDH"
	}
	body := `<div style="font-family:Arial,sans-serif;font-size:14px;color:#222"><p>Hallo ` + html.EscapeString(name) + `,</p>` +
		`<p>dies ist eine Testmail aus ` + html.EscapeString(app) + `. Der E-Mail-Versand an diese Adresse funktioniert.</p>` +
		`<p style="color:#888;font-size:12px">Gesendet am ` + time.Now().Format("02.01.2006 15:04") + ` von ` + html.EscapeString(getUser(r).FirstName+" "+getUser(r).LastName) + `.</p></div>`
	subject := app + " – Testmail"
	var sendErr error
	if spec, custom := h.textMailSpec(r.Context(), document.KindMailTest); custom {
		by := strings.TrimSpace(getUser(r).FirstName + " " + getUser(r).LastName)
		s, text := document.RenderMail(spec, map[string]string{"App": app, "Name": name, "Zeit": time.Now().Format("02.01.2006 15:04"), "Von": by})
		sendErr = h.sendMailSpec(spec, []string{email}, s, `<div style="font-family:Arial,sans-serif;font-size:14px;color:#222">`+text+`</div>`, getUser(r).ID)
	} else {
		sendErr = h.sendMailBy([]string{email}, subject, body, getUser(r).ID)
	}
	if err := sendErr; err != nil {
		componentLog("benachrichtigung").Warn().Err(err).Str("user", id).Msg("testmail")
		mailResult(w, false, "Nicht gesendet: "+err.Error())
		return
	}
	h.addHistory(r.Context(), "user", id, "update", "", "", "", "Testmail an "+email+" gesendet", getUser(r).ID)
	mailResult(w, true, "Testmail an "+email+" gesendet")
}

// UserMailNotificationsWeb: POST /users/{id}/mail-notifications (on=1|0, htmx)
func (h *Handler) UserMailNotificationsWeb(w http.ResponseWriter, r *http.Request) {
	id, _, _, ok := h.mailTarget(w, r)
	if !ok {
		return
	}
	on := r.FormValue("on") == "1"
	if _, err := h.db.Exec(r.Context(), `UPDATE users SET mail_notifications = $2 WHERE id = $1::uuid`, id, on); err != nil {
		mailResult(w, false, friendlyDBError(err))
		return
	}
	msg := "Statusmeldungen per E-Mail ausgeschaltet"
	if on {
		msg = "Statusmeldungen per E-Mail eingeschaltet"
	}
	h.addHistory(r.Context(), "user", id, "update", "mail_notifications", "", "", msg, getUser(r).ID)
	mailResult(w, true, msg)
}
