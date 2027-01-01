package web

// E-Mail-Eingang (Pakete E0/E1, Entwurf docs/superpowers/specs/2026-12-22-mail-eingang-design.md, Migration 446):
// Eine Mail an ein Postfach des Betriebs wird zu einem Ticket oder einer Störung – oder landet zuerst in der Prüfliste.
//
//	mailin.go        Postfächer und die Verarbeitung einer Mail (Regeln, Anlegen, Anhänge, Hinweise)
//	mailin_graph.go  Abholung über Microsoft Graph, Verschieben, Eingangsbestätigung, Takt
//	mailin_web.go    Seiten (Prüfliste, Einstellungen) und Entscheidungen
//	internal/core/mailin  reine Regeln (Absenderprüfung, Auto-Antworten, Text, Anhänge, Entscheidung)
//
// Rechte: mailin.review (Prüfliste) und mailin.admin (Postfach einrichten, löschen). Die Prüfliste hat keine Abteilung,
// deshalb verlangt jeder Weg das Recht überall (hasPermEverywhere, gateRules mit gateEverywhere).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/core/assignees"
	recorigin "pdh/internal/core/origin"
	"pdh/internal/core/mailin"
	"pdh/internal/modules/attachments"
	"pdh/internal/modules/faults"
	"pdh/internal/modules/tickets"
)

const (
	permMailinReview = "mailin.review"
	permMailinAdmin  = "mailin.admin"

	mailinRef       = "mailin"
	mailinStatusRev = "review"
	mailinStatusOK  = "created"
	mailinStatusOut = "discarded"

	reasonError = "error" // Verarbeitung fehlgeschlagen (nach mehreren Versuchen)

	mailinMaxPerRun = 50
	mailinMaxFails  = 5
)

// mailinDir: Ordner der Anhänge, solange sie nicht am Vorgang hängen (unter uploads, von /uploads gesperrt).
const mailinDir = "mailin"

// mailinMailbox: eine Zeile von mailin_mailboxes.
type mailinMailbox struct {
	ID, Name, Address              string
	Enabled                        bool
	PollMinutes                    int
	DefaultKind                    string
	FaultKeyword, StrictSender     bool
	TrustedAuthServ                string
	MaxAttachmentMB, MaxMailMB     int
	PerSenderHour                  int
	ClamdAddr, ProcessedFolder     string
	AckEnabled                     bool
	AckText, DefaultInfrastructure string
	LastPollAt, LastOKAt           *time.Time
	LastError                      string
	// Paket E2: Antworten, Schlüsselwörter (FaultKeyword schaltet die Störungswörter ein; Ticketwörter gelten, solange welche stehen)
	ReplyComment, ReplyClosed       bool
	FaultKeywords, TicketKeywords   string
}

const mailinMailboxCols = `id::text, name, address, enabled, poll_minutes, default_kind, fault_keyword, strict_sender, trusted_authserv,
	max_attachment_mb, max_mail_mb, per_sender_hour, clamd_addr, processed_folder, ack_enabled, ack_text,
	COALESCE(default_infrastructure_id::text, ''), last_poll_at, last_ok_at, last_error,
	reply_comment, reply_closed, fault_keywords, ticket_keywords`

func scanMailinMailbox(row pgx.Row) (mailinMailbox, error) {
	var m mailinMailbox
	err := row.Scan(&m.ID, &m.Name, &m.Address, &m.Enabled, &m.PollMinutes, &m.DefaultKind, &m.FaultKeyword, &m.StrictSender,
		&m.TrustedAuthServ, &m.MaxAttachmentMB, &m.MaxMailMB, &m.PerSenderHour, &m.ClamdAddr, &m.ProcessedFolder, &m.AckEnabled,
		&m.AckText, &m.DefaultInfrastructure, &m.LastPollAt, &m.LastOKAt, &m.LastError,
		&m.ReplyComment, &m.ReplyClosed, &m.FaultKeywords, &m.TicketKeywords)
	return m, err
}

