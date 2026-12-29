package web

// Seiten der Protokollierung: Liste (Auswählen), Erstellen, Ansicht, PDF und
// Mehrfachaktionen, dazu der feste Reiter „Protokollierung“ im Menüband.

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pdfcpu/pdfcpu/pkg/api"

	"pdh/internal/modules/protocol"
)

// ── Menüband ─────────────────────────────────────────────────

// protoFrame: Stand der Protokoll-Seite für das Menüband (nil = andere Seite).
type protoFrame struct {
	View                               string // list, detail, new, automatik, zeitplan, trigger
	ID                                 string
	ReleaseWhy, SendWhy, PrintWhy      string // "" = darf
	CanRegenerate, CanDelete, CanRenew bool
}

const (
	whySelect = "Erst in der Liste Protokolle auswählen."
	whyAdmin  = "Nur mit dem Recht „Protokollierung verwalten“."
	whyCreate = "Dir fehlt das Recht, Protokolle zu erstellen."
)

// protocolTab: fester Reiter in jedem Bereich (Entwurf „Menüband“).
func protocolTab(b *BaseData) ribbonTab {
	l := func(s string) string { return tr(b.Lang, s) }
	can := func(p string) bool { return b.navCan != nil && b.navCan(p) }
	area := ""
	if b.Rail.Current != "" {
		area = "?bereich=" + url.QueryEscape(b.Rail.Current)
	}
	view := ""
	if b.Proto != nil {
		view = b.Proto.View
	}
	grey := func(it ribbonItem, why string) ribbonItem {
		it.Href, it.Post, it.Action, it.Why = "", "", "", l(why)
		return it
	}

	create := ribbonItem{Key: "proto-new", Label: l("Erstellen"), Icon: "ti-file-plus", Href: "/protocols/new" + area, Primary: true, On: view == "new"}
	if !can(permFormsCreate) {
		create = grey(create, whyCreate)
	}
	list := ribbonItem{Key: "proto-list", Label: l("Auswählen"), Icon: "ti-list-details", Href: "/protocols" + area, On: view == "list"}

	print := ribbonItem{Key: "proto-print", Label: l("Drucken"), Icon: "ti-printer"}
	release := ribbonItem{Key: "proto-release", Label: l("Freigeben"), Icon: "ti-check"}
	send := ribbonItem{Key: "proto-send", Label: l("Senden"), Icon: "ti-send"}
	switch view {
	case "list": // pdh-protocol.js schaltet die Tasten nach der Auswahl
		for _, x := range []struct {
			it  *ribbonItem
			arg string
		}{{&print, "print"}, {&release, "release"}, {&send, "send"}} {
			x.it.Action, x.it.Arg, x.it.Disabled, x.it.Tip = "proto-bulk", x.arg, true, l(whySelect)
		}
	case "detail":
		base := "/protocols/" + b.Proto.ID
		print.Href, print.Blank = base+"/pdf", true
		release.Post, release.Confirm = base+"/release", l("Protokoll freigeben? Danach ist das PDF unveränderlich.")
		if b.Proto.ReleaseWhy != "" {
			release = grey(release, b.Proto.ReleaseWhy)
		}
		send.Href = base + "?send=1#senden"
		if b.Proto.SendWhy != "" {
			send = grey(send, b.Proto.SendWhy)
		}
	default:
		print, release, send = grey(print, whySelect), grey(release, whySelect), grey(send, whySelect)
	}

	rule := func(key, label, icon string) ribbonItem {
		it := ribbonItem{Key: "proto-" + key, Label: l(label), Icon: icon, Href: "/protocols/" + key + area, On: view == key}
		if !can(permFormsAdmin) {
			return grey(it, whyAdmin)
		}
		return it
	}
	output := []ribbonItem{print}
	for _, x := range officeChoices { // Word und Excel: Dateien gibt es nur mit dem Recht zum Drucken, ansehen geht ohne
		it := ribbonItem{Key: "proto-" + x.Kind, Label: x.Label, Icon: x.Icon}
		if view == "detail" && b.Proto.PrintWhy != "" {
			it = grey(it, b.Proto.PrintWhy)
		} else if view == "detail" {
			it.Href, it.Download = "/protocols/"+b.Proto.ID+"/pdf?"+officeParam+"="+x.Kind, true
		} else {
			it = grey(it, "Erst ein Protokoll öffnen.")
		}
		output = append(output, it)
	}
	groups := []ribbonGroup{
		{Label: l("Protokoll"), Items: []ribbonItem{create, list}},
		{Label: l("Ausgabe"), Items: append(output, release, send)},
	}
	if view == "detail" {
		var more []ribbonItem
		base := "/protocols/" + b.Proto.ID
		if b.Proto.CanRegenerate {
			more = append(more, ribbonItem{Key: "proto-regen", Label: l("Neu erzeugen"), Icon: "ti-refresh", Post: base + "/regenerate",
				Confirm: l("Daten neu lesen? Der bisherige Stand des Entwurfs wird ersetzt.")})
		}
		if b.Proto.CanRenew {
			more = append(more, ribbonItem{Key: "proto-version", Label: l("Neue Fassung"), Icon: "ti-versions", Post: base + "/new-version"})
		}
		if b.Proto.CanDelete {
			more = append(more, ribbonItem{Key: "proto-delete", Label: l("Entwurf löschen"), Icon: "ti-trash", Post: base + "/delete",
				Confirm: l("Diesen Entwurf wirklich löschen?")})
		}
		if len(more) > 0 {
			groups = append(groups, ribbonGroup{Label: l("Entwurf"), Items: more})
		}
	}
	groups = append(groups, ribbonGroup{Label: l("Selbsttätig"), Items: []ribbonItem{
		rule("automatik", "Automatik", "ti-bolt"), rule("zeitplan", "Zeitplan", "ti-calendar-time"), rule("trigger", "Trigger", "ti-arrows-split")}})
	href := "/protocols" + area
	return ribbonTab{Key: "protokollierung", Label: l("Protokollierung"), Href: href, Band: true,
		Page: b.Page == "protocols", Selected: b.Page == "protocols", Groups: groups}
}

