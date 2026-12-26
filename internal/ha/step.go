package ha

import (
	"fmt"
	"time"
)

// voteRepeat: frühestens nach so vielen Takten wird eine Stimmbitte wiederholt.
const voteRepeat = 5

// handoverRepeat: Abstand der handover-Wiederholungen in Takten.
// handoverQuiet: so viele Takte vor Ablauf des Rollentauschs wird nicht mehr
// wiederholt – eine späte Zustellung ist dann vor dem Zurückfallen sichtbar.
const (
	handoverRepeat = 5
	handoverQuiet  = 5
)

// demoteWait: so lange über die Übernahmezeit hinaus wartet ein Rollentausch
// auf die Abgabe der eigenen Datenbank, dann wird er abgebrochen.
const demoteWait = 90 * time.Second

const dataAssumedNote = " (Datenstand angenommen, keine Replikation)"

// Gründe für eine gesperrte Übernahme, in Prüfreihenfolge.
const (
	reasonMaint    = "Wartung"
	reasonMaintSeq = "Wartungsstand beim Partner noch nicht angekommen"
	reasonVersion  = "Versionen unterschiedlich"
	reasonCooldown = "Wartezeit nach Umschaltung"
	reasonData     = "Datenstand nicht aktuell"
	reasonMaxDay   = "Tageshöchstzahl erreicht"
)

// absent: Gegenstelle nicht gesehen und seit mindestens d still. nil zählt
// als weg – das gilt nur fürs Abschalten; Übernahmen verlangen einen Partner.
func absent(p *PeerObs, now, d time.Duration) bool {
	return p == nil || (!p.Seen && now-p.LastSeen >= d)
}

func seen(p *PeerObs) bool { return p != nil && p.Seen }

// mutual: gesehen und die Gegenstelle meldet, dass sie uns sieht. Nur dann
// darf ein abgeschalteter Knoten zurück – sonst könnte er auf einen veralteten
// Stand hin aktiv werden, während der Zeuge gerade eine neue Amtszeit vergibt.
func mutual(p *PeerObs) bool { return seen(p) && p.SeesSelf }

// Allowed sagt, ob eine automatische Übernahme gerade erlaubt wäre, und
// sonst warum nicht (Anzeige „Übernahme gesperrt: …“).
func Allowed(in Input) (ok bool, reason string) {
	p := in.Persist
	switch {
	case p.Maint:
		return false, reasonMaint
	case !maintAgreed(in.Partner, p):
		return false, reasonMaintSeq
	case p.PartnerVersion != in.Version:
		return false, reasonVersion
	case in.Wall.Sub(p.LastSwitch) < in.Settings.Cooldown:
		return false, reasonCooldown
	case !in.DataCurrent:
		return false, reasonData
	case switchesToday(p, in.Wall) >= in.Settings.MaxPerDay:
		return false, reasonMaxDay
	}
	return true, ""
}

// maintAgreed: der Partner hatte zuletzt denselben Wartungsstand wie wir.
// Ohne das könnte eine nur hier geänderte Wartung die Automatik freigeben,
// während der Partner (noch) in Wartung nicht abschaltet.
func maintAgreed(pa *PeerObs, p Persisted) bool { return pa != nil && pa.MaintSeq == p.MaintSeq }

func switchesToday(p Persisted, wall time.Time) int {
	if p.SwitchDay != wall.Format("2006-01-02") {
		return 0
	}
	return p.SwitchCount
}

type stepper struct {
	in     Input
	p      Persisted
	out    Output
	manual bool // Aktionen stammen aus einem Handbefehl (Tausch, Übernahme erzwingen)
}

