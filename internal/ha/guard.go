package ha

import "strings"

// Einspielschutz (Spec 7 „Echter Ausfall oder Hand-Übernahme“): Ein Lauf von
// install_update.sh dauert Minuten. Bevor er Programmdateien tauscht oder einen
// Dienst neu startet, fragt er seinen eigenen pdh-ha, ob der Auftrag und die
// Amtszeit noch gelten. Im Zweifel wird nicht eingespielt.

// InstallGuardMarker: So meldet install_update.sh, dass der Einspielschutz den
// Lauf gestoppt hat. Der Wortlaut im Skript muss gleich bleiben. Ein solcher
// Abbruch liegt nicht an der neuen Version.
const InstallGuardMarker = "auftrag nicht mehr gueltig"

// InstallGuarded: Hat der Einspielschutz den Lauf gestoppt?
func InstallGuarded(output string) bool {
	return strings.Contains(strings.ToLower(output), InstallGuardMarker)
}

// GuardObs ist die Sicht des Servers, auf dem der Lauf stattfindet.
type GuardObs struct {
	Job UpdateJob // der hier gespeicherte Auftrag

	JobID, Op string // zu welchem Auftrag und Schritt der Lauf gehört
	Term      uint64 // Amtszeit beim Beginn des Laufs

	Self     string
	SelfRole Role
	SelfTerm uint64

	Partner PeerObs
	// PartnerLead: Auftrag, den der Partner laut Herzschlag führt
	// ("" = ältere Gegenstelle, "-" = keiner).
	PartnerLead string
}

// InstallAllowed: Darf der Lauf jetzt Dateien tauschen bzw. neu starten?
// retry: nur der Partner ist gerade nicht (passend) zu sehen – kurz warten und
// erneut fragen ist sinnvoll; bleibt es dabei, gilt die Ablehnung.
func InstallAllowed(o GuardObs) (ok, retry bool, reason string) {
	j := o.Job
	switch {
	case o.SelfTerm != o.Term:
		return false, false, "die Amtszeit hat gewechselt (Übernahme)"
	case o.Partner.Term > o.Term:
		return false, false, "der Partner hat eine neuere Amtszeit (Übernahme)"
	case o.JobID == "" || j.ID != o.JobID:
		return false, false, "der Auftrag ist hier nicht (mehr) bekannt"
	case j.ended() && !(o.Op == OpRollback && j.Phase == UpFailed):
		// Zurückdrehen bleibt erlaubt, wenn der Auftrag schon als abgebrochen
		// gilt (Amtszeit und Rolle sind oben bzw. unten geprüft).
		return false, false, "der Auftrag ist beendet: " + j.Result
	case !guardPhaseOK(o.Op, j.Phase):
		return false, false, "der Auftrag ist inzwischen bei einem anderen Schritt"
	}
	if o.SelfRole == Active {
		// Am aktiven Server spielt nur „alle nacheinander“ bei sich selbst ein.
		if j.Kind != UpdateSequential || j.First != o.Self {
			return false, false, "dieser Server ist inzwischen der aktive"
		}
		if !o.Partner.Seen {
			return false, true, "der Partner ist nicht erreichbar"
		}
		if o.Partner.Role == Active {
			return false, false, "beide Server sind aktiv"
		}
		return true, false, ""
	}
	// Auftrag des aktiven Partners an diesen (passiven) Server
	switch {
	case o.SelfRole != Passive:
		// Abgeschaltet oder in der Wiedereingliederung: meist vorübergehend.
		return false, o.SelfRole == Fenced || o.SelfRole == Rejoin, "dieser Server ist nicht passiv"
	case !o.Partner.Seen:
		return false, true, "der steuernde Server ist nicht erreichbar"
	case o.Partner.Role != Active || o.Partner.Term != o.Term:
		return false, true, "der Partner ist nicht (mehr) der aktive Server"
	case o.PartnerLead != o.JobID && !(o.Op == OpRollback && j.Phase == UpFailed):
		return false, true, "der aktive Server führt diesen Auftrag nicht (mehr)"
	}
	return true, false, ""
}

// guardPhaseOK: Passt der Schritt des Laufs noch zur Phase des Auftrags?
func guardPhaseOK(op string, p UpdatePhase) bool {
	switch op {
	case OpInstall, OpInstallNoRestart:
		switch p {
		case UpPrepare, UpVerifyPrep, UpCountdown, UpLocked, UpVerifyNew, UpRelease, UpFollow:
			return true
		}
		return false
	case OpRollback:
		return p == UpRollback || p == UpFailed
	case OpReinit:
		return p == UpFollow
	}
	return false
}
