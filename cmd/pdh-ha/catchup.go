package main

// Nachziehen und Hinweise „nächster Schritt“: Stehen die beiden Server auf
// unterschiedlichem Stand (etwa nach einer Übernahme während eines Updates),
// bringt „update start <Commit des aktiven>“ nur den passiven auf diesen Stand.

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"pdh/internal/ha"
)

// gitIsAncestor: Ist old ein Vorfahre von cur? known=false: nicht feststellbar
// (dann prüft install_update.sh auf dem Partner selbst: nur vorwärts). Tests
// ersetzen die Funktion.
var gitIsAncestor = func(repo, old, cur string) (yes, known bool) {
	if !fullCommitRe.MatchString(old) || !fullCommitRe.MatchString(cur) {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, "git", "-c", "safe.directory="+repo, "-C", repo,
		"merge-base", "--is-ancestor", old, cur).Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, true
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, true
	}
	return false, false
}

// startCatchUpLocked legt den Auftrag „nachziehen“ an. Der aktive Server wird
// nicht angefasst, es wird nicht getauscht und nichts gesperrt.
func (d *daemon) startCatchUpLocked(partner string) ([]string, error) {
	pv := d.views[partner]
	refuse := func(reason string) ([]string, error) { return nil, notReadyError{reason: reason} }
	switch {
	case !pv.seen():
		return refuse("Partner nicht erreichbar")
	case ha.Role(pv.Last.Role) != ha.Passive:
		return refuse("Der Partner ist nicht passiv – nachgezogen wird nur ein passiver Server")
	case pv.Last.Term != d.p.Term:
		return refuse("Amtszeit unterschiedlich")
	case d.busy.Load():
		return refuse("Ein anderer Vorgang läuft")
	}
	if n, ok := parseDiskHB(pv.Last.Disk); ok && n < ha.UpdateMinFree {
		return refuse("Weniger als 2 GB frei auf dem Partner")
	}
	old := pv.Last.Commit
	if yes, known := gitIsAncestor(pdhRepo(), old, d.commit); known && !yes {
		return refuse(fmt.Sprintf("Der Partner (%s) ist nicht älter als dieser Server (%s) – es wird nichts herabgestuft. Nächster Schritt: unter Ausfallschutz „Rollen tauschen“ und dann am neuen aktiven Server nachziehen", shortCommit(old), shortCommit(d.commit)))
	}
	j := ha.UpdateJob{
		ID:   "u" + d.wall().UTC().Format("20060102T150405.000"),
		Kind: ha.UpdateCatchUp, Source: srcKnopf, Target: d.commit, TargetVersion: d.version,
		OldVersion: pv.Last.Ver,
		Old:        map[string]string{d.node.ID: d.commit, partner: old},
		First:      d.node.ID, Second: partner,
	}
	if err := d.startUpdateLocked(j); err != nil {
		return nil, err
	}
	d.event("info", fmt.Sprintf("%s angelegt: nur der passive Server wird aktualisiert (%s → %s)", j.Name(), shortCommit(old), shortCommit(d.commit)))
	return []string{"Nur der passive Server wird nachgezogen – dieser Server bleibt unberührt."}, nil
}

// alreadyInstalledError (A1): nie auf einen schon laufenden Stand. Ist nur der
// Partner schon dort, sagt die Meldung, wie es weitergeht.
func (d *daemon) alreadyInstalledError(commit string) error {
	text := fmt.Sprintf("Kein neuerer Stand: %s ist schon installiert", shortCommit(commit))
	if commit != d.commit {
		text += " (auf dem Partner). Nächster Schritt: unter Ausfallschutz „Rollen tauschen“ und dann am neuen aktiven Server nachziehen"
	}
	return errors.New(text)
}

// commitDiffLocked: Stand des passiven bzw. aktiven Partners weicht ab, ohne
// dass ein Auftrag läuft. Leer = nein.
func (d *daemon) commitDiffLocked(pv peerView) string {
	if d.node.Kind != "node" || d.updateOpenLocked() || !pv.seen() || d.commit == "" || pv.Last.Commit == d.commit {
		return ""
	}
	return pv.Last.Commit
}

// catchUpLocked: Commit, mit dem der passive Partner nachgezogen werden kann.
func (d *daemon) catchUpLocked(partner string, pv peerView) string {
	if d.p.Role != ha.Active || partner == "" || d.commitDiffLocked(pv) == "" ||
		ha.Role(pv.Last.Role) != ha.Passive || pv.Last.Term != d.p.Term {
		return ""
	}
	return d.commit
}

// updateHintsLocked: dauerhafte Meldungen mit nächstem Schritt.
func (d *daemon) updateHintsLocked(views map[string]peerView) []string {
	if !d.configured || d.node.Kind != "node" {
		return nil
	}
	partner, _ := d.peerIDsLocked()
	pv := views[partner]
	var out []string
	other := ""
	if partner != "" {
		other = d.commitDiffLocked(pv)
	}
	if other != "" {
		s := fmt.Sprintf("Die Server sind auf unterschiedlichem Stand (hier %s, Partner %s). Nächster Schritt: ", shortCommit(d.commit), shortCommit(other))
		if d.catchUpLocked(partner, pv) != "" {
			s += "Ist der Partner älter, unter Ausfallschutz „Partner nachziehen“ (oder „sudo pdh-ha update start " + d.commit + "“) – dieser Server bleibt unberührt. Ist der Partner neuer, zuerst „Rollen tauschen“."
		} else {
			s += "am aktiven Server unter Ausfallschutz den Stand angleichen."
		}
		out = append(out, s)
	}
	if d.p.Maint && d.p.MaintWhy != "" {
		why := []rune(strings.TrimSpace(d.p.MaintWhy))
		if len(why) > 300 {
			why = append(why[:300], '…')
		}
		s := "Wartung wurde automatisch eingeschaltet (" + string(why) + "). Die automatische Umschaltung ist aus. Nächster Schritt: "
		healthy := partner != "" && pv.seen() && other == "" && pv.Last.Term == d.p.Term &&
			(d.p.Role == ha.Active && ha.Role(pv.Last.Role) == ha.Passive && d.mirrorSyncLocked(d.settingsLocked(), partner, pv) ||
				d.p.Role == ha.Passive && ha.Role(pv.Last.Role) == ha.Active)
		if healthy {
			s += "Beide Server sind wieder gesund – Ursache prüfen und die Wartung beenden (Ausfallschutz oder „sudo pdh-ha maintenance off“)."
		} else {
			s += "Ursache beheben, bis beide Server gesund sind, dann die Wartung beenden."
		}
		out = append(out, s)
	}
	return out
}