// Step berechnet aus einem Takt die nächste Rolle, Aktionen und Ereignisse.
func Step(in Input) Output {
	s := &stepper{in: in, p: in.Persist}
	s.out.HoldUntil = in.HoldUntil
	s.out.VotePending, s.out.VoteAskedAt = in.VotePending, in.VoteAskedAt
	s.out.HandoverPending, s.out.HandoverAt, s.out.HandoverSentAt = in.HandoverPending, in.HandoverAt, in.HandoverSentAt
	s.out.HandoverReadyAt = in.HandoverReadyAt
	s.out.SwapSeq, s.out.SwapKind = in.SwapSeq, in.SwapKind
	s.out.RejoinAsked, s.out.RejoinAlarmed = in.RejoinAsked, in.RejoinAlarmed
	s.out.NoActiveSince, s.out.NoActiveAlarmed = in.NoActiveSince, in.NoActiveAlarmed
	s.out.VoteSince, s.out.VoteAlarmed = in.VoteSince, in.VoteAlarmed
	s.out.LastMutual = in.LastMutual
	if mutual(in.Partner) || in.Mode == Trio && mutual(in.Witness) {
		s.out.LastMutual = in.Now
	}
	if s.p.Role == "" {
		s.p.Role = Passive
	}
	s.decide()
	if s.p.Role != Fenced {
		s.out.HoldUntil = 0
	}
	if s.p.Role != Passive {
		s.clearHandover()
		s.out.RejoinAsked, s.out.RejoinAlarmed = false, false
	}
	if s.p.Role != Active {
		s.p.UnfencePending = false
	}
	s.noActive()
	s.out.Persist = s.p
	return s.out
}

func (s *stepper) decide() {
	if s.in.Mode == Single {
		s.clearVote()
		s.become(Active, "")
		s.unfencePending() // Partner zwischen den Takten entfernt: nicht nur lesend stehen bleiben
		return
	}
	s.observe()
	switch s.in.Command {
	case CmdMaintOn, CmdMaintOff:
		s.setMaint(s.in.Command == CmdMaintOn)
	case CmdForceTakeover:
		if s.forceTakeover() {
			return
		}
	}
	if s.adoptHigherTerm() {
		return
	}
	if k := swapKind(s.in.Command); k != "" && s.swap(k) {
		return
	}
	if s.in.Booting && s.boot() {
		return
	}
	switch s.p.Role {
	case Rejoin:
		s.become(Passive, "")
	case Active:
		s.active()
	case Fenced:
		s.fenced()
	case Passive:
		s.manual = true
		if s.receiveHandover() || s.handover() {
			return
		}
		s.manual = false
		s.strandedRejoin()
		if s.in.Mode == Trio {
			s.passiveTrio()
		} else {
			s.passiveDuo()
		}
	}
}

// observe übernimmt die Version des gesehenen Partners und eine neuere
// Wartungs-Einstellung (höheres MaintSeq) von Partner oder Zeuge.
func (s *stepper) observe() {
	if pa := s.in.Partner; seen(pa) {
		s.p.PartnerVersion = pa.Version
	}
	for _, o := range []*PeerObs{s.in.Partner, s.in.Witness} {
		if !seen(o) {
			continue
		}
		if o.MaintSeq > s.p.MaintSeq {
			s.p.Maint, s.p.MaintSeq, s.p.MaintWhy = o.Maint, o.MaintSeq, o.MaintWhy
		} else if o.MaintSeq == s.p.MaintSeq && o.Maint {
			s.p.Maint = true // gleicher Stand, verschieden: Wartung gewinnt
		}
	}
}

func (s *stepper) setMaint(on bool) {
	s.p.Maint = on
	s.p.MaintSeq++
	s.p.MaintWhy = ""
}

// takeoverAllowed ist die einzige Stelle, die über eine automatische
// Übernahme entscheidet. Sperrt allein die Tageshöchstzahl, geht die
// Automatik in Wartung.
func (s *stepper) takeoverAllowed() bool {
	in := s.in
	in.Persist = s.p
	ok, reason := Allowed(in)
	if reason == reasonMaxDay {
		s.setMaint(true)
		s.p.MaintWhy = "Zu viele Umschaltungen heute"
		s.event("alarm", "Zu viele Umschaltungen heute – Automatik aus")
	}
	return ok
}