// kindByKeyword: Art nach den Schlüsselwörtern des Postfachs („fault“, „ticket“ oder "").
func (mb mailinMailbox) kindByKeyword(subject string) string {
	var fw, tw []string
	if mb.FaultKeyword {
		fw, _ = mailin.SplitKeywords(mb.FaultKeywords)
	}
	tw, _ = mailin.SplitKeywords(mb.TicketKeywords)
	return mailin.KindByKeyword(subject, fw, tw)
}

func (h *Handler) mailinMailboxes(ctx context.Context) ([]mailinMailbox, error) {
	rows, err := h.db.Query(ctx, `SELECT `+mailinMailboxCols+` FROM mailin_mailboxes ORDER BY lower(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []mailinMailbox
	for rows.Next() {
		m, err := scanMailinMailbox(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (h *Handler) mailinMailboxByID(ctx context.Context, id string) (mailinMailbox, error) {
	return scanMailinMailbox(h.db.QueryRow(ctx, `SELECT `+mailinMailboxCols+` FROM mailin_mailboxes WHERE id = $1::uuid`, id))
}

// mailinIncoming: eine abgeholte Mail, schon aus Graph gelesen.
type mailinIncoming struct {
	GraphID, InternetID, Subject string
	FromAddr, FromName, Body     string
	Received                     time.Time
	Headers                      mailin.Headers
}

// mailinAtt: ein Anhang im Speicher (die Abholung liest ihn erst, wenn die Mail nicht schon verworfen ist).
type mailinAtt struct {
	Name, Mime string
	Size       int64
	Data       []byte
	Skip       bool   // eingebettetes Bild aus der Signatur: ausblenden
	Status     string // schon bekannt (z. B. nicht unterstützte Art), sonst leer
}

// mailinResult: was mit der Mail geschah.
type mailinResult struct {
	Duplicate  bool
	Status     string // created, review, discarded
	Reason     string
	Kind       string
	RefType    string
	RefID      string
	Code       string
	MessageID  string
	SenderUser string
	Title      string
	Known      bool
}

// mailinAttempts zählt Fehlversuche je Nachricht (nur im Speicher): Nach mailinMaxFails Versuchen kommt die Mail mit dem
// Grund „Verarbeitung fehlgeschlagen“ in die Prüfliste, damit sie nicht ewig hängt.
var mailinAttempts = struct {
	sync.Mutex
	n map[string]int
}{n: map[string]int{}}

func mailinFailed(key string) int {
	mailinAttempts.Lock()
	defer mailinAttempts.Unlock()
	if len(mailinAttempts.n) > 5000 {
		mailinAttempts.n = map[string]int{}
	}
	mailinAttempts.n[key]++
	return mailinAttempts.n[key]
}

// mailinProcess wendet die Regeln auf eine Mail an, legt Vorgang und Anhänge an und schreibt die Zeile in mailin_messages.
// Alles Wichtige geschieht in einer Transaktion; Dateien werden vorher geschrieben und bei einem Fehler entfernt.
// Doppelte (gleiche Nachrichten-ID) werden erkannt und ändern nichts.
func (h *Handler) mailinProcess(ctx context.Context, mb mailinMailbox, in mailinIncoming, loadAtts func() ([]mailinAtt, error)) (res mailinResult, err error) {
	if in.InternetID == "" {
		in.InternetID = "graph:" + in.GraphID
	}
	var dup string
	switch e := h.db.QueryRow(ctx, `SELECT status FROM mailin_messages WHERE mailbox_id = $1::uuid AND internet_id = $2`, mb.ID, in.InternetID).Scan(&dup); {
	case e == nil:
		return mailinResult{Duplicate: true, Status: dup}, nil
	case !errors.Is(e, pgx.ErrNoRows):
		return res, e
	}
	from := mailin.NormAddr(in.FromAddr)
	subject := mailin.NormalizeSubject(in.Subject)
	body := mailin.CleanText(in.Body)
	fromName := truncRunes(mailin.CleanLine(in.FromName), 120)

	// Tatsachen zur Mail
	f := mailin.Input{Subject: in.Subject, DefaultKind: mb.DefaultKind, KeywordKind: mb.kindByKeyword(in.Subject), Strict: mb.StrictSender,
		Empty: subject == "" && body == ""}
	f.Auto, _ = mailin.AutoGenerated(in.Headers, from, in.Subject)
	if from == "" {
		f.Auto = true // ohne brauchbare Absenderadresse gibt es niemanden, dem man antworten könnte
	}
	cfgFrom := mailin.NormAddr(mailAddrOnly(h.mailConfig().From))
	var ownBox bool
	if err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailin_mailboxes WHERE lower(address) = $1)`, from).Scan(&ownBox); err != nil {
		return res, err
	}
	f.Own = ownBox || (cfgFrom != "" && from == cfgFrom)
	var rateN int
	// Sperrliste: die Adresse selbst oder ihre ganze Domain („@firma.de“)
	if err = h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM mailin_blocked WHERE address = ANY($2::text[])),
			(SELECT count(*) FROM mailin_messages WHERE lower(from_addr) = $1 AND created_at > now() - interval '1 hour')`,
		from, mailin.BlockCandidates(from)).Scan(&f.Blocked, &rateN); err != nil {
		return res, err
	}
	f.RateExceeded = rateN >= mb.PerSenderHour
	senderUser := ""
	if from != "" {
		rows, qerr := h.db.Query(ctx, `SELECT id::text FROM users WHERE lower(email) = $1 AND active AND NOT is_bot AND NOT is_system_user LIMIT 2`, from)
		if qerr != nil {
			return res, qerr
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		if len(ids) == 1 { // zwei Konten mit derselben Adresse: nicht raten
			senderUser, f.Known = ids[0], true
		}
	}
	authOK, authWhy := mailin.SenderAuth(in.Headers, from, mailinSplit(mb.TrustedAuthServ))
	f.AuthPass = authOK
	replyKind, replyCode := mailin.FindRef(in.Subject)
	var reply mailinReplyInfo
	if replyCode != "" {
		f.IsReply = true
		if reply, err = h.mailinReplyLookup(ctx, mb, replyKind, replyCode, from); err != nil {
			return res, err
		}
		f.ReplyOK, f.ReplyWhy, f.ReplyKind = reply.OK, reply.Why, reply.Kind
	}
	dec := mailin.Decide(f)

	// Anhänge nur, wenn die Mail nicht ohnehin verworfen wird
	var atts []mailinAtt
	var stored []mailinStoredAtt
	if dec.Action != mailin.ActDiscard && loadAtts != nil {
		if atts, err = loadAtts(); err != nil {
			return res, err
		}
		stored = h.mailinCheckAttachments(ctx, mb, atts)
		for _, s := range stored {
			if s.Status == "infected" {
				f.Infected = true
			}
		}
		dec = mailin.Decide(f)
	}

	var msgID string
	if err = h.db.QueryRow(ctx, `SELECT pdh_uuid_v7()::text`).Scan(&msgID); err != nil {
		return res, err
	}
	var written []string
	defer func() {
		if err != nil {
			for _, p := range written {
				_ = os.Remove(p)
			}
			_ = os.Remove(filepath.Join(attachments.UploadDir, mailinDir, msgID))
		}
	}()
	keep := dec.Action != mailin.ActDiscard
	if keep {
		for i := range stored {
			if stored[i].Data == nil || stored[i].Status == "infected" || stored[i].Status == "blocked_type" || stored[i].Status == "too_large" {
				continue
			}
			rel := filepath.Join(mailinDir, msgID, fmt.Sprintf("%d-%s", i+1, stored[i].Name))
			abs := filepath.Join(attachments.UploadDir, rel)
			if err = os.MkdirAll(filepath.Dir(abs), 0o750); err != nil {
				return res, err
			}
			if err = os.WriteFile(abs, stored[i].Data, 0o640); err != nil {
				return res, err
			}
			written = append(written, abs)
			stored[i].Path = filepath.ToSlash(rel)
		}
	}

	storeBody, storeSubject, storeName := "", "", ""
	if keep {
		storeBody, storeSubject, storeName = body, subject, fromName
	}
	status := mailinStatusOut
	switch dec.Action {
	case mailin.ActReview:
		status = mailinStatusRev
	case mailin.ActCreate, mailin.ActComment:
		status = mailinStatusOK
	}
	kind := dec.Kind
	if kind == "" {
		kind = "ticket"
	}
	res = mailinResult{Status: status, Reason: dec.Reason, Kind: kind, MessageID: msgID, SenderUser: senderUser, Known: f.Known, Title: subject}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err = tx.Exec(ctx, `INSERT INTO mailin_messages (id, mailbox_id, internet_id, graph_id, received_at, from_addr, from_name, subject, body,
			auth_pass, auth_detail, status, reason, kind, sender_user_id, reply_code)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15, '')::uuid, $16)`,
		msgID, mb.ID, in.InternetID, in.GraphID, in.Received, from, storeName, storeSubject, storeBody, authOK, authWhy, status, dec.Reason, kind, senderUser,
		keepIf(keep, replyCode)); err != nil {
		return res, err
	}
	for _, s := range stored {
		if !keep {
			break
		}
		if _, err = tx.Exec(ctx, `INSERT INTO mailin_attachments (message_id, filename, mimetype, size_bytes, filepath, status, detail)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7)`, msgID, s.Name, s.Mime, s.Size, s.Path, s.Status, s.Detail); err != nil {
			return res, err
		}
	}
	var after func()
	if dec.Action == mailin.ActComment {
		text := mailinCommentText(body, fromName, from, in.Received, false)
		if err = h.mailinCommentTx(ctx, tx, msgID, reply.RefType, reply.RefID, senderUser, "", text); err != nil {
			return res, err
		}
		res.RefType, res.RefID = reply.RefType, reply.RefID
		var delivered []string
		delivered, err = h.mailinDeliverTx(ctx, tx, msgID, reply.RefType, reply.RefID, senderUser)
		written = append(written, delivered...)
		if err != nil {
			return res, err
		}
		author := senderUser
		after = func() { h.mailinNotifyReply(context.WithoutCancel(ctx), reply.RefType, reply.RefID, author) }
	}
	if dec.Action == mailin.ActCreate {
		var created *mailinCreated
		created, err = h.mailinCreateTx(ctx, tx, mb, msgID, kind, subject, body, from, fromName, in.Received, senderUser, "")
		if err != nil {
			return res, err
		}
		res.RefType, res.RefID, res.Code, after = created.RefType, created.RefID, created.Code, created.After
		var delivered []string
		delivered, err = h.mailinDeliverTx(ctx, tx, msgID, created.RefType, created.RefID, senderUser)
		written = append(written, delivered...) // bei einem Fehler zurückrollen und Kopien entfernen
		if err != nil {
			return res, err
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return res, err
	}
	written = nil // festgeschrieben: nichts mehr aufräumen
	if after != nil {
		after()
	}
	return res, nil
}

// mailinStoredAtt: Ergebnis der Prüfung eines Anhangs.
type mailinStoredAtt struct {
	Name, Mime, Status, Detail, Path string
	Size                             int64
	Data                             []byte
}

// mailinCheckAttachments prüft Dateityp und Größe, schickt erlaubte Anhänge zum Virenscanner (falls eingerichtet) und
// entscheidet je Anhang: clean (geprüft), unscanned (kein Scanner: bleibt gesperrt), infected, blocked_type, too_large, error.
// Gesamtgröße über max_mail_mb: der Rest ist „zu groß“.
func (h *Handler) mailinCheckAttachments(ctx context.Context, mb mailinMailbox, atts []mailinAtt) []mailinStoredAtt {
	maxEach := int64(mb.MaxAttachmentMB) << 20
	maxAll := int64(mb.MaxMailMB) << 20
	var total int64
	var out []mailinStoredAtt
	for _, a := range atts {
		if a.Skip {
			continue
		}
		s := mailinStoredAtt{Name: mailin.SafeFilename(a.Name), Mime: truncRunes(a.Mime, 100), Size: a.Size}
		size := a.Size
		if len(a.Data) > 0 {
			size = int64(len(a.Data))
			s.Size = size
		}
		st := mailin.CheckAttachment(a.Name, size, maxEach)
		switch {
		case a.Status != "":
			s.Status = a.Status
		case st == mailin.AttBlockedType:
			s.Status = "blocked_type"
		case st == mailin.AttTooLarge || total+size > maxAll:
			s.Status = "too_large"
		default:
			total += size
			s.Data = a.Data
			switch {
			case len(a.Data) == 0:
				s.Status, s.Detail = "error", "leer"
			case strings.TrimSpace(mb.ClamdAddr) == "":
				s.Status, s.Detail = "unscanned", "kein Virenscanner eingerichtet"
			default:
				inf, sig, err := mailin.ScanClamd(ctx, mb.ClamdAddr, strings.NewReader(string(a.Data)), maxEach)
				switch {
				case err != nil:
					s.Status, s.Detail = "unscanned", "Virenscanner nicht erreichbar" // bleibt gesperrt, nie „sauber“ raten
				case inf:
					s.Status, s.Detail, s.Data = "infected", truncRunes(sig, 120), nil
				default:
					s.Status = "clean"
				}
			}
		}
		if s.Status == "blocked_type" || s.Status == "too_large" {
			s.Data = nil
		}
		out = append(out, s)
	}
	return out
}

type mailinCreated struct {
	RefType, RefID, Code string
	After                func() // nach dem Festschreiben aufrufen (Ereignisse, Broker)
}

// mailinCreateTx legt Ticket oder Störung in der Transaktion an und vermerkt Verweis und Bezugscode an der Mail.
// by ist der Ersteller (bekannter Absender oder entscheidende Person). reporter: Absender als Meldender, wenn er kein
// Konto hat bzw. eine andere Person entscheidet.
func (h *Handler) mailinCreateTx(ctx context.Context, tx pgx.Tx, mb mailinMailbox, msgID, kind, subject, body, from, fromName string,
	received time.Time, by, decidedBy string) (*mailinCreated, error) {
	creator := by
	reporter := ""
	if creator == "" || decidedBy != "" {
		creator = decidedBy
		reporter = truncRunes(strings.TrimSpace(fromName+" <"+from+">"), 200)
	}
	if creator == "" {
		return nil, errors.New("mailin: kein Ersteller")
	}
	title := subject
	if title == "" {
		title = "E-Mail ohne Betreff"
	}
	title = truncRunes(title, 200)
	desc := body
	if desc != "" {
		desc += "\n\n"
	}
	desc += "— E-Mail von " + strings.TrimSpace(fromName+" <"+from+">") + ", empfangen " + received.In(workLocation).Format("02.01.2006 15:04")
	var infra *string
	if mb.DefaultInfrastructure != "" {
		v := mb.DefaultInfrastructure
		infra = &v
	}
	code := mailin.NewRefCode()
	out := &mailinCreated{Code: code}
	switch kind {
	case "fault":
		f, err := h.faults.CreateInTx(ctx, tx, &faults.CreateFaultInput{Title: title, Description: desc, Symptoms: []string{}, Severity: faults.SeverityMedium,
			InfrastructureID: infra, Origin: recorigin.Mail, OriginLabel: mb.Name, ReporterName: reporter}, creator)
		if err != nil {
			return nil, err
		}
		out.RefType, out.RefID = "fault", f.ID
		out.After = func() { h.faults.AfterCreate(f); h.dispatchToBrokers(context.WithoutCancel(ctx), "fault", f.ID, title, "medium", "", creator) }
	default:
		t, err := h.tickets.CreateInTx(ctx, tx, &tickets.CreateInput{Title: title, Description: desc, Priority: tickets.Priority("medium"),
			InfrastructureID: infra, Tags: []string{}, Origin: recorigin.Mail, OriginLabel: mb.Name, ReporterName: reporter}, creator)
		if err != nil {
			return nil, err
		}
		out.RefType, out.RefID = "ticket", t.ID
		out.After = func() { h.tickets.AfterCreate(t); h.dispatchToBrokers(context.WithoutCancel(ctx), "ticket", t.ID, title, "medium", "", creator) }
	}
	if _, err := tx.Exec(ctx, `UPDATE mailin_messages SET status = 'created', kind = $2, ref_type = $3, ref_id = $4::uuid, ref_code = $5,
			decided_by = NULLIF($6, '')::uuid, decided_at = CASE WHEN $6 = '' THEN NULL ELSE now() END WHERE id = $1::uuid`,
		msgID, kind, out.RefType, out.RefID, code, decidedBy); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
		VALUES ($1, $2::uuid, 'mail', 'mailin', $3, $4::uuid, $5)`, out.RefType, out.RefID, from, creator, "Aus einer E-Mail von "+from+" angelegt (Postfach "+mb.Name+")"); err != nil {
		return nil, err
	}
	return out, nil
}

