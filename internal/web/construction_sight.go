package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"pdh/internal/core/rbac"
)

// Projektmodus B1: Anlagen im Bau (Migration 259). Dieser Teil hält den Stand aller
// Anlagen im Bau je Server (Schnappschuss, 30 s) und leitet daraus je Person eine Sicht ab:
// welche Anlagen sind für sie gesperrt, bei welchen ist sie Mitglied, wo gilt die
// Abteilungsgrenze nicht. Regel: bei jedem Fehler gesperrt, nie offen.

const (
	permConstruction = "infrastructure.construction" // Sonderrecht: ohne Mitgliedschaft ansehen und bearbeiten
	permInvest       = "infrastructure.invest"       // Mitglieder bearbeiten abteilungsübergreifend

	msgConstructionLocked = "Kein Zugriff: Die Anlage ist im Bau – Zugang nur für Projektmitglieder."
	// constructionNeutralName: Name einer für die Person gesperrten Anlage im Bau in Listen, die
	// sie sonst beim Namen nennen würden (wie der Titel der Hinweisseite)
	constructionNeutralName = "Anlage im Bau"

	// constructionTTL: so lange gilt der Schnappschuss. Am eigenen Server wirkt eine Änderung
	// sofort (forgetConstruction), am anderen Server spätestens danach.
	constructionTTL = 30 * time.Second
	// constructionRetry: nach einem Ladefehler mit früherem Stand wird nach dieser Zeit neu versucht.
	constructionRetry = 5 * time.Second
	// constructionMaxStale: so lange nach dem letzten erfolgreichen Laden gilt bei Ladefehlern noch der frühere Stand.
	constructionMaxStale = 2 * time.Minute
	// constructionLoadTimeout: Frist für das Laden (die Sperre wird höchstens so lange gehalten).
	constructionLoadTimeout = 5 * time.Second
)

// constructionNoCacheOnce: Warnung „Zwischenspeicher fehlt“ nur einmal je Prozess.
var constructionNoCacheOnce sync.Once

// constructionExempt: Datensatz-Typen, die der Sperre nicht folgen (Schlüssel wie in
// scopeTables); Wert = Grund. Sie folgen nur ihren eigenen Rechten samt Abteilung. Eine
// Liste für Listen, Datensatz-Rechte und Wächter. esppdh_device steht bewusst nicht darin.
var constructionExempt = map[string]string{
	"project":  "Entwurf 4.3: Projektname nur mit Sicht auf das Projekt",
	"it_asset": "Entscheidung des Anwenders 05.12.2026: Sichtbar mit Fachrecht",
	meterRef:   "Entscheidung des Anwenders 05.12.2026: Sichtbar mit Fachrecht",
}

// constructionInfo: eine Anlage im Bau (selbst oder darunter).
type constructionInfo struct {
	ProjectID string // Projekt, dem die Anlage gehört
	RootID    string // oberster Knoten im Bau (trägt das Kennzeichen)
	DeptID    string // wirksame Abteilung der Anlage ("" = keine)
}

// constructionSnapshot: Stand aller Anlagen im Bau.
type constructionSnapshot struct {
	Infra  map[string]constructionInfo // Anlage -> Angaben
	People map[string]map[string]bool  // Projekt -> Personen (Sicht project_people)
	Lead   map[string]string           // Projekt -> Ansprechperson (verantwortlich, sonst angelegt)
	Name   map[string]string           // Projekt -> Name
	// Degraded: Rückfallstand nach einem Ladefehler (älter als constructionTTL) – dient nur noch der
	// Sperre: keine Mitgliedschaft, kein Sonderrecht (W14)
	Degraded bool
}

// constructionCache: Zwischenspeicher je Server.
type constructionCache struct {
	mu       sync.Mutex
	snap     *constructionSnapshot
	loadedAt time.Time // letztes ERFOLGREICHES Laden (bestimmt das Alter des Stands)
	tryAt    time.Time // letzter fehlgeschlagener Versuch (Pause bis zum nächsten)
	failed   bool      // der letzte Versuch ist gescheitert
	lastErr  error
	stale    bool // ausdrücklich verworfen (forgetConstruction): nie als Rückfall verwenden
	load     func(context.Context) (*constructionSnapshot, error)
	now      func() time.Time // nur Tests; nil → time.Now
}