// ── Liste ────────────────────────────────────────────────────

type protoRow struct {
	ID, Number, KindLabel, Title, StateLabel, StateClass, Note, Created, Period, Creator string
	CanRelease, CanSend                                                                  bool
}

type protoOption struct {
	ID, Name string
	Selected bool
}

type protoListData struct {
	BaseData
	Rows                  []protoRow
	Kind, State, From, To string
	Infras, Persons       []protoOption
	Users                 []protoOption // Empfänger beim Senden mehrerer
	Msg, Err              string
	More                  bool
	CanCreate, CanAdmin   bool
}

const (
	protoScanLimit = 600
	protoShowLimit = 200
)

func protoStateLabel(p *protocol.Protocol) (string, string) {
	switch {
	case p.State == protocol.StateSent:
		return "Versendet", "b-green"
	case p.State == protocol.StateReleased:
		return "Freigegeben", "b-blue"
	}
	return "Entwurf", "b-gray"
}

// protoNotes: Vermerke an Eintrag und Liste.
func protoNotes(lang string, p *protocol.Protocol) string {
	var notes []string
	if p.NewerVersion > 0 {
		notes = append(notes, tr(lang, "ersetzt durch Fassung")+" "+strconv.Itoa(p.NewerVersion))
	}
	if p.SelfReleased {
		notes = append(notes, tr(lang, "selbst freigegeben"))
	}
	if p.Partial {
		notes = append(notes, tr(lang, "Auszug"))
	}
	switch p.SendState {
	case "error":
		notes = append(notes, tr(lang, "Versand gescheitert"))
	case "sending", "unclear":
		notes = append(notes, tr(lang, "Versand unklar"))
	}
	return strings.Join(notes, " · ")
}

func protoPeriod(p *protocol.Protocol) string {
	if p.PeriodFrom == nil {
		return ""
	}
	s := p.PeriodFrom.Format("02.01.2006")
	if p.PeriodTo != nil && !p.PeriodTo.Equal(*p.PeriodFrom) {
		s += " – " + p.PeriodTo.Format("02.01.2006")
	}
	return s
}

func protoNumber(p *protocol.Protocol) string {
	if p.Version > 1 {
		return p.Number + " / " + strconv.Itoa(p.Version)
	}
	return p.Number
}

func dayParam(v string) *time.Time {
	t, err := time.Parse("2006-01-02", v)
	if err != nil {
		return nil
	}
	return &t
}

func (h *Handler) ProtocolList(w http.ResponseWriter, r *http.Request) {
	h.protocolList(w, r, "", "")
}