// adoptHigherTerm übernimmt eine höhere Amtszeit von Partner oder Zeuge.
// true = Rollenwechsel nach wiedereingliederung, der Schritt endet.
func (s *stepper) adoptHigherTerm() bool {
	pa, w := s.in.Partner, s.in.Witness
	t := s.p.Term
	if pa != nil && pa.Term > t {
		t = pa.Term
	}
	if w != nil && w.Term > t {
		t = w.Term
	}
	// Hat der Zeuge die erbetene Amtszeit uns gegeben, die Bitte nicht
	// verfallen lassen – außer der Partner führt sie aktiv.
	if g := s.out.VotePending; g > s.p.Term && t == g && s.votedForSelf(g) &&
		!(pa != nil && pa.Role == Active && pa.Term >= g) {
		t = g - 1
	}
	if t <= s.p.Term {
		return false
	}
	s.p.Term = t
	if s.out.VotePending <= t {
		s.clearVote()
	}
	if s.p.Role == Active || s.p.Role == Fenced {
		if s.p.Role == Active {
			s.event("alarm", fmt.Sprintf("Aktiver Server abgelöst (neue Amtszeit %d)", t))
		}
		// R49: Bei offenem Update-Auftrag kein Rejoin, der eingefrorene Rückfallstand bleibt.
		// Abgeschottet warten, die Marke bindet nach dem Auftrag an (strandedRejoin).
		if s.in.UpdateOpen {
			s.act(ActFence, t)
			s.out.SetUndoRefused = true
			s.become(Passive, "")
			return true
		}
		s.act(ActRejoin, t)
		s.become(Rejoin, "")
		return true
	}
	return false
}

// forceTakeover: Handbefehl, nur wenn nicht aktiv; ohne Stimme und Bremsen.
func (s *stepper) forceTakeover() bool {
	if s.p.Role == Active {
		return false
	}
	// Die Schnittstelle prüft das schon, der Befehl läuft aber erst in diesem Takt: Inzwischen
	// kann der Partner einen Tausch zurückgenommen haben und schreibbar sein.
	if pa := s.in.Partner; seen(pa) && pa.Role == Active {
		s.event("alarm", "Übernahme erzwingen abgelehnt: der Partner ist aktiv")
		return false
	}
	s.manual = true
	defer func() { s.manual = false }()
	t := s.p.Term
	for _, o := range []*PeerObs{s.in.Partner, s.in.Witness} {
		if o != nil && o.Term > t {
			t = o.Term
		}
	}
	s.promote(t+1, false)
	s.p.LastSwitch = s.in.Wall // Wartezeit gilt, Tageszähler nicht
	s.event("alarm", "Übernahme erzwungen")
	return true
}

// swapKind ordnet einem Tauschbefehl die Abgabe-Aktion zu; leer = kein Tausch.
func swapKind(c CommandKind) ActionKind {
	switch c {
	case CmdSwap:
		return ActDemote
	case CmdSwapFreeze:
		return ActDemoteFreeze
	case CmdSwapAbandon:
		return ActAbandon
	}
	return ""
}

// swap: Handbefehl Rollentausch, nur aktiv mit gesehenem passivem Partner.
// k bestimmt, wie die eigene Datenbank abgegeben wird.
func (s *stepper) swap(k ActionKind) bool {
	pa := s.in.Partner
	if s.p.Role != Active || !seen(pa) || pa.Role != Passive {
		return false
	}
	next := s.p.Term + 1
	s.manual = true
	defer func() { s.manual = false }()
	// Die Übergabe folgt erst, wenn die eigene Datenbank abgegeben ist
	// (DemoteDone) – sonst stuft der Partner hoch, während sie noch schreibt.
	s.out.SwapSeq, s.out.SwapKind = s.in.SwapSeq+1, k
	s.act(k, s.p.Term)
	s.out.Actions[len(s.out.Actions)-1].Seq = s.out.SwapSeq
	s.act(ActVIPRelease, s.p.Term)
	s.out.HandoverPending, s.out.HandoverAt, s.out.HandoverSentAt = next, s.in.Now, 0
	s.out.HandoverReadyAt = 0
	s.become(Passive, "")
	return true
}