// mailinDeliverTx hängt die geprüften Anhänge der Mail an den Vorgang (Kopie in uploads/<Art>/<Id>/). Gesperrte
// (unscanned), verseuchte und nicht erlaubte bleiben an der Mail. Liefert die geschriebenen Dateien (zum Aufräumen).
func (h *Handler) mailinDeliverTx(ctx context.Context, tx pgx.Tx, msgID, refType, refID, userID string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, filename, mimetype, size_bytes, filepath FROM mailin_attachments
		WHERE message_id = $1::uuid AND status = 'clean' AND attachment_id IS NULL AND filepath <> '' ORDER BY created_at, id`, msgID)
	if err != nil {
		return nil, err
	}
	type rec struct {
		id, name, mime, path string
		size                 int64
	}
	var list []rec
	for rows.Next() {
		var r rec
		if err := rows.Scan(&r.id, &r.name, &r.mime, &r.size, &r.path); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	repo := attachments.NewRepositoryTx(tx)
	var written []string
	for i, r := range list {
		src := filepath.Join(attachments.UploadDir, filepath.FromSlash(r.path))
		data, err := os.ReadFile(src)
		if err != nil {
			return written, err
		}
		rel := filepath.Join(refType, refID, fmt.Sprintf("%d-%d%s", time.Now().UnixNano(), i, strings.ToLower(filepath.Ext(r.name))))
		dst := filepath.Join(attachments.UploadDir, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return written, err
		}
		written = append(written, dst)
		a := &attachments.Attachment{RefType: refType, RefID: refID, Filename: r.name, Filepath: filepath.ToSlash(rel), Mimetype: r.mime,
			SizeBytes: int(r.size), Caption: "per E-Mail", CreatedBy: userID}
		if err := repo.Save(ctx, a); err != nil {
			return written, err
		}
		if _, err := tx.Exec(ctx, `UPDATE mailin_attachments SET attachment_id = $2::uuid WHERE id = $1::uuid`, r.id, a.ID); err != nil {
			return written, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
			VALUES ($1, $2::uuid, 'attachment', 'attachments', $3, $4::uuid, 'Anhang aus der E-Mail hinzugefügt')`, refType, refID, r.name, userID); err != nil {
			return written, err
		}
	}
	return written, nil
}

