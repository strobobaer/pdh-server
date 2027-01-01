package web

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"pdh/internal/core/vaultpeople"
)

// Meldungen zum Abgleich des Kennwort-Tresors. Sie nennen Zahlen, keine Namen; wer gemeint ist, steht auf der Seite „Tresor
// verwalten“. Einzige Ausnahme: der Hinweis nach einem Abteilungswechsel (vaultTellMove). Gemerkt wird je Art, wann zuletzt gemeldet wurde.

const (
	vaultTellDay  = 24 * time.Hour
	vaultTellWeek = 7 * 24 * time.Hour
	vaultErrAfter = time.Hour // so lange darf der Abgleich stehen, bevor jemand davon hört
)

// vaultPeopleMsg: eine Meldung. Owners = an die Hauptverwalter (sonst an den Bereichsadministrator).
type vaultPeopleMsg struct {
	Key    string
	Owners bool
	Text   string
	Every  time.Duration
}

func vaultCount(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf(many, n)
}

// vaultPeopleAlarm: was sofort jemand sehen muss (auch in der Statusleiste); "" = nichts.
func vaultPeopleAlarm(st vaultPeopleState, ps []vaultPerson, now time.Time) string {
	return strings.TrimSpace(vaultPeopleOpen(st, ps, now) + " " + vaultPeopleKept(ps))
}

// vaultPeopleKept: Der letzte Besitzer ist ausgeschieden. Hat eine eigene Meldung, damit kein anderer Alarm sie verdrängt.
func vaultPeopleKept(ps []vaultPerson) string {
	if !slices.ContainsFunc(ps, func(p vaultPerson) bool { return p.has(vaultpeople.NoteLastOwner) && p.LockPending() }) {
		return ""
	}
	return "Der letzte Hauptverwalter mit der Rolle „Besitzer“ ist ausgeschieden und hat noch Zugang. Das PDH sperrt sein Konto nicht von selbst, weil danach niemand mehr Personen bestätigen oder Konten wiederherstellen kann. " +
		"Bitte bei einer anderen bestätigten Person „Zum Besitzer machen“ wählen, dann sperrt das PDH das Konto. Geht das nicht, das Konto auf der Seite der Person sperren. Ohne einen anderen Besitzer bleibt der Zugang von außen zu."
}

// vaultPeopleOpen: Konten, die noch offen sind, obwohl sie es nicht sein sollten.
func vaultPeopleOpen(st vaultPeopleState, ps []vaultPerson, now time.Time) string {
	if st.HeldLock > 0 {
		return fmt.Sprintf("Auf einmal würden %d Personen den Zugang verlieren. Das PDH hält deshalb an. Bitte unter „Tresor verwalten“ prüfen und bestätigen.", st.HeldLock)
	}
	n, loose := 0, 0
	for _, p := range ps {
		if p.has(vaultpeople.NoteLastOwner) {
			continue // vaultPeopleKept
		}
		if p.Gone != "" && (p.has(vaultpeople.NoteLoose) || p.has(vaultpeople.NoteExtTwice)) {
			loose++
		}
		if p.LockPending() && now.Sub(*p.LockSince) >= vaultLockAlarm {
			n++
		}
	}
	for _, s := range st.Stray {
		if s.Open {
			loose++
		}
	}
	var out []string
	if n > 0 {
		out = append(out, vaultCount(n, "Das Konto einer ausgeschiedenen Person ist im Tresor noch nicht gesperrt.", "%d Konten ausgeschiedener Personen sind im Tresor noch nicht gesperrt.")+
			" Das PDH versucht es weiter.")
	}
	if loose > 0 {
		out = append(out, vaultCount(loose, "Ein Konto im Tresor gehört vermutlich zu einer ausgeschiedenen Person, ist aber nicht zugeordnet.",
			"%d Konten im Tresor gehören vermutlich zu ausgeschiedenen Personen, sind aber nicht zugeordnet.")+" Das PDH sperrt sie erst danach. Bitte unter „Tresor verwalten“ prüfen und zuordnen.")
	}
	return strings.Join(out, " ")
}

