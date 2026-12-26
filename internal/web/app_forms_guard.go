package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// ── Rechte je Vorlage ───────────────────────────────────────────────────────

// appFormDocAllowed: darf die Person diese Vorlage in der App verwenden? „Formulare in der App ausfüllen“ und das
// Ansichtsrecht müssen für dieselbe Abteilung gelten.
func (h *Handler) appFormDocAllowed(r *http.Request, d *document.Document) bool {
	if !h.formsHas(r, permFormsView, d) {
		return false
	}
	if d.Scope == document.ScopePersonal { // gehört der Person, ohne Abteilung
		return true
	}
	if d.DepartmentID != "" {
		return h.hasPermIn(r, permAppForms, []string{d.DepartmentID})
	}
	return h.appFormsSomewhere(r)
}

// appFormsSomewhere (Firmenvorlagen): gibt es eine Abteilung, in der beide Rechte gelten? Die Abteilung des
// einzelnen Formulars steht erst mit seinem Bezug fest und wird beim Schreiben geprüft.
func (h *Handler) appFormsSomewhere(r *http.Request) bool {
	u := getUser(r)
	if h.rbac == nil || u == nil {
		return false
	}
	if h.formsAll(r, permFormsView) {
		return true // das App-Recht irgendwo prüft schon appFormsGate
	}
	role := string(u.Role)
	all, roots := h.rbac.Scope(u.ID, role, permAppForms)
	if all {
		return true // ebenso das Ansichtsrecht
	}
	view := func(dept string) bool {
		if h.hasPermIn(r, permFormsView, []string{dept}) {
			return true
		}
		return h.hasPermIn(r, permFormsCreate, []string{dept}) && !h.rbac.Denied(u.ID, permFormsView)
	}
	for _, d := range roots {
		if view(d) {
			return true
		}
	}
	// die Abteilung des Ansichtsrechts kann unter der des App-Rechts liegen und umgekehrt
	for _, perm := range []string{permFormsView, permFormsCreate} {
		_, vroots := h.rbac.Scope(u.ID, role, perm)
		for _, d := range vroots {
			if view(d) && h.hasPermIn(r, permAppForms, []string{d}) {
				return true
			}
		}
	}
	return false
}

// ── Bau-Sperre ──────────────────────────────────────────────────────────────

// formAppSiteCheck: die letzte Prüfung der App-Schreibwege, unmittelbar vor dem Commit. Nur wenn das Formular an
// einer Anlage hängen kann (Anlage, Vorgang oder Bezugsfeld), wird die gemeinsame Bau-Sperre genommen und der Stand frisch
// gelesen – über dieselbe Transaktion, ohne zweite Verbindung. fi = nil: neuer Entwurf ohne Antworten.
func (h *Handler) formAppSiteCheck(ctx context.Context, tx pgx.Tx, r *http.Request, kind, art, id string, fi *formInst) error {
	var sites []string
	var recordTable string // Vorgang, dessen Anlage erst unter der Sperre gelesen wird (er kann gerade umziehen)
	switch kind {
	case document.RefAsset:
		sites = append(sites, id)
	case document.RefRecord:
		ra, known := formRecordArts[art]
		if _, exempt := constructionExempt[art]; known && !exempt {
			recordTable = ra.Table
		}
	}
	if fi != nil {
		var fields []string
		for _, in := range document.SchemaOf(fi.Def).Inputs {
			if in.Type == protocol.ElInRef && in.Ref == document.RefAsset {
				fields = append(fields, in.Key)
			}
		}
		if len(fields) > 0 {
			answers, err := formInstAnswers(ctx, tx, fi.ID)
			if err != nil {
				return err
			}
			for _, k := range fields {
				if a, ok := answers[k].(map[string]any); ok {
					if x, ok := a["id"].(string); ok && x != "" {
						sites = append(sites, x)
					}
				}
			}
		}
	}
	if len(sites) == 0 && recordTable == "" {
		return nil
	}
	if err := lockConstructionShared(ctx, tx); err != nil {
		return err
	}
	if recordTable != "" { // FOR SHARE: auch ein Umzug nach dieser Prüfung wartet bis zum Commit
		var infra string
		err := tx.QueryRow(ctx, `SELECT COALESCE(infrastructure_id::text, '') FROM `+recordTable+` WHERE id = $1::uuid FOR SHARE`, id).Scan(&infra)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if infra != "" {
			sites = append(sites, infra)
		}
	}
	snap, err := loadConstructionSnapshotOn(ctx, tx)
	if err != nil {
		return err
	}
	u := getUser(r)
	sight := h.constructionSightOf(snap, nil, u.ID, string(u.Role))
	for _, s := range sites {
		if sight.Locked(s) {
			return errFormAppDenied
		}
	}
	return nil
}

// ── Verbindungen ────────────────────────────────────────────────────────────

// appTxSlots: je Pool höchstens ein Viertel seiner Verbindungen für gleichzeitige App-Schreibtransaktionen. Die
// gemeinsamen Funktionen mit der Seite am PC fragen während der Transaktion über den Pool nach; ohne Grenze könnten
// viele Abgaben den Pool belegen und gegenseitig aufeinander warten. Eine verschachtelte Abfrage braucht dabei eine
// zweite Verbindung: ein Pool mit nur einer (MaxConns=1) ist im Betrieb nicht vorgesehen.
var appTxSlots sync.Map // *pgxpool.Pool → chan struct{}

// Fristen für das Warten auf den Platz und für die Schreibtransaktion samt Prüfungen (Variablen für den Test); danach
// antwortet die App-Schnittstelle 503 und die App versucht es später noch einmal.
var appTxWait, appTxMax = 10 * time.Second, 30 * time.Second

func (h *Handler) appTxSlot(ctx context.Context) (func(), error) {
	pool := h.db
	v, ok := appTxSlots.Load(pool)
	if !ok {
		v, _ = appTxSlots.LoadOrStore(pool, make(chan struct{}, max(1, int(pool.Config().MaxConns)/4)))
	}
	slots := v.(chan struct{})
	ctx, cancel := context.WithTimeout(ctx, appTxWait)
	defer cancel()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// appTx: Platz holen und die Anfrage für die Schreibtransaktion befristen; done gibt beides frei.
func (h *Handler) appTx(r *http.Request) (*http.Request, func(), error) {
	release, err := h.appTxSlot(r.Context())
	if err != nil {
		return r, nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), appTxMax)
	return r.WithContext(ctx), func() { cancel(); release() }, nil
}

// ── Datenbankfehler beim Bezug ──────────────────────────────────────────────

// Die gemeinsamen Funktionen antworten nur mit „gibt es nicht oder nicht erlaubt“. Im App-Weg merkt sich die Anfrage
// einen Datenbankfehler dahinter, damit die App es später noch einmal versucht, statt die Eingabe zu verwerfen.
type formDBSinkKey struct{}

type formDBSink struct{ err error }

func withFormDBSink(r *http.Request) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), formDBSinkKey{}, &formDBSink{}))
}

func formDBNote(ctx context.Context, err error) {
	if s, ok := ctx.Value(formDBSinkKey{}).(*formDBSink); ok && err != nil && !errors.Is(err, pgx.ErrNoRows) {
		s.err = err
	}
}

func formDBErr(ctx context.Context) error {
	if s, ok := ctx.Value(formDBSinkKey{}).(*formDBSink); ok {
		return s.err
	}
	return nil
}
