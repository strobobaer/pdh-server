package web

// E-Mail-Eingang, Abholung über Microsoft Graph (Paket E1). Es gibt nur ausgehende Verbindungen zu Graph (die Basisadressen
// microsoftGraphBase/microsoftLoginBase aus mail_graph.go, im Test auf einen lokalen Server gesetzt) mit der App-Anmeldung des
// Reiters Microsoft 365 (Client-Credentials, microsoftDirectoryToken): kein öffentlicher Eingang, keine neue Anmeldeart.
// Die App braucht dafür die Anwendungsberechtigungen Mail.ReadWrite (lesen, in den Ordner „PDH verarbeitet“ verschieben) und
// Mail.Send (Eingangsbestätigung), in Exchange per Anwendungsrichtlinie auf genau dieses Postfach beschränkt (Handbuch).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"pdh/internal/core/mailin"
)

var errMailinNoGraph = errors.New("Microsoft 365 ist nicht eingerichtet (Tenant-ID, Client-ID und Client-Secret im Reiter Microsoft 365)")

var mailinFolderRe = regexp.MustCompile(`^[\p{L}\p{N} ._-]{1,60}$`)

type mailinGraph struct {
	h      *Handler
	token  string
	user   string // Postfach (Pfadteil, schon maskiert)
	client *http.Client
}

func (h *Handler) mailinGraphFor(ctx context.Context, mb mailinMailbox) (*mailinGraph, error) {
	if !h.microsoftAppConfigured() {
		return nil, errMailinNoGraph
	}
	tok, err := h.microsoftDirectoryToken(ctx)
	if err != nil {
		return nil, fmt.Errorf("Microsoft-Anmeldung der App: %w", err)
	}
	return &mailinGraph{h: h, token: tok, user: url.PathEscape(mb.Address), client: &http.Client{Timeout: 40 * time.Second}}, nil
}

func (g *mailinGraph) base() string { return microsoftGraphBase + "/v1.0/users/" + g.user }

// do ruft Graph auf. Nur Adressen von microsoftGraphBase werden angesprochen (auch bei Folgeseiten).
func (g *mailinGraph) do(ctx context.Context, method, rawURL string, body []byte, prefer string) (*http.Response, error) {
	if !strings.HasPrefix(rawURL, microsoftGraphBase+"/") {
		return nil, errors.New("Graph: unerwartete Adresse")
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if prefer != "" {
		req.Header.Set("Prefer", prefer)
	}
	return g.client.Do(req)
}

// graphFail: Fehlertext zu einer Antwort ohne Erfolg (fester Text mit Code von Graph, nie der Rumpf).
func graphFail(what string, resp *http.Response) error {
	var e struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&e)
	msg := fmt.Sprintf("Microsoft Graph %s: HTTP %d", what, resp.StatusCode)
	if e.Error.Code != "" {
		msg += " " + e.Error.Code
	}
	switch resp.StatusCode {
	case http.StatusForbidden, http.StatusUnauthorized:
		msg += " – fehlt der App die Anwendungsberechtigung Mail.ReadWrite (bzw. Mail.Send) mit Administratorzustimmung, oder sperrt die Anwendungsrichtlinie das Postfach?"
	case http.StatusNotFound:
		msg += " – gibt es dieses Postfach im Tenant?"
	}
	return &graphHTTPError{Status: resp.StatusCode, Msg: msg}
}

type graphMailAddr struct {
	EmailAddress struct{ Name, Address string } `json:"emailAddress"`
}

type graphMail struct {
	ID                string        `json:"id"`
	InternetMessageID string        `json:"internetMessageId"`
	Subject           string        `json:"subject"`
	Received          time.Time     `json:"receivedDateTime"`
	From              graphMailAddr `json:"from"`
	Sender            graphMailAddr `json:"sender"`
	Body              struct {
		ContentType string `json:"contentType"`
		Content     string `json:"content"`
	} `json:"body"`
	HasAttachments bool `json:"hasAttachments"`
	Headers        []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"internetMessageHeaders"`
}

const graphMailSelect = "id,internetMessageId,subject,receivedDateTime,from,sender,body,hasAttachments,internetMessageHeaders"

// listInbox: die ältesten ungeordneten Mails im Posteingang (verarbeitete liegen im Ordner „PDH verarbeitet“).
func (g *mailinGraph) listInbox(ctx context.Context, top int) ([]graphMail, error) {
	u := fmt.Sprintf("%s/mailFolders/inbox/messages?$top=%d&$orderby=receivedDateTime%%20asc&$select=%s", g.base(), top, graphMailSelect)
	resp, err := g.do(ctx, http.MethodGet, u, nil, `outlook.body-content-type="text"`)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, graphFail("Posteingang lesen", resp)
	}
	var out struct {
		Value []graphMail `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("Microsoft Graph: Antwort nicht lesbar: %w", err)
	}
	return out.Value, nil
}