func (h *Handler) protocolList(w http.ResponseWriter, r *http.Request, msg, errMsg string) {
	q := r.URL.Query()
	ctx := r.Context()
	d := protoListData{BaseData: h.protoBase(r, &protoFrame{View: "list"}), Msg: msg, Err: errMsg,
		Kind: q.Get("art"), State: q.Get("stand"), CanCreate: h.hasPerm(r, permFormsCreate), CanAdmin: h.hasPerm(r, permFormsAdmin)}
	if d.Msg == "" {
		d.Msg = protoOKText(d.Lang, q.Get("ok"))
	}
	f := protocol.Filter{Limit: protoScanLimit}
	if protocol.Kind(d.Kind).Valid() {
		f.Kind = d.Kind
	}
	if d.State == protocol.StateDraft || d.State == protocol.StateReleased || d.State == protocol.StateSent {
		f.State = d.State
	}
	if f.From = dayParam(q.Get("von")); f.From != nil {
		d.From = q.Get("von")
	}
	if f.To = dayParam(q.Get("bis")); f.To != nil {
		d.To = q.Get("bis")
	}
	if v := q.Get("anlage"); isUUIDString(v) {
		f.InfraID = v
	}
	if v := q.Get("person"); isUUIDString(v) {
		f.PersonID = v
	}
	list, err := h.protoStore().List(ctx, f)
	if err != nil {
		d.Err = h.errText(r, err)
	}
	r = h.withReportCache(r)
	h.reportPrewarm(r, list)
	for _, p := range list {
		if len(d.Rows) == protoShowLimit {
			d.More = true
			break
		}
		if !h.protoCanView(r, p) {
			continue
		}
		label, class := protoStateLabel(p)
		d.Rows = append(d.Rows, protoRow{ID: p.ID, Number: protoNumber(p), KindLabel: tr(d.Lang, p.Kind.Label()), Title: p.Title,
			StateLabel: tr(d.Lang, label), StateClass: class, Note: protoNotes(d.Lang, p), Period: protoPeriod(p),
			Created: p.CreatedAt.In(time.Local).Format("02.01.2006 15:04"), Creator: p.CreatedByName,
			CanRelease: p.State == protocol.StateDraft && h.protoReleaseDenied(r, p) == "",
			CanSend:    p.State != protocol.StateDraft && h.protoSendDenied(r, p) == ""})
	}
	d.More = d.More || len(list) == protoScanLimit
	paths := infraPathByID(h.infraTreeFor(r))
	for id, path := range paths {
		d.Infras = append(d.Infras, protoOption{ID: id, Name: path, Selected: id == f.InfraID})
	}
	slices.SortFunc(d.Infras, func(a, b protoOption) int { return strings.Compare(a.Name, b.Name) })
	d.Persons = h.protoUsers(ctx, []string{f.PersonID})
	d.Users = h.protoUsers(ctx, nil)
	h.render(w, "protocols", d)
}

func (h *Handler) protoBase(r *http.Request, f *protoFrame) BaseData {
	b := h.baseData(r, "protocols", "Protokolle", "Protokolle")
	b.Proto = f
	b.Ribbon = ribbonFor(&b)
	return b
}

func (h *Handler) protoUsers(ctx context.Context, selected []string) []protoOption {
	if h.users == nil {
		return nil
	}
	var out []protoOption
	for _, u := range h.userOptions(ctx) {
		out = append(out, protoOption{ID: u.ID, Name: u.Name, Selected: slices.Contains(selected, u.ID)})
	}
	return out
}

func protoOKText(lang, code string) string {
	text := map[string]string{
		"created": "Entwurf angelegt.", "released": "Protokoll freigegeben.", "sent": "Protokoll verschickt.",
		"regenerated": "Entwurf neu erzeugt.", "deleted": "Entwurf gelöscht.", "version": "Neue Fassung als Entwurf angelegt.",
		"saved": "Gespeichert.",
	}[code]
	if text == "" {
		return ""
	}
	return tr(lang, text)
}

// protoMessage: Meldung für die Anwender – nie der Wortlaut der Datenbank.
func (h *Handler) protoMessage(r *http.Request, err error) string {
	var refusal protoRefusal
	if errors.As(err, &refusal) {
		return tr(h.requestLang(r), string(refusal))
	}
	componentLog("protokolle").Error().Err(err).Str("pfad", r.URL.Path).Msg("aktion gescheitert")
	return h.errText(r, err)
}

// ── Ansicht ──────────────────────────────────────────────────

type protoSendRow struct {
	When, By, To, State, Error string
}

type protoDetailData struct {
	BaseData
	ID, Number, KindLabel, Title, StateLabel, StateClass, Note string
	Created, Period, Creator, Released, TaskID                 string
	NewerID, Msg, Err                                          string
	ReleaseWhy, SendWhy                                        string
	CanRelease, CanSend, CanRegenerate, CanDelete, CanRenew    bool
	OpenSend                                                   bool
	Users                                                      []protoOption
	Addresses                                                  string
	Sends                                                      []protoSendRow
	// Projektprotokoll: Teilnehmende und Beschlüsse
	ProjectID, Participants, Decisions string
	IsProject, CanTexts                bool
}

func (h *Handler) ProtocolDetail(w http.ResponseWriter, r *http.Request) {
	h.protocolDetail(w, r, chi.URLParam(r, "id"), "")
}