// PartnerLeads: der Partner ist aktiv gesehen, seine Datenbank Primary und seine Amtszeit
// nicht älter als term – nur ihm darf ein gestrandeter Server folgen.
func PartnerLeads(pa *PeerObs, term uint64) bool {
	return seen(pa) && pa.Role == Active && pa.PG == "primary" && pa.Term >= term
}

// strandedRejoin (R32): Passiv, und demote hat die Rücknahme verweigert, weil der
// Partner während der Abgabe übernommen hat (Marke UndoRefused im Daemon-Speicher).
// Dann einmal je Zustand als Standby wieder anbinden – nur mit Partner aktiv und
// dessen Datenbank Primary, ohne offene Übergabe und ohne offenen Update-Auftrag
// (dort hält der eingefrorene Rückfallstand). Die Ursache ist eine Handaktion
// (geplanter Tausch): Die Aktion ist Manual und läuft auch in Beobachtung und Wartung.
// Ob die eigene Datenbank wirklich ein nur lesender Primary ist, prüft der Aktor frisch;
// trifft er einen anderen Stand an, setzt der Daemon RejoinAsked für einen neuen Versuch
// zurück (R33, gemeldet wird nur beim ersten).
func (s *stepper) strandedRejoin() {
	in, pa := s.in, s.in.Partner
	if in.RejoinBusy {
		return // eine ist schon eingereiht oder läuft
	}
	stranded := in.UndoRefused && !in.UpdateOpen && s.out.HandoverPending == 0 && PartnerLeads(pa, s.p.Term)
	switch {
	case !in.UndoRefused:
		s.out.RejoinAsked, s.out.RejoinAlarmed = false, false
	case stranded && !in.RejoinAsked:
		s.out.RejoinAsked = true
		if !in.RejoinAlarmed {
			s.out.RejoinAlarmed = true
			s.event("alarm", "Passiver Server nach verweigerter Rücknahme – wird als Standby wieder angebunden")
		}
		s.manual = true
		s.act(ActRejoinStranded, pa.Term)
		s.manual = false
	}
}

// receiveHandover: der Partner übergibt die nächste Amtszeit – zählt nicht
// zur Tageshöchstzahl und gilt auch in Wartung.
func (s *stepper) receiveHandover() bool {
	h, pa := s.in.Handover, s.in.Partner
	if h == 0 || h != s.p.Term+1 || s.out.HandoverPending != 0 ||
		!seen(pa) || pa.Role != Passive || pa.Term != h-1 {
		return false
	}
	s.promote(h, false)
	return true
}

// demoteDeadline: so lange darf die Abgabe beim Rollentausch dauern, bevor der
// Tausch abgebrochen wird: Übernahmezeit + demoteWait. Mit Datei-Spiegelung läuft
// vorher der letzte Abgleich (R27): seine Frist kommt dazu.
func demoteDeadline(s Settings, m Mode) time.Duration {
	d := s.Takeover(m) + demoteWait
	if s.MirrorOn {
		fin := s.MirrorFinalMax
		if fin <= 0 {
			fin = DefaultSettings().MirrorFinalMax
		}
		d += fin
	}
	return d
}