type graphAttachment struct {
	ID          string `json:"id"`
	Type        string `json:"@odata.type"`
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	IsInline    bool   `json:"isInline"`
}

// attachments liest die Anhänge einer Mail. Erlaubte werden heruntergeladen (höchstens maxEach Byte je Datei), alle
// anderen nur gemeldet (Status blocked_type bzw. too_large), damit nichts Unnötiges ins PDH kommt.
func (g *mailinGraph) attachments(ctx context.Context, msgID string, maxEach int64) ([]mailinAtt, error) {
	u := fmt.Sprintf("%s/messages/%s/attachments?$select=id,name,contentType,size,isInline&$top=50", g.base(), url.PathEscape(msgID))
	resp, err := g.do(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, err
	}
	var list struct {
		Value []graphAttachment `json:"value"`
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return nil, graphFail("Anhänge lesen", resp)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&list)
	resp.Body.Close()
	if err != nil {
		return nil, fmt.Errorf("Microsoft Graph: Antwort nicht lesbar: %w", err)
	}
	var out []mailinAtt
	for _, a := range list.Value {
		at := mailinAtt{Name: a.Name, Mime: a.ContentType, Size: a.Size, Skip: a.IsInline}
		switch {
		case at.Skip:
		case !strings.HasSuffix(a.Type, "fileAttachment"):
			at.Status = "blocked_type" // angehängte Nachricht oder Verknüpfung: nicht unterstützt
		case mailin.CheckAttachment(a.Name, a.Size, maxEach) != mailin.AttOK:
			at.Status = mailin.CheckAttachment(a.Name, a.Size, maxEach)
		default:
			data, derr := g.download(ctx, msgID, a.ID, maxEach)
			if errors.Is(derr, errAttTooBig) {
				at.Status = mailin.AttTooLarge
			} else if derr != nil {
				return nil, derr
			}
			at.Data = data
		}
		out = append(out, at)
	}
	return out, nil
}

var errAttTooBig = errors.New("Anhang zu groß")

func (g *mailinGraph) download(ctx context.Context, msgID, attID string, maxBytes int64) ([]byte, error) {
	u := fmt.Sprintf("%s/messages/%s/attachments/%s/$value", g.base(), url.PathEscape(msgID), url.PathEscape(attID))
	resp, err := g.do(ctx, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, graphFail("Anhang laden", resp)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, errAttTooBig
	}
	return data, nil
}

// folderID liefert die Kennung des Ordners (oberste Ebene), legt ihn bei Bedarf an.
func (g *mailinGraph) folderID(ctx context.Context, name string) (string, error) {
	if !mailinFolderRe.MatchString(name) {
		return "", errors.New("Der Name des Ordners für verarbeitete Mails ist ungültig")
	}
	resp, err := g.do(ctx, http.MethodGet, g.base()+"/mailFolders?$top=200&$select=id,displayName", nil, "")
	if err != nil {
		return "", err
	}
	var list struct {
		Value []struct{ ID, DisplayName string } `json:"value"`
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		return "", graphFail("Ordner lesen", resp)
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list)
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	for _, f := range list.Value {
		if strings.EqualFold(f.DisplayName, name) {
			return f.ID, nil
		}
	}
	body, _ := json.Marshal(map[string]string{"displayName": name})
	resp, err = g.do(ctx, http.MethodPost, g.base()+"/mailFolders", body, "")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", graphFail("Ordner anlegen", resp)
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&created); err != nil || created.ID == "" {
		return "", errors.New("Microsoft Graph: Ordner angelegt, aber keine Kennung erhalten")
	}
	return created.ID, nil
}

func (g *mailinGraph) move(ctx context.Context, msgID, folderID string) error {
	body, _ := json.Marshal(map[string]string{"destinationId": folderID})
	resp, err := g.do(ctx, http.MethodPost, g.base()+"/messages/"+url.PathEscape(msgID)+"/move", body, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return graphFail("Mail verschieben", resp)
	}
	return nil
}

// send schickt eine Mail aus dem Postfach. Die Kopfzeile X-PDH-Auto kennzeichnet sie als automatisch (Graph erlaubt nur
// X-Kopfzeilen); unsere Abholung verwirft Mails damit wieder, so entsteht keine Schleife.
func (g *mailinGraph) send(ctx context.Context, to, subject, text string) error {
	msg := map[string]any{
		"subject":                subject,
		"body":                   map[string]string{"contentType": "Text", "content": text},
		"toRecipients":           []map[string]any{{"emailAddress": map[string]string{"address": to}}},
		"internetMessageHeaders": []map[string]string{{"name": "X-PDH-Auto", "value": "1"}},
	}
	body, _ := json.Marshal(map[string]any{"message": msg, "saveToSentItems": false})
	resp, err := g.do(ctx, http.MethodPost, g.base()+"/sendMail", body, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return graphFail("sendMail", resp)
	}
	return nil
}