func (h *Handler) protocolDetail(w http.ResponseWriter, r *http.Request, id, errMsg string) {
	ctx := r.Context()
	p, err := h.protoLoad(r, id)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		h.protocolList(w, r, "", h.protoMessage(r, err))
		return
	}
	releaseWhy, sendWhy := h.protoReleaseDenied(r, p), h.protoSendDenied(r, p)
	frame := &protoFrame{View: "detail", ID: p.ID, ReleaseWhy: releaseWhy, SendWhy: sendWhy,
		CanRegenerate: p.State == protocol.StateDraft && h.protoCanCreate(r, p), CanDelete: h.protoCanDelete(r, p),
		CanRenew: p.State != protocol.StateDraft && p.NewerVersion == 0 && h.protoCanCreate(r, p)}
	if !h.protoMayPrint(r, p) {
		frame.PrintWhy = string(errProtoNoPrint)
	}
	label, class := protoStateLabel(p)
	d := protoDetailData{BaseData: h.protoBase(r, frame), ID: p.ID, Number: protoNumber(p), Title: p.Title, StateClass: class,
		Period: protoPeriod(p), Creator: p.CreatedByName, Created: p.CreatedAt.In(time.Local).Format("02.01.2006 15:04"),
		Err: errMsg, TaskID: p.TaskID,
		CanRelease: releaseWhy == "", CanSend: sendWhy == "", CanRegenerate: frame.CanRegenerate, CanDelete: frame.CanDelete, CanRenew: frame.CanRenew}
	d.KindLabel, d.StateLabel, d.Note = tr(d.Lang, p.Kind.Label()), tr(d.Lang, label), protoNotes(d.Lang, p)
	if releaseWhy != "" {
		d.ReleaseWhy = tr(d.Lang, releaseWhy)
	}
	if sendWhy != "" {
		d.SendWhy = tr(d.Lang, sendWhy)
	}
	if p.ReleasedAt != nil {
		d.Released = p.ReleasedName + " · " + p.ReleasedAt.In(time.Local).Format("02.01.2006 15:04")
	}
	d.Msg = protoOKText(d.Lang, r.URL.Query().Get("ok"))
	if p.Kind == protocol.KindProject {
		d.IsProject, d.ProjectID = true, p.SubjectID
		d.Participants, d.Decisions = p.Data.Fields["participants"], p.Data.Fields["decisions"]
		d.CanTexts = p.State == protocol.StateDraft && frame.CanRegenerate
		if errMsg != "" && r.Method == http.MethodPost && d.CanTexts { // Eingabe bleibt stehen
			if r.PostForm.Has("participants") {
				d.Participants, d.Decisions = r.PostFormValue("participants"), r.PostFormValue("decisions")
			}
		}
	}
	if p.NewerVersion > 0 {
		if list, err := h.protoStore().List(ctx, protocol.Filter{Number: p.Number}); err == nil {
			for _, o := range list {
				if o.Version == p.NewerVersion && h.protoCanView(r, o) {
					d.NewerID = o.ID
				}
			}
		}
	}
	sends, err := h.protoStore().Sends(ctx, p.ID)
	if err != nil {
		d.Err = h.errText(r, err)
	}
	for _, s := range sends {
		state := "Verschickt"
		switch {
		case s.State == "error":
			state = "Fehlgeschlagen"
		case s.State == "sending", s.State == "unclear":
			state = "Versand unklar"
		}
		d.Sends = append(d.Sends, protoSendRow{When: s.CreatedAt.In(time.Local).Format("02.01.2006 15:04"), By: s.SentByName,
			To: strings.Join(s.Recipients, ", "), State: tr(d.Lang, state), Error: s.Error})
	}
	if d.CanSend {
		d.OpenSend = r.URL.Query().Get("send") == "1" || r.Method == http.MethodPost
		users, addresses := h.protoDefaults(ctx, p.Kind)
		d.Users, d.Addresses = h.protoUsers(ctx, users), strings.Join(addresses, ", ")
	}
	h.render(w, "protocol_detail", d)
}

// protoMayPrint: Drucken braucht „Formulare drucken“ (Abteilung des Protokolls) – die verantwortliche Person darf ihr Protokoll immer sehen.
func (h *Handler) protoMayPrint(r *http.Request, p *protocol.Protocol) bool {
	return h.protoHasPerm(r, p, permFormsPrint) || h.protoResponsible(r.Context(), p, getUser(r).ID) ||
		p.Kind == protocol.KindTime && protoOwnOnly(p, getUser(r).ID)
}