// handover begleitet den eigenen Rollentausch: wiederholen, beenden oder
// nach der Übernahmezeit zurück nach aktiv. true = Schritt endet.
func (s *stepper) handover() bool {
	hp := s.out.HandoverPending
	if hp == 0 {
		return false
	}
	in, pa := s.in, s.in.Partner
	done := in.DemoteDone != 0 && in.DemoteDone == s.out.SwapSeq
	if s.p.Term >= hp || seen(pa) && pa.Term >= hp {
		// R42: Der Partner führt, die Abgabe ist aber gescheitert oder läuft noch: Abgeschottet
		// bleiben und als Standby anbinden. Nur bei demote; der eingefrorene Rückfallstand eines
		// Update-Auftrags (R32) und ein aufgegebener Stand bleiben unberührt.
		if !done && s.out.SwapKind == ActDemote {
			s.act(ActFence, s.p.Term)
			s.out.SetUndoRefused = true
		}
		s.clearHandover()
		return false
	}
	took := in.Settings.Takeover(in.Mode)
	demoteBy := demoteDeadline(in.Settings, in.Mode)
	// Abgabe der eigenen Datenbank fehlgeschlagen oder zu langsam: der
	// Partner hat noch nichts bekommen, also zurück nach aktiv (R51: über unfence, in zwei
	// Takten wie jede Rücknahme). Ohne Sicht auf den Partner kann er längst übernommen haben
	// (R43): abgeschaltet, fenced() nimmt erst bei wiederhergestellter Sicht zurück, eine
	// höhere Amtszeit geht dort vor.
	if in.DemoteFailed != 0 && in.DemoteFailed == s.out.SwapSeq || !done && in.Now-s.out.HandoverAt >= demoteBy {
		s.clearHandover()
		s.event("alarm", "Rollentausch abgebrochen")
		if !mutual(pa) {
			s.act(ActFence, s.p.Term) // R49: auch wenn die Abgabe nicht bis zum Abschotten kam
			s.become(Fenced, "")
			return true
		}
		s.unfence()
		return true
	}
	if !done {
		return true // Abgabe läuft noch
	}
	if s.out.HandoverReadyAt == 0 {
		s.out.HandoverReadyAt, s.out.HandoverSentAt = in.Now, in.Now
		s.act(ActHandover, hp)
		return true
	}
	since := in.Now - s.out.HandoverReadyAt
	// Partner aus den Augen verloren: ob er übernommen hat, ist unklar, und
	// er könnte inzwischen um eine Stimme bitten. Die übergebene Amtszeit gilt
	// als vergeben, eine spätere Stimmbitte fragt nach der nächsten.
	if !mutual(pa) || (since >= took && pa.Role != Passive) {
		s.clearHandover()
		s.p.Term = hp
		s.event("alarm", "Rollentausch fehlgeschlagen")
		return false
	}
	// Partner die ganze Zeit gesehen und passiv geblieben: zurück nach aktiv.
	if since >= took {
		s.clearHandover()
		s.event("alarm", "Rollentausch fehlgeschlagen")
		s.unfence()
		return true
	}
	if pa.Role == Passive &&
		in.Now-s.out.HandoverSentAt >= handoverRepeat*in.Settings.Tick &&
		since < took-handoverQuiet*in.Settings.Tick {
		s.out.HandoverSentAt = in.Now
		s.act(ActHandover, hp)
	}
	return true
}

func (s *stepper) clearHandover() {
	s.out.HandoverPending, s.out.HandoverAt, s.out.HandoverSentAt = 0, 0, 0
	s.out.HandoverReadyAt = 0
}

// boot: Start nach Neustart (Spec 5.4). Ein bisher aktiver Knoten wartet
// abgeschaltet, bis er den Partner sieht oder die Übernahmezeit um ist.
func (s *stepper) boot() bool {
	if s.p.Role != Active && s.p.Role != Fenced {
		return false
	}
	if !s.in.Settings.Real() {
		// Beobachtung: Rolle bleibt wie gespeichert, ein gespeicherter Merker zählt im nächsten Takt.
		if !mutual(s.in.Partner) {
			s.would(ActFence)
		}
		return true
	}
	if mutual(s.in.Partner) {
		s.unfence()
		return true
	}
	s.act(ActFence, s.p.Term)
	s.out.HoldUntil = s.in.Now + s.in.Settings.Takeover(s.in.Mode)
	s.become(Fenced, "")
	return true
}

func (s *stepper) active() {
	in := s.in
	s.unfencePending()
	if pa := in.Partner; seen(pa) && pa.Role == Active && pa.Term == s.p.Term {
		if !s.p.Maint {
			s.setMaint(true)
			s.p.MaintWhy = "Zwei aktive Server mit gleicher Amtszeit"
			s.event("alarm", "Zwei aktive Server mit gleicher Amtszeit – Automatik aus")
		}
		return
	}
	// Wartung hält nur, wenn der Partner sie mit demselben Stand kennt.
	if s.p.Maint && maintAgreed(in.Partner, s.p) {
		return
	}
	// Aktiv bleibt nur, wer gegenseitige Sicht hat – bloßes Empfangen reicht
	// nicht, die Gegenstelle könnte uns für weg halten.
	lost := in.Now-s.out.LastMutual >= in.Settings.FenceAfter
	if in.Mode == Duo {
		lost = lost && in.Now-in.GatewayLastOK >= in.Settings.FenceAfter
	}
	if lost && !in.Settings.Real() {
		s.would(ActFence)
		return
	}
	if lost {
		s.act(ActFence, s.p.Term)
		s.act(ActVIPRelease, s.p.Term)
		s.become(Fenced, "")
	}
}