// vaultPeopleDue: was gerade zu melden wäre; ob es schon gesagt ist, prüft vaultPeopleTell.
func vaultPeopleDue(st vaultPeopleState, ps []vaultPerson, now time.Time) (out []vaultPeopleMsg) {
	add := func(key string, owners bool, every time.Duration, text string) {
		out = append(out, vaultPeopleMsg{key, owners, text, every})
	}
	if a := vaultPeopleOpen(st, ps, now); a != "" {
		add("alarm", false, vaultTellDay, a)
	}
	if a := vaultPeopleKept(ps); a != "" {
		add("besitzer", false, vaultTellDay, a)
	}
	if st.Err != "" && !st.ErrSince.IsZero() && now.Sub(st.ErrSince) >= vaultErrAfter {
		add("fehler", false, vaultTellDay, "Der Abgleich der Personen steht: "+st.Err)
	}
	wait, invite, norec, old := 0, 0, 0, 0
	for _, p := range ps {
		switch {
		case p.Gone == "" && p.Status != nil && *p.Status == vaultpeople.StatusAccepted:
			wait++
		case p.Gone == "" && p.May && p.ConsentAt != nil && p.Account == "" && p.RowID != "" && len(p.Notes) == 0:
			invite++
		}
		if slices.Contains(p.Notes, string(vaultpeople.NoteNoReset)) && (p.Role == nil || *p.Role != vaultpeople.RoleOwner) {
			norec++
		}
		if p.keepOver(now) {
			old++
		}
	}
	if wait > 0 {
		add("warten", true, vaultTellDay, vaultCount(wait, "Eine Person wartet auf Bestätigung.", "%d Personen warten auf Bestätigung.")+
			" Bitte im Tresor unter Mitglieder den Fingerabdruck vergleichen und bestätigen.")
	}
	if invite > 0 && len(st.Halt) > 0 && st.Org != "" {
		add("halt", false, vaultTellDay, vaultCount(invite, "Eine Person wartet auf ihre Einladung.", "%d Personen warten auf ihre Einladung.")+" "+strings.Join(st.Halt, " "))
	}
	if st.Org != "" && st.OwnersOpen > 0 {
		add("faktor", true, vaultTellWeek, "Mindestens ein Hauptverwalter hat keinen zweiten Faktor. Der Tresor verlangt ihn von Hauptverwaltern nicht von selbst. Bitte einrichten.")
	}
	if st.Org != "" && st.Err == "" && st.Owners == 1 && st.Kept == 0 {
		add("einer", false, vaultTellWeek, "Es gibt nur einen Hauptverwalter mit der Rolle „Besitzer“, der nicht gesperrt ist. Fällt er aus, kann niemand Konten wiederherstellen. Bitte unter „Tresor verwalten“ einen zweiten zum Besitzer machen.")
	}
	if st.Org != "" && st.OrgName != "" && st.Err == "" && st.Owners == 0 {
		add("keiner", false, vaultTellDay, "Kein Hauptverwalter mit der Rolle „Besitzer“ hat noch Zugang. Niemand kann Personen bestätigen oder Konten wiederherstellen. Bitte ein gesperrtes Konto entsperren.")
	}
	if norec > 0 {
		add("wiederherstellung", false, vaultTellWeek, vaultCount(norec, "Bei einer Person fehlt die Kontowiederherstellung.", "Bei %d Personen fehlt die Kontowiederherstellung.")+
			" Sie muss selbst zustimmen: im Tresor bei der Organisation „Für Kontowiederherstellung registrieren“ wählen.")
	}
	if len(st.GroupBad) > 0 {
		add("gruppen", false, vaultTellWeek, "Diese Gruppen gleicht das PDH nicht ab, weil im Tresor jemand Unbekanntes darin steht: "+strings.Join(st.GroupBad, ", ")+".")
	}
	if old > 0 {
		add("alt", false, 0, vaultCount(old, "Ein Konto ist seit mehr als 90 Tagen gesperrt.", "%d Konten sind seit mehr als 90 Tagen gesperrt.")+" Bitte löschen oder behalten. Von selbst löscht das PDH nichts.")
	}
	return out
}

// keepOver: seit 90 Tagen gesperrt und seit 30 Tagen nicht erinnert.
func (p vaultPerson) keepOver(now time.Time) bool {
	return p.Account != "" && p.LockedAt != nil && now.Sub(*p.LockedAt) >= vaultpeople.KeepLocked && (p.RemindedAt == nil || now.Sub(*p.RemindedAt) >= 30*vaultTellDay)
}