func (c *constructionCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// loadConstructionSnapshot liest alle Anlagen im Bau und ihre Projekte mit zwei Abfragen.
func (h *Handler) loadConstructionSnapshot(ctx context.Context) (*constructionSnapshot, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	return loadConstructionSnapshotOn(ctx, h.db)
}

// loadConstructionSnapshotOn liest den Stand über q, z. B. über eine laufende Transaktion (keine zweite Verbindung).
func loadConstructionSnapshotOn(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}) (*constructionSnapshot, error) {
	s := &constructionSnapshot{
		Infra:  map[string]constructionInfo{},
		People: map[string]map[string]bool{},
		Lead:   map[string]string{},
		Name:   map[string]string{},
	}
	rows, err := q.Query(ctx, `
		SELECT ic.infrastructure_id::text, ic.project_id::text, ic.root_id::text, COALESCE(idp.department_id::text, '')
		  FROM infrastructure_construction ic
		  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = ic.infrastructure_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var in constructionInfo
		if err := rows.Scan(&id, &in.ProjectID, &in.RootID, &in.DeptID); err != nil {
			rows.Close()
			return nil, err
		}
		s.Infra[id] = in
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(s.Infra) == 0 {
		return s, nil
	}
	prows, err := q.Query(ctx, `
		SELECT p.id::text, p.name, COALESCE(COALESCE(p.responsible_to, p.created_by)::text, ''), COALESCE(pp.user_id::text, '')
		  FROM projects p
		  LEFT JOIN project_people pp ON pp.project_id = p.id
		 WHERE p.id IN (SELECT DISTINCT project_id FROM infrastructure_construction)`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var pid, name, lead, uid string
		if err := prows.Scan(&pid, &name, &lead, &uid); err != nil {
			return nil, err
		}
		s.Name[pid] = name
		s.Lead[pid] = lead
		if s.People[pid] == nil {
			s.People[pid] = map[string]bool{}
		}
		if uid != "" {
			s.People[pid][uid] = true
		}
	}
	if err := prows.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// constructionSnap liefert den Schnappschuss, höchstens constructionTTL alt. Ladefehler: bis
// constructionMaxStale nach dem letzten erfolgreichen Laden gilt der frühere Stand (nie ein
// ausdrücklich verworfener), danach und ohne früheren Stand Fehler (= alles gesperrt). Nach
// einem Fehler wird erst nach constructionRetry neu versucht.
func (h *Handler) constructionSnap(ctx context.Context) (*constructionSnapshot, error) {
	c := h.construction
	if c == nil && h.db != nil {
		// ohne Zwischenspeicher (Handler ohne NewHandler, z. B. in Tests): jedes Mal frisch
		// laden; ein Fehler sperrt wie sonst auch. Im Betrieb wäre das ein Verdrahtungsfehler
		// (jede Prüfung eine Abfrage) – deshalb einmal je Prozess eine Warnung.
		constructionNoCacheOnce.Do(func() {
			log.Warn().Msg("anlagen im bau: Zwischenspeicher fehlt – der Stand wird bei jeder Prüfung neu geladen")
		})
		return h.loadConstructionSnapshot(ctx)
	}
	if c == nil || c.load == nil {
		return nil, errors.New("Anlagen im Bau: kein Zwischenspeicher")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if c.snap != nil && !c.stale && now.Sub(c.loadedAt) < constructionTTL {
		return c.snap, nil
	}
	if c.failed && now.Sub(c.tryAt) < constructionRetry {
		return c.fallback(now)
	}
	// Eigener Kontext: ein abgebrochener Seitenaufruf lässt das Laden für alle nicht scheitern,
	// und eine hängende Datenbank hält die Sperre höchstens constructionLoadTimeout.
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), constructionLoadTimeout)
	defer cancel()
	snap, err := c.load(lctx)
	if err == nil && snap == nil {
		err = errors.New("leerer Stand")
	}
	if err != nil {
		// Zeit NACH dem Laden: ein langsames Laden darf die Pause nicht aufbrauchen.
		// Protokolliert wird einmal je Ladeversuch (nicht je Anfrage).
		after := c.clock()
		c.failed, c.tryAt, c.lastErr = true, after, err
		log.Error().Err(err).Msg("anlagen im bau: laden fehlgeschlagen")
		return c.fallback(after)
	}
	c.snap, c.loadedAt, c.stale, c.failed, c.lastErr = snap, c.clock(), false, false, nil
	return snap, nil
}

// fallback (unter mu): der frühere Stand, solange er nicht verworfen und nicht zu alt ist.
func (c *constructionCache) fallback(now time.Time) (*constructionSnapshot, error) {
	if c.snap != nil && !c.stale && now.Sub(c.loadedAt) < constructionMaxStale {
		// Rückfall nach einem Ladefehler: der alte Stand dient nur der Sperre. Mitgliedschaften und
		// das Sonderrecht aus ihm gelten nicht mehr – er kann veraltet sein (wer inzwischen aus dem
		// Projekt entfernt wurde, bliebe sonst bis zu zwei Minuten drin). Im Zweifel gesperrt.
		d := *c.snap
		d.Degraded, d.People = true, map[string]map[string]bool{}
		return &d, nil
	}
	if c.lastErr != nil {
		return nil, c.lastErr
	}
	return nil, errors.New("Anlagen im Bau: kein Stand")
}

// forgetConstruction: der Stand gilt als verworfen (nach dem Schalten und Ändern von
// Mitgliedern am eigenen Server) und wird sofort neu geladen. Scheitert das, gilt alles als
// gesperrt – nie der verworfene Stand; erst ein erfolgreiches Laden hebt das auf.
func (h *Handler) forgetConstruction() {
	c := h.construction
	if c == nil {
		return
	}
	c.mu.Lock()
	c.stale, c.failed = true, false
	c.mu.Unlock()
	h.saverSlidesChanged() // zwischengespeicherte Folien können die Anlage noch nennen
	// Der Vorschlagsindex gilt für alle Personen und enthält nur Texte ohne gesperrte Anlagen: neu lernen
	suggestions.mu.Lock()
	suggestions.gen++
	clear(suggestions.idx)
	clear(suggestions.built)
	suggestions.mu.Unlock()
}

// constructionSight: was eine Person an Anlagen im Bau darf.
type constructionSight struct {
	Blocked map[string]bool   // Anlagen, die für die Person gesperrt sind
	Member  map[string]bool   // Anlagen im Bau, an deren Projekt die Person beteiligt ist
	Open    map[string]bool   // Mitglied mit „Investitionen“: keine Abteilungsgrenze
	Root    map[string]string // Anlage im Bau -> oberster Knoten im Bau
	Broken  bool              // Stand nicht ladbar: alles gesperrt
}

// Locked: ist die Anlage gesperrt? Ohne Anlage nie; bei einem Fehler jede. Die Kennung darf in
// jeder Schreibweise stehen, die PostgreSQL als uuid annimmt (Großbuchstaben, Klammern, ohne
// Bindestriche, urn:uuid:) – sie wird hier in die Normalform gebracht, die Blocked führt, damit
// eine Anfrage mit anderer Schreibweise die Sperre nicht umgeht.
func (c constructionSight) Locked(infraID string) bool {
	if infraID == "" {
		return false
	}
	return c.Broken || c.Blocked[infraID] || c.Blocked[constructionUUID(infraID)]
}

// Active: gibt es für die Person überhaupt etwas zu sperren?
func (c constructionSight) Active() bool { return c.Broken || len(c.Blocked) > 0 }

// blockedIDs: die gesperrten Anlagen als Liste für „id <> ALL($n::uuid[])“ – nie nil (ein nil-Argument
// wäre in SQL NULL und ließe jede Zeile fallen). Bei Broken (Stand nicht ladbar) sind alle gesperrt;
// wer so filtert, hat dann ohnehin keine Anlage als Wurzel (Locked).
func (c constructionSight) blockedIDs() []string {
	out := make([]string, 0, len(c.Blocked))
	for id, blocked := range c.Blocked {
		if blocked {
			out = append(out, id)
		}
	}
	return out
}

// constructionSightFrom leitet die Sicht rein aus Stand, Person und Rechteprüfung ab.
// may(perm, dept): hat die Person das Recht in der Abteilung ("" = irgendwo)?
func constructionSightFrom(snap *constructionSnapshot, uid string, may func(perm, dept string) bool) constructionSight {
	out := constructionSight{
		Blocked: map[string]bool{},
		Member:  map[string]bool{},
		Open:    map[string]bool{},
		Root:    map[string]string{},
	}
	if snap == nil {
		out.Broken = true
		return out
	}
	for id, in := range snap.Infra {
		out.Root[id] = in.RootID
		if snap.Degraded { // Rückfallstand: nur die Sperre, keine Freigaben
			out.Blocked[id] = true
			continue
		}
		if uid != "" && snap.People[in.ProjectID][uid] {
			out.Member[id] = true
			if may(permInvest, in.DeptID) {
				out.Open[id] = true
			}
		}
		if !constructionSees(snap, in, uid, may) {
			out.Blocked[id] = true
		}
	}
	return out
}

// constructionSees: darf die Person die Anlage im Bau sehen? Mitglied des Projekts oder Inhaber
// des Sonderrechts in der Abteilung der Anlage. Eine Regel für die Sicht (constructionSightFrom)
// und für die Empfänger von Hinweisen (constructionRecipientsErr).
func constructionSees(snap *constructionSnapshot, in constructionInfo, uid string, may func(perm, dept string) bool) bool {
	if snap.Degraded {
		return false
	}
	if uid != "" && snap.People[in.ProjectID][uid] {
		return true
	}
	return may(permConstruction, in.DeptID)
}

// constructionMayFor: Rechteprüfung für constructionSightFrom. Ohne Person und ohne Prüfer
// gibt es kein Recht; dept "" heißt „irgendwo“ (keine Abteilungsliste).
func constructionMayFor(uid string, check func(perm string, depts []string) bool) func(perm, dept string) bool {
	return func(perm, dept string) bool {
		if check == nil || uid == "" {
			return false
		}
		var depts []string
		if dept != "" {
			depts = []string{dept}
		}
		return check(perm, depts)
	}
}

// constructionSightFor: Sicht einer Person; jeder Fehler sperrt.
func (h *Handler) constructionSightFor(ctx context.Context, uid, role string) constructionSight {
	snap, err := h.constructionSnap(ctx)
	return h.constructionSightOf(snap, err, uid, role)
}

// constructionSightOf: Sicht aus einem schon geladenen Stand (err = Ladefehler: alles gesperrt).
func (h *Handler) constructionSightOf(snap *constructionSnapshot, err error, uid, role string) constructionSight {
	if err != nil {
		// protokolliert wird einmal je Ladeversuch in constructionSnap, nicht je Anfrage
		return constructionSight{Broken: true}
	}
	if own, others := rbac.SplitCrew(role); others != nil { // Team-Gerät (app_crew.go)
		list := []constructionSight{h.constructionSightOf(snap, nil, uid, own)}
		for _, m := range others {
			list = append(list, h.constructionSightOf(snap, nil, m.UserID, m.Role))
		}
		return crewSight(list)
	}
	var check func(perm string, depts []string) bool
	if h.rbac != nil {
		check = func(perm string, depts []string) bool {
			return h.rbac.HasPermissionInDepartment(uid, role, perm, depts)
		}
	}
	may := constructionMayFor(uid, check)
	return constructionSightFrom(snap, uid, may)
}

// constructionRootShown: darf ein für die Person gesperrter OBERSTER Knoten im Bau als Treffer
// mit Schild „Im Bau“ erscheinen (Strg+K, Verweis zur Hinweisseite)? Nur mit Recht zum Ansehen
// oder Bearbeiten von Anlagen in seiner Abteilung – wie jede andere Anlage, nur ohne Bau-Sperre.
// Unteranlagen im Bau, ein nicht ladbarer Stand und ein Lesefehler sagen nein.
func (h *Handler) constructionRootShown(r *http.Request, cs constructionSight, id string) bool {
	if id == "" || cs.Broken || !cs.Locked(id) || cs.Root[id] != id {
		return false
	}
	depts, err := h.recordDepartmentsErr(r.Context(), "infrastructure", id)
	if err != nil {
		return false
	}
	return h.hasPermIn(r, "infrastructure.view", depts) || h.hasPermIn(r, "infrastructure.edit", depts)
}

// constructionSight: Sicht der angemeldeten Person; ohne Person ist alles im Bau gesperrt.
func (h *Handler) constructionSight(r *http.Request) constructionSight {
	u := getUser(r)
	if u == nil || u.ID == "" {
		return h.constructionSightFor(r.Context(), "", "")
	}
	return h.constructionSightFor(r.Context(), u.ID, string(u.Role))
}