// mailinRecipients: wer bei neuen Mails in der Prüfliste benachrichtigt wird – die Broker für E-Mail-Eingang; sind es keine,
// die Broker für Tickets und Störungen, danach die Administratoren. Nur Personen, die die Prüfliste auch bearbeiten dürfen
// (das Recht gilt überall); der Haken allein gibt keinen Zugriff.
func (h *Handler) mailinRecipients(ctx context.Context) []string {
	pick := func(q string) []string {
		rows, err := h.db.Query(ctx, q)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id, role string
			if rows.Scan(&id, &role) != nil {
				continue
			}
			if h.rbac == nil || !h.rbac.HasPermissionForUser(id, role, permMailinReview) {
				continue
			}
			if all, _ := h.rbac.Scope(id, role, permMailinReview); all || role == "admin" {
				ids = append(ids, id)
			}
		}
		return ids
	}
	for _, q := range []string{
		`SELECT id::text, role FROM users WHERE active AND NOT is_bot AND NOT is_system_user AND broker_mail`,
		`SELECT id::text, role FROM users WHERE active AND NOT is_bot AND NOT is_system_user AND (broker_tickets OR broker_faults)`,
		`SELECT id::text, role FROM users WHERE active AND NOT is_bot AND role = 'admin'`,
	} {
		if ids := pick(q); len(ids) > 0 {
			return ids
		}
	}
	return nil
}