func (h *Handler) vaultPeopleTell(ctx context.Context, st *vaultPeopleState, ps []vaultPerson, now time.Time) {
	h.vaultPeopleWarn.Store(vaultPeopleAlarm(*st, ps, now))
	due := vaultPeopleDue(*st, ps, now)
	told := map[string]time.Time{}
	var send []vaultPeopleMsg
	for _, m := range due {
		if at, ok := st.Told[m.Key]; ok && m.Every > 0 && now.Sub(at) < m.Every {
			told[m.Key] = at
			continue
		}
		told[m.Key] = now
		send = append(send, m)
	}
	st.Told = told // was behoben ist, wird beim nächsten Mal sofort wieder gemeldet
	if len(send) == 0 {
		return
	}
	// erst merken, dann melden: scheitert das Merken, käme die Meldung sonst bei jedem Durchgang
	if err := h.vaultPeopleSave(ctx, *st); err != nil {
		componentLog("tresor").Warn().Err(err).Msg("meldung merken")
		return
	}
	for _, p := range ps {
		if p.keepOver(now) {
			if _, err := h.db.Exec(ctx, `UPDATE vault_people SET reminded_at = $2 WHERE id = $1::uuid`, p.RowID, now); err != nil {
				componentLog("tresor").Warn().Err(err).Msg("erinnerung merken")
				return
			}
		}
	}
	admins := h.usersWithPerm(ctx, permVaultAdmin, "")
	owners := vaultOwnerUsers(ps)
	for _, m := range send {
		to := admins
		if m.Owners && len(owners) > 0 {
			to = owners
		}
		h.systemNotify(ctx, to, "🔐 **Kennwort-Tresor:** "+m.Text+" [Tresor verwalten]("+vaultAdminURL+")")
	}
}

// vaultTellOwner: Einen neuen Besitzer erfahren sofort alle, die den Tresor verwalten, hier und dort. state "": gelungen;
// „ungewiss“ und „nachsehen“ (ohne zweiten Faktor, evtl. gesperrt) erfahren sie ebenso.
func (h *Handler) vaultTellOwner(ctx context.Context, state string) {
	ps, err := h.vaultPersons(ctx, " AND account <> ''")
	if err != nil {
		componentLog("tresor").Warn().Err(err).Msg("neuen besitzer melden")
	}
	to := uniqueStrings(append(h.usersWithPerm(ctx, permVaultAdmin, ""), vaultOwnerUsers(ps)...))
	what := "Über das PDH hat eine Person im Tresor die Rolle „Besitzer“ bekommen. War das nicht gewollt, bitte gleich prüfen."
	switch state {
	case "":
	case vaultLook:
		what = "Über das PDH wurde eine Person im Tresor Besitzer, hat aber keinen zweiten Faktor mehr oder ist gesperrt. Die frühere Rolle ließ sich nicht wiederherstellen. Bitte gleich Rolle und Sperre dieses Kontos prüfen."
	default:
		what = "Über das PDH sollte eine Person im Tresor die Rolle „Besitzer“ bekommen. Ob es geklappt hat, ist ungewiss. Bitte gleich im Tresor nachsehen, wer Besitzer ist."
	}
	h.systemNotify(ctx, to, "🔐 **Kennwort-Tresor:** "+what+" [Tresor verwalten]("+vaultAdminURL+")")
}

// vaultOwnerUsers: Personen, die im Tresor „Owner“ oder „Admin“ sind.
func vaultOwnerUsers(ps []vaultPerson) (ids []string) {
	for _, p := range ps {
		if p.Role != nil && *p.Role <= vaultpeople.RoleAdmin && p.Gone == "" && p.Status != nil && *p.Status == vaultpeople.StatusConfirmed && p.User != "" {
			ids = append(ids, p.User)
		}
	}
	return ids
}

// vaultTellMove: Nach einem Abteilungswechsel erinnert das PDH die Verwalter der bisherigen Sammlungen. Was sie einer Person von
// Hand gegeben haben, nimmt der Abgleich nicht weg.
func (h *Handler) vaultTellMove(ctx context.Context, p vaultPerson, snap vaultpeople.Snapshot, ps []vaultPerson) {
	var to []string
	for _, g := range snap.OrgGroup {
		if g.External != vaultpeople.GroupPrefix+p.OldDeptID {
			continue
		}
		for _, x := range ps {
			if x.Account != "" && x.User != "" && x.User != p.User && x.Gone == "" && slices.Contains(g.Managers, x.Account) {
				to = append(to, x.User)
			}
		}
	}
	if len(to) == 0 {
		to = h.vaultDeptManagers(ctx, p.OldDeptID)
	}
	h.systemNotify(ctx, to, "🔐 **Kennwort-Tresor:** "+p.Name+" hat die Abteilung "+p.OldDept+" verlassen. Der Zugang über die Gruppe ist beendet. Was von Hand an einer Sammlung freigegeben wurde, bleibt: Bitte im Tresor nachsehen.")
}