func (s *stepper) fenced() {
	in := s.in
	if h := s.out.HoldUntil; h > 0 {
		// Nach Neustart: vor Ablauf nur der Partner (Amtszeit ≤ eigener,
		// höhere ist schon übernommen).
		if in.Now < h {
			if mutual(in.Partner) {
				s.unfence()
			}
			return
		}
		s.out.HoldUntil = 0
	}
	back := mutual(in.Partner)
	switch in.Mode {
	case Trio:
		back = back || mutual(in.Witness)
	case Duo:
		back = back || in.Gateway
	}
	if back {
		s.unfence()
	}
}

// unfencePending: zweiter Takt der Rücknahme (R51); eine höhere Amtszeit hätte schon adoptHigherTerm genommen.
func (s *stepper) unfencePending() {
	if !s.p.UnfencePending {
		return
	}
	s.p.UnfencePending = false
	s.manual = true
	s.act(ActUnfence, s.p.Term)
	s.act(ActVIPTake, s.p.Term)
	s.manual = false
}

// unfence: der einzige Weg zurück nach aktiv (R51). In diesem Takt nur Rolle aktiv speichern
// und senden; ActUnfence und ActVIPTake kommen im nächsten Takt aus active(), wenn bis dahin keine
// höhere Amtszeit gesehen wurde. Der Merker steht in der Zustandsdatei und übersteht einen Neustart.
func (s *stepper) unfence() {
	s.p.UnfencePending = true
	s.become(Active, "")
}

func (s *stepper) passiveTrio() {
	if s.in.RestartHold {
		return // gleich startet hier ein Dienst neu (Einspielschutz)
	}
	in := s.in
	real := in.Settings.Real()
	granted := in.VoteGranted
	if !real {
		granted = in.ProbeGranted // Beobachtung: nur Probestimme, nichts gespeichert
	}
	if g := s.out.VotePending; g > s.p.Term && granted == g {
		// Mit Stimme übernehmen: Partner gesehen und weder aktiv noch
		// abgeschaltet (der kann gerade zurückkehren), oder für die volle
		// Übernahmezeit weg. Nur solange der Zeuge uns sieht – sein Schutz
		// der Stimme reicht nur bis Übernahmezeit nach dem letzten Kontakt.
		pa := in.Partner
		gone := pa != nil && (seen(pa) && pa.Role != Active && pa.Role != Fenced ||
			absent(pa, in.Now, in.Settings.TakeoverTrio))
		if gone && mutual(in.Witness) && s.takeoverAllowed() {
			if real {
				s.promote(g, true)
			} else {
				s.would(ActPromote)
			}
		}
		return
	}
	if in.Partner == nil || !absent(in.Partner, in.Now, in.Settings.TakeoverTrio) {
		s.out.VoteSince, s.out.VoteAlarmed = 0, false
		return
	}
	if !s.takeoverAllowed() {
		return
	}
	if s.out.VoteSince == 0 {
		s.out.VoteSince = in.Now
	}
	if !s.out.VoteAlarmed && in.Now-s.out.VoteSince >= 2*in.Settings.TakeoverTrio {
		s.out.VoteAlarmed = true
		s.event("alarm", "Übernahme verweigert – Zeuge sieht den anderen Server noch; prüfen und ggf. Übernahme erzwingen")
	}
	if s.out.VotePending <= s.p.Term {
		s.out.VotePending = s.p.Term + 1
	} else if in.Now-s.out.VoteAskedAt < voteRepeat*in.Settings.Tick {
		return
	}
	s.out.VoteAskedAt = in.Now
	if real {
		s.act(ActRequestVote, s.out.VotePending)
	} else {
		s.act(ActProbeVote, s.out.VotePending)
	}
}