// mailinNotify: ein Hinweis an die Empfänger, wenn Mails neu in die Prüfliste gekommen sind (eine Nachricht je Lauf).
func (h *Handler) mailinNotify(ctx context.Context, n int) {
	if n <= 0 || h.db == nil {
		return
	}
	ids := h.mailinRecipients(ctx)
	if len(ids) == 0 {
		return
	}
	text := fmt.Sprintf("📧 E-Mail-Eingang: %d neue Mail", n)
	if n != 1 {
		text += "s"
	}
	text += " zur Prüfung\n/mailin"
	h.systemNotify(ctx, ids, text)
}

// ── Antworten (Paket E2) ────────────────────────────────────

const mailinCommentMax = 4000 // Zeichen je Kommentar (wie record_comments.go)

// keepIf liefert s nur, wenn die Mail behalten wird (verworfene Mails behalten nichts außer dem Nachweis).
func keepIf(keep bool, s string) string {
	if keep {
		return s
	}
	return ""
}

// mailinReplyInfo: Vorgang zu einem Bezugscode. OK heißt: die Antwort darf ohne Prüfung angehängt werden; sonst nennt Why den
// Grund (mailin.ReasonReply…, leer = allgemein). RefType/RefID stehen, sobald der Vorgang gefunden ist.
type mailinReplyInfo struct {
	RefType, RefID, Kind, Why string
	OK                        bool
	Closed                    bool // Vorgang abgeschlossen oder archiviert
}