// ── Eingangsbestätigung ─────────────────────────────────────

const mailinDefaultAck = "Guten Tag,\n\nIhre Nachricht „{titel}“ ist bei uns eingegangen und als {art} angelegt worden.\nBezugscode: {code}\n\n" +
	"Möchten Sie etwas ergänzen, antworten Sie auf diese Mail und lassen Sie den Code im Betreff stehen.\n\nDiese Nachricht wurde automatisch verschickt."

func mailinAckBody(tpl, title, kind, code string) string {
	if strings.TrimSpace(tpl) == "" {
		tpl = mailinDefaultAck
	}
	art := "Ticket"
	if kind == "fault" {
		art = "Störung"
	}
	return strings.NewReplacer("{titel}", title, "{art}", art, "{code}", code).Replace(tpl)
}

func (h *Handler) mailinSendAck(ctx context.Context, g *mailinGraph, mb mailinMailbox, res mailinResult, to string) {
	if !mb.AckEnabled || res.Code == "" || to == "" || h.testCopyActive(ctx) {
		return
	}
	title := truncRunes(res.Title, 100)
	subj := mailin.RefTag(res.Kind, res.Code) + " Eingangsbestätigung: " + title
	if err := g.send(ctx, to, subj, mailinAckBody(mb.AckText, title, res.Kind, res.Code)); err != nil {
		componentLog("mailin").Warn().Err(err).Str("postfach", mb.Name).Msg("eingangsbestätigung nicht gesendet")
		return
	}
	_, _ = h.db.Exec(ctx, `UPDATE mailin_messages SET ack_sent_at = now() WHERE id = $1::uuid`, res.MessageID)
}

// ── Abholung ────────────────────────────────────────────────

// mailinPoll holt die Mails eines Postfachs ab und verarbeitet sie. Liefert die Zahl der verarbeiteten Mails. Die
// Prüfliste füllende Mails lösen am Ende einen Hinweis aus.
func (h *Handler) mailinPoll(ctx context.Context, mb mailinMailbox) (int, error) {
	if h.testCopyActive(ctx) {
		return 0, errors.New("Testkopie: Mails werden hier nicht abgeholt")
	}
	g, err := h.mailinGraphFor(ctx, mb)
	if err != nil {
		return 0, err
	}
	msgs, err := g.listInbox(ctx, mailinMaxPerRun)
	if err != nil {
		return 0, err
	}
	folder := ""
	moveOut := func(m graphMail) error {
		if folder == "" {
			f, err := g.folderID(ctx, mb.ProcessedFolder)
			if err != nil {
				return err
			}
			folder = f
		}
		return g.move(ctx, m.ID, folder)
	}
	done, review := 0, 0
	var firstErr error
	for _, m := range msgs {
		if ctx.Err() != nil {
			break
		}
		in := mailinIncoming{GraphID: m.ID, InternetID: m.InternetMessageID, Subject: m.Subject, Received: m.Received}
		in.FromAddr, in.FromName = m.From.EmailAddress.Address, m.From.EmailAddress.Name
		if in.FromAddr == "" {
			in.FromAddr, in.FromName = m.Sender.EmailAddress.Address, m.Sender.EmailAddress.Name
		}
		in.Body = m.Body.Content
		pairs := make([][2]string, 0, len(m.Headers))
		for _, hd := range m.Headers {
			pairs = append(pairs, [2]string{hd.Name, hd.Value})
		}
		in.Headers = mailin.NewHeaders(pairs)
		var load func() ([]mailinAtt, error)
		if m.HasAttachments {
			load = func() ([]mailinAtt, error) { return g.attachments(ctx, m.ID, int64(mb.MaxAttachmentMB)<<20) }
		}
		res, perr := h.mailinProcess(ctx, mb, in, load)
		if perr != nil {
			key := mb.ID + "|" + m.ID
			componentLog("mailin").Error().Err(perr).Str("postfach", mb.Name).Msg("mail nicht verarbeitet")
			if firstErr == nil {
				firstErr = perr
			}
			if mailinFailed(key) < mailinMaxFails {
				continue
			}
			if res, perr = h.mailinParkFailed(ctx, mb, in); perr != nil {
				continue
			}
		}
		if err := moveOut(m); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue // beim nächsten Lauf als Doppelte erkannt und nur noch verschoben
		}
		if res.Duplicate {
			continue
		}
		done++
		switch res.Status {
		case mailinStatusRev:
			review++
		case mailinStatusOK:
			if res.Known {
				h.mailinSendAck(ctx, g, mb, res, mailin.NormAddr(in.FromAddr))
			}
		}
	}
	h.mailinNotify(ctx, review)
	return done, firstErr
}