// ProtocolPDF: Vorschau und Druck.
func (h *Handler) ProtocolPDF(w http.ResponseWriter, r *http.Request) {
	p, err := h.protoLoad(r, chi.URLParam(r, "id"))
	if err != nil {
		http.Error(w, h.protoMessage(r, err), http.StatusNotFound)
		return
	}
	mayPrint, run := h.protoMayPrint(r, p), printRunOf(r)
	if run != nil && !mayPrint {
		if run.confirmed || run.office { // Drucken, Speichern und Word/Excel brauchen das Recht, Ansehen nicht
			http.Error(w, h.protoMessage(r, errProtoNoPrint), http.StatusForbidden)
			return
		}
		run.viewOnly, run.note = true, "Zum Drucken und Speichern fehlt dir das Recht „Formulare drucken“."
	}
	if kind, ok := h.officeKind(w, r); !ok {
		return
	} else if kind != "" {
		h.protoOffice(w, r, p, kind)
		return
	}
	name, data, err := h.protoPDF(r.Context(), p)
	if err != nil {
		http.Error(w, h.protoMessage(r, err), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

// ── Aktionen ─────────────────────────────────────────────────

func (h *Handler) protocolAction(w http.ResponseWriter, r *http.Request, ok string, run func(id string) (string, error)) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	id := chi.URLParam(r, "id")
	next, err := run(id)
	if err != nil {
		h.protocolDetail(w, r, id, h.protoMessage(r, err))
		return
	}
	if ok == "deleted" {
		http.Redirect(w, r, "/protocols?ok=deleted", http.StatusSeeOther)
		return
	}
	if next == "" {
		next = id
	}
	http.Redirect(w, r, "/protocols/"+url.PathEscape(next)+"?ok="+ok, http.StatusSeeOther)
}

func (h *Handler) ProtocolRelease(w http.ResponseWriter, r *http.Request) {
	h.protocolAction(w, r, "released", func(id string) (string, error) { return "", h.releaseProtocol(r, id) })
}

func (h *Handler) ProtocolSend(w http.ResponseWriter, r *http.Request) {
	h.protocolAction(w, r, "sent", func(id string) (string, error) {
		return "", h.sendProtocolBy(r, id, r.PostForm["user"], []string{r.PostFormValue("addresses")})
	})
}

func (h *Handler) ProtocolRegenerate(w http.ResponseWriter, r *http.Request) {
	h.protocolAction(w, r, "regenerated", func(id string) (string, error) { return "", h.regenerateProtocol(r, id) })
}

func (h *Handler) ProtocolNewVersion(w http.ResponseWriter, r *http.Request) {
	h.protocolAction(w, r, "version", func(id string) (string, error) { return h.newProtocolVersion(r, id) })
}

func (h *Handler) ProtocolDelete(w http.ResponseWriter, r *http.Request) {
	h.protocolAction(w, r, "deleted", func(id string) (string, error) { return "", h.deleteProtocol(r, id) })
}

const protoBulkMax = 50

// ProtocolBulk: mehrere ausgewählte Protokolle drucken (ZIP), freigeben oder senden.
func (h *Handler) ProtocolBulk(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	var ids []string
	for _, id := range r.PostForm["id"] {
		id = strings.ToLower(id) // dieselbe Kennung zählt auch anders geschrieben nur einmal
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	action := r.PostFormValue("action")
	lang := h.requestLang(r)
	switch {
	case len(ids) == 0:
		h.protocolList(w, r, "", tr(lang, "Bitte zuerst Protokolle auswählen."))
		return
	case len(ids) > protoBulkMax:
		h.protocolList(w, r, "", tr(lang, "Höchstens 50 Protokolle auf einmal."))
		return
	}
	var done int
	var problems []string
	fail := func(id string, err error) {
		label := tr(lang, "Protokoll")
		if isUUIDString(id) {
			if p, e := h.protoLoad(r, id); e == nil {
				label = protoNumber(p)
			}
		}
		problems = append(problems, label+": "+h.protoMessage(r, err))
	}
	switch action {
	case "print": // hier nur prüfen, gedruckt wird aus der Vorschau
		for _, id := range ids {
			if p, err := h.protoLoad(r, id); err != nil {
				fail(id, err)
			} else if !h.protoMayPrint(r, p) {
				fail(id, errProtoNoPrint)
			}
		}
		if len(problems) == 0 {
			http.Redirect(w, r, "/protocols/druck?"+url.Values{"id": ids}.Encode(), http.StatusSeeOther)
			return
		}
	case "release", "send":
		for _, id := range ids {
			var err error
			if action == "release" {
				err = h.releaseProtocol(r, id)
			} else {
				err = h.sendProtocolBy(r, id, r.PostForm["user"], []string{r.PostFormValue("addresses")})
			}
			if err != nil {
				fail(id, err)
				continue
			}
			done++
		}
	default:
		h.protocolList(w, r, "", tr(lang, "Unbekannte Aktion."))
		return
	}
	msg := ""
	if done > 0 {
		text := map[string]string{"release": "Protokolle freigegeben", "send": "Protokolle verschickt"}[action]
		msg = tr(lang, text) + ": " + strconv.Itoa(done)
	}
	h.protocolList(w, r, msg, strings.Join(problems, " · "))
}

const errProtoNoPrint = protoRefusal("Dir fehlt das Recht „Formulare drucken“.")

const protoBulkWait = 20 * time.Second

var (
	protoBulkSlots = make(chan struct{}, 2) // so viele Zusammenstellungen gleichzeitig
	protoBulkBytes = 80 << 20               // so viel je Zusammenstellung
)

// ProtocolBulkPrint: GET /protocols/druck?id=… – die ausgewählten Protokolle in einer Vorschau (printRoute);
// einzeln=1 liefert sie als einzelne Dateien in einer ZIP-Datei.
func (h *Handler) ProtocolBulkPrint(w http.ResponseWriter, r *http.Request) {
	lang := h.requestLang(r)
	var ids []string
	for _, id := range r.URL.Query()["id"] {
		if id = strings.ToLower(id); !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > protoBulkMax {
		http.Error(w, tr(lang, "Bitte 1 bis 50 Protokolle auswählen."), http.StatusBadRequest)
		return
	}
	// Zusammenstellen hält alle Dateien zugleich im Speicher: wenige gleichzeitig, mit Obergrenze je Auftrag
	wait, cancel := context.WithTimeout(r.Context(), protoBulkWait)
	defer cancel()
	select {
	case protoBulkSlots <- struct{}{}:
		defer func() { <-protoBulkSlots }()
	case <-wait.Done():
		http.Error(w, tr(lang, "Gerade werden viele Ausdrucke zusammengestellt. Bitte gleich noch einmal versuchen."), http.StatusTooManyRequests)
		return
	}
	var names []string
	var files [][]byte
	size := 0
	for _, id := range ids {
		p, err := h.protoLoad(r, id)
		if err == nil && !h.protoMayPrint(r, p) {
			err = errProtoNoPrint
		}
		var name string
		var data []byte
		if err == nil {
			name, data, err = h.protoPDF(r.Context(), p)
		}
		if err != nil {
			http.Error(w, h.protoMessage(r, err), http.StatusNotFound)
			return
		}
		if size += len(data); size > protoBulkBytes {
			http.Error(w, tr(lang, "Die Auswahl ist zu groß für einen Ausdruck. Bitte weniger Protokolle auswählen."), http.StatusRequestEntityTooLarge)
			return
		}
		names, files = append(names, name), append(files, data)
	}
	kind, disposition, name, data := "application/pdf", "inline", names[0], files[0]
	var err error
	switch {
	case r.URL.Query().Get("einzeln") == "1":
		kind, disposition, name = "application/zip", "attachment", tr(lang, "Protokolle")+".zip"
		data, err = zipBundle(names, files)
	case len(files) > 1:
		name = tr(lang, "Protokolle") + ".pdf"
		data, err = mergePDFs(r.Context(), files)
		if run := printRunOf(r); run != nil {
			run.extra = &printLink{URL: "/protocols/druck?" + url.Values{"id": ids, "einzeln": {"1"}}.Encode(), Label: "Einzeln speichern (ZIP)"}
		}
	}
	if err != nil {
		componentLog("protokolle").Error().Err(err).Msg("auswahl zusammenstellen")
		http.Error(w, tr(lang, "Das PDF konnte gerade nicht erzeugt werden."), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = w.Write(data)
}

func zipBundle(names []string, files [][]byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, n := range names {
		f, err := zw.Create(n)
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(files[i]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mergePDFs hängt die Dateien hintereinander (ohne Einstellungsordner auf dem Server, wie stampPDF).
func mergePDFs(ctx context.Context, files [][]byte) (out []byte, err error) {
	defer func() {
		if p := recover(); p != nil { // beschädigte Dateien
			out, err = nil, fmt.Errorf("pdf nicht lesbar: %v", p)
		}
	}()
	conf, err := api.LoadConfiguration(api.ConfigurationOptions{Mode: api.ConfigurationModeStateless})
	if err != nil {
		return nil, err
	}
	in := make([]io.ReadSeeker, len(files))
	for i, f := range files {
		in[i] = bytes.NewReader(f)
	}
	var buf bytes.Buffer
	if err := api.MergeRaw(ctx, in, &buf, false, conf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ── Erstellen ────────────────────────────────────────────────

type protoTaskRow struct {
	ID, Title, Infra, Completed, ProtocolID, Number string
}

type protoNewData struct {
	BaseData
	Kind                         string
	Tasks                        []protoTaskRow
	Search                       string
	Persons, Groups, Departments []protoOption
	Subject, From, To, Err       string
	// Wochenbericht und Vorgangsplanung
	Scope, Range, Week string
	Infras             []protoOption
	Types              []protoOption
	CanCreate          bool
	// Projektprotokoll
	Projects                []protoOption
	Participants, Decisions string
}

func (h *Handler) ProtocolNew(w http.ResponseWriter, r *http.Request) {
	h.protocolNew(w, r, "")
}

func (h *Handler) protocolNew(w http.ResponseWriter, r *http.Request, errMsg string) {
	ctx := r.Context()
	d := protoNewData{BaseData: h.protoBase(r, &protoFrame{View: "new"}), Err: errMsg, CanCreate: h.hasPerm(r, permFormsCreate)}
	d.Kind = r.FormValue("art")
	if !protocol.Kind(d.Kind).Valid() {
		d.Kind = string(protocol.KindMaintenance)
	}
	// Berichte und Projektprotokolle legt nur der neue Rahmen an; klassisch bleibt die Seite wie bisher
	if (protocol.Kind(d.Kind).Report() || d.Kind == string(protocol.KindProject)) && !d.NewFrame {
		d.Kind = string(protocol.KindMaintenance)
	}
	if !d.CanCreate {
		w.WriteHeader(http.StatusForbidden)
		d.Err = tr(d.Lang, whyCreate)
		h.render(w, "protocol_new", d)
		return
	}
	switch protocol.Kind(d.Kind) {
	case protocol.KindMaintenance:
		d.Search = strings.TrimSpace(r.URL.Query().Get("q"))
		tasks, err := h.protoCompletedTasks(r, d.Search)
		if err != nil {
			d.Err = h.errText(r, err)
		}
		d.Tasks = tasks
	case protocol.KindTime:
		today := listToday()
		d.From, d.To = today.AddDate(0, 0, -7).Format("2006-01-02"), today.Format("2006-01-02")
		if v := r.FormValue("von"); dayParam(v) != nil {
			d.From = v
		}
		if v := r.FormValue("bis"); dayParam(v) != nil {
			d.To = v
		}
		d.Subject = r.FormValue("subject")
		if _, ok := timeSubjects[d.Subject]; !ok {
			d.Subject = "person"
		}
		me := getUser(r).ID
		if v := r.FormValue("person"); v != "" {
			me = v
		}
		d.Persons = h.protoUsers(ctx, []string{me})
		d.Groups = h.protoNamed(ctx, `SELECT id::text, name FROM user_groups WHERE active ORDER BY name`, r.FormValue("group"))
		d.Departments = h.protoNamed(ctx, `SELECT id::text, name FROM departments ORDER BY name`, r.FormValue("department"))
	case protocol.KindWeek, protocol.KindPlanning:
		kind := protocol.Kind(d.Kind)
		today := listToday()
		d.Week = today.AddDate(0, 0, -7).Format("2006-01-02")
		if v := r.FormValue("woche"); dayParam(v) != nil {
			d.Week = v
		}
		d.Range, d.Scope = r.FormValue("range"), r.FormValue("scope")
		if d.Range == "" {
			d.Range = protocol.PeriodNextWeek
		}
		if d.Scope == "" {
			d.Scope = scopeDepartment
		}
		nextFrom, nextTo := protocol.Period(protocol.PeriodNextWeek, today)
		d.From, d.To = nextFrom.Format("2006-01-02"), nextTo.Format("2006-01-02")
		d.Departments = h.protoNamed(ctx, `SELECT id::text, name FROM departments ORDER BY name`, r.FormValue("department"))
		for id, path := range infraPathByID(h.infraTreeFor(r)) {
			d.Infras = append(d.Infras, protoOption{ID: id, Name: path, Selected: id == r.FormValue("infra")})
		}
		slices.SortFunc(d.Infras, func(a, b protoOption) int { return strings.Compare(a.Name, b.Name) })
		var chosen []string
		if r.Method == http.MethodPost {
			chosen = r.PostForm["type"]
		}
		d.Types = typeOptions(d.Lang, reportTypesOf(kind), chosen)
	case protocol.KindProject:
		d.Projects = h.protoProjects(r, r.FormValue("project"))
		var chosen []string
		if r.Method == http.MethodPost {
			chosen = r.PostForm["type"]
			d.From, d.To = r.PostFormValue("von"), r.PostFormValue("bis")
			d.Participants, d.Decisions = r.PostFormValue("participants"), r.PostFormValue("decisions")
		}
		d.Types = typeOptions(d.Lang, projectSections, chosen)
	}
	h.render(w, "protocol_new", d)
}

func (h *Handler) protoNamed(ctx context.Context, sql, selected string) []protoOption {
	rows, err := h.db.Query(ctx, sql)
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("auswahl nicht ladbar")
		return nil
	}
	defer rows.Close()
	var out []protoOption
	for rows.Next() {
		var o protoOption
		if rows.Scan(&o.ID, &o.Name) == nil {
			o.Selected = o.ID == selected
			out = append(out, o)
		}
	}
	return out
}

// protoCompletedTasks: abgeschlossene Wartungsaufträge, zu denen die Person ein
// Protokoll erstellen darf; die neuesten zuerst.
func (h *Handler) protoCompletedTasks(r *http.Request, search string) ([]protoTaskRow, error) {
	ctx := r.Context()
	rows, err := h.db.Query(ctx, `SELECT mt.id::text, mt.title, COALESCE(mt.infrastructure_id::text, ''), mt.completed_at,
			COALESCE(p.id::text, ''), COALESCE(p.number, '')
		FROM maintenance_tasks mt
		LEFT JOIN LATERAL (SELECT id, number FROM protocols WHERE task_id = mt.id ORDER BY created_at DESC LIMIT 1) p ON true
		WHERE mt.status::text = 'done' AND mt.completed_at IS NOT NULL AND ($1 = '' OR mt.title ILIKE '%' || $1 || '%')
		ORDER BY mt.completed_at DESC LIMIT 300`, search)
	if err != nil {
		return nil, err
	}
	type task struct {
		protoTaskRow
		infra string
		at    time.Time
	}
	var all []task
	for rows.Next() {
		var t task
		if err := rows.Scan(&t.ID, &t.Title, &t.infra, &t.at, &t.ProtocolID, &t.Number); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	paths := infraPathByID(h.infraTreeFor(r))
	scope := h.requestScope(r)
	var out []protoTaskRow
	for _, t := range all {
		if len(out) == 50 {
			break
		}
		if !h.canViewRec(r, "maintenance_task", t.ID) || !h.recordInScope(ctx, scope, "maintenance_task", t.ID) ||
			!h.hasPermRec(r, permFormsCreate, "maintenance_task", t.ID) {
			continue
		}
		t.Infra, t.Completed = paths[t.infra], t.at.In(time.Local).Format("02.01.2006 15:04")
		out = append(out, t.protoTaskRow)
	}
	return out, nil
}

// ProtocolCreate: Entwurf anlegen.
func (h *Handler) ProtocolCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Ungültige Eingabe", http.StatusBadRequest)
		return
	}
	var id string
	var err error
	switch protocol.Kind(r.PostFormValue("art")) {
	case protocol.KindMaintenance:
		id, err = h.createMaintProtocolBy(r, r.PostFormValue("task_id"))
	case protocol.KindTime:
		sel := timeSel{Subject: r.PostFormValue("subject")}
		sel.ID = r.PostFormValue(map[string]string{"person": "person", "group": "group", "department": "department"}[sel.Subject])
		loc := listToday().Location()
		sel.From, _ = time.ParseInLocation("2006-01-02", r.PostFormValue("von"), loc)
		sel.To, _ = time.ParseInLocation("2006-01-02", r.PostFormValue("bis"), loc)
		id, err = h.createTimeProtocolBy(r, sel)
	case protocol.KindWeek, protocol.KindPlanning:
		id, err = h.createReportProtocolBy(r, reportSelForm(r))
	case protocol.KindProject:
		id, err = h.createProjectProtocolBy(r, projectSelForm(r))
	default:
		err = protoRefusal("Bitte die Protokollart wählen.")
	}
	if err != nil {
		h.protocolNew(w, r, h.protoMessage(r, err))
		return
	}
	http.Redirect(w, r, "/protocols/"+url.PathEscape(id)+"?ok=created", http.StatusSeeOther)
}

// protoProjects: die Projekte, die die Person sehen darf.
func (h *Handler) protoProjects(r *http.Request, selected string) []protoOption {
	if h.projects == nil {
		return nil
	}
	set, err := h.projectsShown(r, "")
	if err != nil {
		componentLog("protokolle").Warn().Err(err).Msg("projekte nicht ladbar")
		return nil
	}
	var out []protoOption
	for _, p := range set.shown {
		out = append(out, protoOption{ID: p.ID, Name: p.Name, Selected: p.ID == selected})
	}
	slices.SortFunc(out, func(a, b protoOption) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// projectSelForm: Auswahl eines Projektprotokolls aus dem Formular „Erstellen“.
func projectSelForm(r *http.Request) projectSel {
	loc := listToday().Location()
	day := func(name string) time.Time {
		t, _ := time.ParseInLocation("2006-01-02", r.PostFormValue(name), loc)
		return t
	}
	return projectSel{ID: r.PostFormValue("project"), From: day("von"), To: day("bis"), Types: r.PostForm["type"],
		Participants: r.PostFormValue("participants"), Decisions: r.PostFormValue("decisions")}
}

// reportSelForm: Auswahl aus dem Formular „Erstellen“. Wochenbericht: die Woche
// (Montag bis Sonntag) um den gewählten Tag.
func reportSelForm(r *http.Request) reportSel {
	v := r.PostFormValue
	sel := reportSel{Kind: protocol.Kind(v("art")), Scope: v("scope"), Types: r.PostForm["type"]}
	sel.ID = v(map[string]string{scopeDepartment: "department", scopeInfra: "infra"}[sel.Scope])
	loc := listToday().Location()
	day := func(name string) time.Time {
		t, _ := time.ParseInLocation("2006-01-02", v(name), loc)
		return t
	}
	if sel.Kind == protocol.KindWeek {
		if d := day("woche"); !d.IsZero() {
			sel.From = d.AddDate(0, 0, -((int(d.Weekday()) + 6) % 7))
			sel.To = sel.From.AddDate(0, 0, 6)
		}
		return sel
	}
	switch v("range") {
	case protocol.PeriodNextWeek, protocol.PeriodNext2Weeks, protocol.PeriodNextMonth:
		sel.From, sel.To = protocol.Period(v("range"), listToday())
	default:
		sel.From, sel.To = day("von"), day("bis")
	}
	return sel
}