// mailinReplyTable: Kommentartabelle, Fremdschlüssel und Vorgangstabelle zu einer Art.
func mailinReplyTable(refType string) (comments, fk, table string, ok bool) {
	switch refType {
	case "ticket":
		return "ticket_comments", "ticket_id", "tickets", true
	case "fault":
		return "fault_comments", "fault_id", "faults", true
	}
	return "", "", "", false
}

// mailinVorgangClosed: Vorgang ist gelöst, geschlossen oder archiviert; exists false, wenn es ihn nicht mehr gibt.
func (h *Handler) mailinVorgangClosed(ctx context.Context, refType, refID string) (closed, exists bool, err error) {
	_, _, table, ok := mailinReplyTable(refType)
	if !ok {
		return false, false, nil
	}
	var status string
	if err = h.db.QueryRow(ctx, `SELECT status::text FROM `+table+` WHERE id = $1::uuid`, refID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, false, nil
		}
		return false, false, err
	}
	return status == "resolved" || status == "closed" || h.recordArchived(ctx, refType, refID), true, nil
}

// mailinReplyLookup sucht zum Bezugscode einer Antwort den Vorgang und prüft, ob die Antwort ohne Prüfliste angehängt werden
// darf: Der Code muss zu einer angelegten Mail desselben Postfachs gehören, der Buchstabe im Code zur Art beim Anlegen, der
// Absender muss derselbe sein, dem die Bestätigung ging (sonst könnte jeder, der einen Code sieht, Kommentare einschleusen),
// der Vorgang muss es noch geben und offen sein (oder das Postfach erlaubt Abgeschlossene) und das Postfach hängt Antworten an.
func (h *Handler) mailinReplyLookup(ctx context.Context, mb mailinMailbox, kind, code, from string) (mailinReplyInfo, error) {
	var info mailinReplyInfo
	var origFrom, origBox, origKind string
	err := h.db.QueryRow(ctx, `SELECT ref_type, ref_id::text, from_addr, mailbox_id::text, kind FROM mailin_messages
		WHERE ref_code = $1 AND status = 'created' AND ref_id IS NOT NULL`, code).Scan(&info.RefType, &info.RefID, &origFrom, &origBox, &origKind)
	// Der Buchstabe im Code nennt die Art beim Anlegen; umgewandelt sein darf der Vorgang seither.
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && origKind != kind) {
		return mailinReplyInfo{Why: mailin.ReasonReplyUnknown}, nil
	}
	if err != nil {
		return info, err
	}
	info.Kind = info.RefType
	closed, exists, err := h.mailinVorgangClosed(ctx, info.RefType, info.RefID)
	if err != nil {
		return info, err
	}
	info.Closed = closed
	switch {
	case !exists:
		return mailinReplyInfo{Why: mailin.ReasonReplyUnknown}, nil
	case origBox != mb.ID || from == "" || from != origFrom:
		info.Why = mailin.ReasonReplyForeign
	case !mb.ReplyComment:
		info.Why = mailin.ReasonReply
	case closed && !mb.ReplyClosed:
		info.Why = mailin.ReasonReplyClosed
	default:
		info.OK = true
	}
	return info, nil
}

