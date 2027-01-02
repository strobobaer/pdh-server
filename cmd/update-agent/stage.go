package main

// Ablage von install_update.sh: Was ist gebaut, was ist eingesetzt? Der Agent liest sie nur, um einen
// unterbrochenen Auftrag richtig fortzusetzen (job.go).

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// buildStageDir: fester Ort im Skript, gehört root (Tests setzen einen eigenen).
var buildStageDir = "/var/lib/pdh-build/stage"

type stageState int

const (
	stageNone    stageState = iota // nichts bereitgelegt oder nicht feststellbar
	stageWaiting                   // bereitgelegt, bin/pdh ist noch das bisherige Programm
	stageHalf                      // bin/pdh ist neu, der Abschluss ist aber nicht durch
)

// stageOf: Stand der Ablage für target. Es zählen die Prüfsummen, nicht die Namen.
func (a *updateAgent) stageOf(target string) stageState {
	m := map[string]string{}
	for _, l := range strings.Split(readStage(".bereit"), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			m[k] = v
		}
	}
	sum := a.programSum()
	switch {
	case target == "" || m["commit"] != target || sum == "":
		return stageNone
	case sum == m["pdh_neu"]:
		return stageHalf
	case sum == m["pdh_alt"]:
		return stageWaiting
	}
	return stageNone
}

// programIs: bin/pdh ist nachweislich das Programm zu commit.
func (a *updateAgent) programIs(commit string) bool {
	c, sum, _ := strings.Cut(strings.TrimSpace(readStage(".eingesetzt")), " ")
	return commit != "" && c == commit && sum != "" && sum == a.programSum()
}

// newProgramIn: Das neue Programm steht schon in bin/pdh (evtl. noch nicht ganz abgeschlossen). Dann lief es
// womöglich und hat die Datenbank geändert: nie mehr nur das Programm zurückdrehen.
func (a *updateAgent) newProgramIn(target string) bool {
	return a.stageOf(target) == stageHalf || a.programIs(target)
}

// oldProgramIn: bin/pdh ist das bisherige Programm – auch wenn der Lauf vor dem Vermerk .eingesetzt abbrach.
func (a *updateAgent) oldProgramIn(commit string) bool {
	return a.programIs(commit) || commit != "" && keptCommit(a.programSum()) == commit
}

// keptPrograms: unverändert aufgehobene Programme, Commit → Prüfsumme. Beim Zurücksetzen hebt install_update.sh --program-back
// auch das verdrängte neue Programm auf (.vorwaerts).
func keptPrograms() map[string]string {
	kept := map[string]string{}
	for _, n := range []string{"rueckweg", "vorwaerts"} {
		c, sum, _ := strings.Cut(strings.TrimSpace(readStage("."+n)), " ")
		if c != "" && sum != "" && fileSum(filepath.Join(buildStageDir, "programm."+n)) == sum {
			kept[c] = sum
		}
	}
	return kept
}

// programKept: das Programm zu commit ist unverändert aufgehoben.
func programKept(commit string) bool { return commit != "" && keptPrograms()[commit] != "" }

// keptCommit: Commit des aufgehobenen Programms mit dieser Prüfsumme; "" = nicht aufgehoben.
func keptCommit(sum string) string {
	for c, s := range keptPrograms() {
		if s == sum {
			return c
		}
	}
	return ""
}

// installUnfinished: Der Lauf mit Neustart auf commit wurde vor seinem Ende abgebrochen. Ohne Ablage nicht
// feststellbar (false).
func installUnfinished(commit string) bool {
	if _, err := os.Stat(buildStageDir); err != nil {
		return false
	}
	return strings.TrimSpace(readStage(".built-commit")) != commit || strings.Contains(readStage(".bereit"), "commit="+commit+"\n")
}

func readStage(name string) string {
	b, err := os.ReadFile(filepath.Join(buildStageDir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

func (a *updateAgent) programSum() string { return fileSum(filepath.Join(a.repoDir, "bin", "pdh")) }

func fileSum(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