// mailinParkFailed: eine Mail, die wiederholt nicht verarbeitet werden konnte, kommt ohne Text in die Prüfliste (Grund
// „Verarbeitung fehlgeschlagen“), damit sie nicht ewig im Posteingang hängt und jemand nachsieht.
func (h *Handler) mailinParkFailed(ctx context.Context, mb mailinMailbox, in mailinIncoming) (mailinResult, error) {
	if in.InternetID == "" {
		in.InternetID = "graph:" + in.GraphID
	}
	var id string
	err := h.db.QueryRow(ctx, `INSERT INTO mailin_messages (mailbox_id, internet_id, graph_id, received_at, from_addr, subject, status, reason)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, 'review', $7) ON CONFLICT (mailbox_id, internet_id) DO NOTHING RETURNING id::text`,
		mb.ID, in.InternetID, in.GraphID, in.Received, mailin.NormAddr(in.FromAddr), mailin.NormalizeSubject(in.Subject), reasonError).Scan(&id)
	if err != nil {
		return mailinResult{}, err
	}
	return mailinResult{Status: mailinStatusRev, Reason: reasonError, MessageID: id}, nil
}

// mailinCheck: „Postfach lesbar“ – liest einen Eintrag des Posteingangs und den Ordner, ändert nichts.
func (h *Handler) mailinCheck(ctx context.Context, mb mailinMailbox) error {
	g, err := h.mailinGraphFor(ctx, mb)
	if err != nil {
		return err
	}
	if _, err := g.listInbox(ctx, 1); err != nil {
		return err
	}
	return nil
}

// mailinTestMail: schickt eine Testmail aus dem Postfach an die Adresse der anfragenden Person.
func (h *Handler) mailinTestMail(ctx context.Context, mb mailinMailbox, to string) error {
	if h.testCopyActive(ctx) {
		return errors.New("Testkopie: es werden keine Mails gesendet")
	}
	g, err := h.mailinGraphFor(ctx, mb)
	if err != nil {
		return err
	}
	return g.send(ctx, to, "Testmail des PDH (E-Mail-Eingang)", "Diese Testmail zeigt, dass das PDH aus dem Postfach "+mb.Address+" senden darf.\nSie wurde automatisch verschickt.")
}

// mailinTick: einmal je halbe Minute. Fällige Postfächer werden einzeln beansprucht (UPDATE … RETURNING), so holt auch bei
// zwei Programmen nur eines ab.
func (h *Handler) mailinTick(ctx context.Context) {
	if h.db == nil || h.Mirror().On || h.maintSkip("mailin") {
		return
	}
	h.mailinPurgeTick(ctx) // Aufbewahrung: höchstens einmal am Tag (Paket E2)
	boxes, err := h.mailinMailboxes(ctx)
	if err != nil {
		componentLog("mailin").Error().Err(err).Msg("postfächer lesen")
		return
	}
	for _, mb := range boxes {
		if !mb.Enabled || ctx.Err() != nil {
			continue
		}
		tag, err := h.db.Exec(ctx, `UPDATE mailin_mailboxes SET last_poll_at = now() WHERE id = $1::uuid AND enabled
			AND (last_poll_at IS NULL OR last_poll_at <= now() - make_interval(mins => poll_minutes))`, mb.ID)
		if err != nil || tag.RowsAffected() == 0 {
			continue
		}
		h.mailinRun(ctx, mb)
	}
}

// mailinRun: ein Durchgang mit Zeitgrenze; das Ergebnis steht am Postfach.
func (h *Handler) mailinRun(ctx context.Context, mb mailinMailbox) (int, error) {
	runCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	n, err := h.mailinPoll(runCtx, mb)
	msg := ""
	if err != nil {
		msg = truncRunes(err.Error(), 400)
		componentLog("mailin").Error().Err(err).Str("postfach", mb.Name).Msg("abholung")
	}
	_, _ = h.db.Exec(ctx, `UPDATE mailin_mailboxes SET last_poll_at = now(), last_error = $2,
		last_ok_at = CASE WHEN $2 = '' THEN now() ELSE last_ok_at END WHERE id = $1::uuid`, mb.ID, msg)
	return n, err
}

// StartMailIn: Takt der Abholung (nur auf dem aktiven Server; ohne eingeschaltetes Postfach geschieht nichts).
func (h *Handler) StartMailIn(ctx context.Context) {
	if h.db == nil {
		return
	}
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				h.mailinTick(ctx)
			}
		}
	}()
}