// mailinCommentText: Text des Kommentars. Zitierter Verlauf der Antwort fällt weg; das Ende nennt die Herkunft. Hängt eine andere
// Person die Mail an (forOther), steht vorn, von wem sie kam.
func mailinCommentText(body, fromName, from string, received time.Time, forOther bool) string {
	text := mailin.StripQuoted(body)
	if text == "" {
		text = "(E-Mail ohne Text)"
	}
	who := strings.TrimSpace(fromName + " <" + from + ">")
	when := received.In(workLocation).Format("02.01.2006 15:04")
	head, foot := "", "\n\n— per E-Mail, empfangen "+when
	if forOther {
		head, foot = "E-Mail von "+who+", empfangen "+when+":\n\n", ""
	}
	return head + truncRunes(text, mailinCommentMax-len([]rune(head))-len([]rune(foot))) + foot
}

// mailinCommentTx schreibt den Kommentar in der Transaktion und vermerkt Verweis und Verlauf. author ist die Person, als die
// der Kommentar erscheint; decidedBy ist die Person, die in der Prüfliste entschieden hat (leer bei automatischem Anhängen).
func (h *Handler) mailinCommentTx(ctx context.Context, tx pgx.Tx, msgID, refType, refID, author, decidedBy, text string) error {
	comments, fk, _, ok := mailinReplyTable(refType)
	if !ok || author == "" {
		return errors.New("mailin: kein Ziel für den Kommentar")
	}
	if _, err := tx.Exec(ctx, `INSERT INTO `+comments+` (`+fk+`, user_id, text, origin) VALUES ($1::uuid, $2::uuid, $3, 'mail')`,
		refID, author, text); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE mailin_messages SET status = 'created', reason = $2, kind = $3, ref_type = $3, ref_id = $4::uuid,
			decided_by = NULLIF($5, '')::uuid, decided_at = CASE WHEN $5 = '' THEN NULL ELSE now() END WHERE id = $1::uuid`,
		msgID, mailin.ReasonComment, refType, refID, decidedBy); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO record_history (ref_type, ref_id, action, field_name, new_value, created_by, message)
		VALUES ($1, $2::uuid, 'mail', 'mailin', 'comment', $3::uuid, 'Antwort per E-Mail als Kommentar angehängt')`, refType, refID, author)
	return err
}

// mailinNotifyReply sagt allen Zuständigen, dass eine Antwort per E-Mail am Vorgang eingegangen ist (nicht dem Verfasser selbst).
func (h *Handler) mailinNotifyReply(ctx context.Context, refType, refID, author string) {
	_, _, table, ok := mailinReplyTable(refType)
	if !ok || h.db == nil {
		return
	}
	people, err := assignees.List(ctx, h.db, refType, refID)
	people = slices.DeleteFunc(people, func(p string) bool { return p == author })
	if err != nil || len(people) == 0 {
		return
	}
	var title string
	if err := h.db.QueryRow(ctx, `SELECT title FROM `+table+` WHERE id = $1::uuid`, refID).Scan(&title); err != nil {
		return
	}
	link := "/tickets/" + refID
	if refType == "fault" {
		link = "/faults/" + refID
	}
	h.systemNotify(ctx, people, "📧 Antwort per E-Mail: "+truncRunes(title, 100)+"\n"+link)
}

func mailinSplit(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\n' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func truncRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