func (s *stepper) passiveDuo() {
	if s.in.RestartHold {
		return // gleich startet hier ein Dienst neu (Einspielschutz)
	}
	in := s.in
	// Partner unbekannt (nil) → keine Übernahme; nil zählt nur beim Abschalten als weg.
	if in.Partner != nil && absent(in.Partner, in.Now, in.Settings.TakeoverDuo) &&
		in.Gateway && s.takeoverAllowed() {
		if in.Settings.Real() {
			s.promote(s.p.Term+1, true)
		} else {
			s.would(ActPromote)
		}
	}
}

// promote macht diesen Knoten mit Amtszeit term aktiv; counted = automatische
// Übernahme (Wartezeit und Tageszähler).
func (s *stepper) promote(term uint64, counted bool) {
	s.p.Term = term
	s.clearVote()
	if counted {
		s.p.LastSwitch = s.in.Wall
		if day := s.in.Wall.Format("2006-01-02"); s.p.SwitchDay != day {
			s.p.SwitchDay, s.p.SwitchCount = day, 0
		}
		s.p.SwitchCount++
	}
	s.act(ActPromote, term)
	s.act(ActVIPTake, term)
	note := ""
	if s.in.DataAssumed {
		note = dataAssumedNote
	}
	s.become(Active, note)
}

// noActive: zwei passive Knoten sehen sich, keiner aktiv, kein Rollentausch –
// nach der Übernahmezeit einmal je Phase ein Alarm, keine automatische Wahl.
func (s *stepper) noActive() {
	in, pa := s.in, s.in.Partner
	if in.Mode == Single || s.p.Role != Passive || !seen(pa) || pa.Role != Passive ||
		s.out.HandoverPending != 0 {
		s.out.NoActiveSince, s.out.NoActiveAlarmed = 0, false
		return
	}
	if s.out.NoActiveSince == 0 {
		s.out.NoActiveSince = in.Now
	}
	wait := in.Settings.Takeover(in.Mode)
	if pa.Giving {
		wait = demoteDeadline(in.Settings, in.Mode) // geplanter Tausch: die Abgabe darf so lange dauern
	}
	if !s.out.NoActiveAlarmed && in.Now-s.out.NoActiveSince >= wait {
		s.out.NoActiveAlarmed = true
		s.event("alarm", "Kein aktiver Server – bitte Übernahme erzwingen")
	}
}

// votedForSelf: der Zeuge meldet Amtszeit g mit Stimme für diesen Knoten.
func (s *stepper) votedForSelf(g uint64) bool {
	w := s.in.Witness
	return w != nil && s.in.SelfID != "" && w.Term == g && w.VotedFor == s.in.SelfID
}

func (s *stepper) clearVote() {
	s.out.VotePending, s.out.VoteAskedAt = 0, 0
	s.out.VoteSince, s.out.VoteAlarmed = 0, false
}

func (s *stepper) act(k ActionKind, term uint64) {
	s.out.Actions = append(s.out.Actions, Action{Kind: k, Term: term, Manual: s.manual})
}

// would meldet bei Beobachtung eine automatische Entscheidung, ohne Rolle oder
// Amtszeit zu ändern – je Entscheidung nur einmal, solange sie besteht.
func (s *stepper) would(k ActionKind) {
	if k != s.in.Would {
		s.event("action", fmt.Sprintf("würde jetzt: %s (Beobachtung)", k))
	}
	s.out.Would = k
}

func (s *stepper) event(kind, text string) {
	s.out.Events = append(s.out.Events, Event{Kind: kind, Text: text})
}

// become wechselt die Rolle und protokolliert den Wechsel.
func (s *stepper) become(r Role, note string) {
	if s.p.Role == r {
		return
	}
	s.event("role", fmt.Sprintf("Rolle: %s → %s (Amtszeit %d)%s", s.p.Role, r, s.p.Term, note))
	s.p.Role = r
}
