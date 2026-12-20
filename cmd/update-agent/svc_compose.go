package main

// Zusatzdienste: reine Rechenteile der Updates – Änderung der Image-Zeile einer Compose-Datei, Auswahl der zu
// sichernden Ordner, Prüfung von Namen und Pfaden. Kein Zugriff auf Docker oder Dateien (Vorbild: svc_logic.go).
// Alles, was später als Argument eines Programms dient, wird hier geprüft: kein „-“ am Anfang, keine Steuerzeichen,
// keine Pfade außerhalb dessen, was der Agent selbst erkannt hat.

import (
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// svcDockerVolumeRoot: Ort der Volumes von Docker (Standard). Liegt ein Volume woanders, wird es nicht gesichert und
// der Dienst nicht automatisch aktualisiert.
const svcDockerVolumeRoot = "/var/lib/docker/volumes/"

// svcSafeName: Namen von Containern, Compose-Projekten und -Diensten, die als Argument verwendet werden.
func svcSafeName(s string) bool { return svcNameRe.MatchString(s) }

// svcSafePath: ein sauberer, absoluter Pfad aus druckbarem ASCII ohne Leerzeichen-Tricks (svcCleanAbs) und ohne „-“ am
// Anfang (steht immer hinter einem absoluten „/“, die Prüfung schützt trotzdem gegen Fehler beim Zusammenbau).
func svcSafePath(p string) bool {
	if !svcCleanAbs(p) {
		return false
	}
	for _, r := range p {
		if svcUnsafeRune(r) {
			return false
		}
	}
	return true
}

// svcForbiddenData: Orte, die nie gesichert oder zurückgespielt werden (Systemordner, Wurzel).
// Dazu Orte, die mit anderen geteilt werden (Heimordner, Freigaben, Daten des PDH und seiner Sicherungen, Datenbanken des
// Servers): Würde der Rückfall dort „leeren und zurückspielen“, gingen Änderungen anderer verloren.
var svcForbiddenData = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/proc", "/sys", "/dev", "/run", "/root", "/var/run",
	"/home", "/mnt", "/media", "/srv/pdh-nas", "/var/lib/pdh", "/var/lib/pdh-dr", "/var/lib/docker", "/var/lib/postgresql", "/var/lib/mysql"}

// svcEnvExtDB: sagt diese Umgebungsangabe („NAME=Wert“), dass die Datenbank außerhalb des Dienstes liegt? Es zählt nur
// die Antwort, der Wert wird nie weitergegeben: DB_TYPE ≠ sqlite oder ein Datenbank-Rechner (DB_POSTGRESDB_HOST usw.).
func svcEnvExtDB(e string) bool {
	k, v, ok := strings.Cut(e, "=")
	if !ok {
		return false
	}
	switch {
	case k == "DB_TYPE" || k == "DB_TYPE_FILE":
		t := strings.ToLower(strings.TrimSpace(v))
		return k == "DB_TYPE_FILE" || (t != "" && !strings.HasPrefix(t, "sqlite"))
	case strings.HasPrefix(k, "DB_POSTGRESDB_") || strings.HasPrefix(k, "DB_MYSQLDB_") || strings.HasPrefix(k, "DB_MARIADB_"):
		return strings.HasSuffix(k, "_HOST") || strings.HasSuffix(k, "_HOST_FILE")
	}
	return false
}

// svcPgDBRe: Name einer lokalen Postgres-Datenbank, die das PDH sichern darf (nie ein Name mit Sonderzeichen).
var svcPgDBRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

// svcPgSystemDB: Datenbanken, die nie gesichert oder überschrieben werden.
var svcPgSystemDB = map[string]bool{"postgres": true, "template0": true, "template1": true}

// svcIsN8NImage: Der Postgres-Weg gilt nur für n8n (Image n8nio/n8n); jeder andere Dienst bleibt extern.
func svcIsN8NImage(image string) bool {
	r, ok := svcParseImage(image)
	return ok && r.Repo == "n8nio/n8n"
}

// svcLocalPG wertet die DB_*-Umgebungsangaben eines Dienstes (Namen mit Wert, ohne das Kennwort) aus: Ist es n8n mit
// Postgres auf diesem Server, kommen Datenbankname, Rolle und Port zurück. Der Rechnername zählt aus Sicht des
// Containers: „localhost“, „127.0.0.1“ und „::1“ meinen nur mit Host-Netz den Server; „host.docker.internal“ nur mit
// Host-Netz oder Eintrag „host-gateway“ (extra_hosts); die Bridge-Adresse 172.17.0.1 immer. Ein Kennwort wird nie gelesen.
// ok=false: extern oder nicht eindeutig.
func svcLocalPG(env map[string]string, hostNet bool, extraHosts []string) (db, user string, port int, ok bool) {
	if strings.ToLower(strings.TrimSpace(env["DB_TYPE"])) != "postgresdb" {
		return "", "", 0, false
	}
	for k := range env {
		if strings.HasSuffix(k, "_FILE") || strings.HasPrefix(k, "DB_MYSQLDB_") || strings.HasPrefix(k, "DB_MARIADB_") {
			return "", "", 0, false
		}
	}
	local := false
	switch strings.ToLower(strings.TrimSpace(env["DB_POSTGRESDB_HOST"])) {
	case "127.0.0.1", "localhost", "::1":
		local = hostNet
	case "host.docker.internal":
		local = hostNet
		for _, h := range extraHosts {
			if v, has := strings.CutPrefix(strings.ToLower(strings.TrimSpace(h)), "host.docker.internal:"); has && (v == "host-gateway" || v == "172.17.0.1") {
				local = true
			}
		}
	case "172.17.0.1":
		local = true
	}
	if !local {
		return "", "", 0, false
	}
	db, user = env["DB_POSTGRESDB_DATABASE"], env["DB_POSTGRESDB_USER"]
	if !svcPgDBRe.MatchString(db) || svcPgSystemDB[db] || !svcPgDBRe.MatchString(user) {
		return "", "", 0, false
	}
	port = 5432
	if p, has := env["DB_POSTGRESDB_PORT"]; has {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 1 || n > 65535 {
			return "", "", 0, false
		}
		port = n
	}
	return db, user, port, true
}

// svcDataPathOK: darf dieser Ordner gesichert und im Fehlerfall geleert und zurückgespielt werden? repo = Ordner des PDH
// (nie ein Datenordner eines Dienstes: die Arbeitskopie von code-server).
func svcDataPathOK(p, repo string) bool {
	if !svcSafePath(p) || strings.Count(p, "/") < 3 { // „/srv/x“ ist das Mindeste, nie „/“ oder „/srv“
		return false
	}
	if rest, ok := strings.CutPrefix(p, svcDockerVolumeRoot); ok { // Volume im Standardordner von Docker
		name, tail, _ := strings.Cut(rest, "/")
		return svcSafeName(name) && tail == "_data"
	}
	for _, f := range svcForbiddenData {
		if p == f || strings.HasPrefix(p, f+"/") {
			return false
		}
	}
	if repo != "" && (p == repo || strings.HasPrefix(p, repo+"/") || strings.HasPrefix(repo, p+"/")) {
		return false
	}
	return true
}

// svcBackupItem: ein gesicherter Ordner (Quelle auf dem Host, Archiv in der Sicherung).
type svcBackupItem struct {
	Src string `json:"src"`
	Tar string `json:"tar"`
}

// svcPickMounts wählt die Ordner, die vor dem Austausch gesichert werden: nur beschreibbare Volumes im Standardordner
// von Docker und beschreibbare Ordner (bind), die wirklich Ordner sind. Dateien und Sockets (z. B. docker.sock) sind
// keine Daten und bleiben außen vor; die Arbeitskopie des PDH (code-server) ebenso. Problem ≠ "": der Dienst lässt sich
// nicht sicher sichern – dann wird nicht aktualisiert.
func svcPickMounts(ms []svcMount, repo string, isDir func(string) (exists, dir bool), notReal func(string) bool) (src []string, problem string) {
	seen := map[string]bool{}
	for _, m := range ms {
		if !m.RW {
			continue
		}
		switch m.Type {
		case "volume":
			if !svcSafeName(m.Name) || m.Source != svcDockerVolumeRoot+m.Name+"/_data" {
				return nil, "Ein Volume liegt nicht im Standardordner von Docker – es lässt sich nicht sicher sichern"
			}
		case "bind":
			if !svcSafePath(m.Source) {
				return nil, "Ein eingebundener Ordner hat einen ungewöhnlichen Pfad – er lässt sich nicht sicher sichern"
			}
			if repo != "" && (m.Source == repo || strings.HasPrefix(m.Source, repo+"/") || strings.HasPrefix(repo, m.Source+"/")) {
				continue // die Arbeitskopie des PDH gehört nicht zu den Daten des Dienstes
			}
			ex, dir := isDir(m.Source)
			if !ex {
				return nil, "Ein eingebundener Ordner fehlt auf dem Server – er lässt sich nicht sichern"
			}
			if notReal != nil && notReal(m.Source) {
				return nil, "Ein eingebundener Ordner ist (oder liegt hinter) einem Symlink – er lässt sich nicht sicher sichern und zurückspielen"
			}
			if !dir {
				continue // Datei oder Socket (z. B. docker.sock): keine Daten zum Sichern
			}
			if !svcDataPathOK(m.Source, repo) {
				return nil, "Ein eingebundener Ordner liegt an einem Ort, den das PDH nicht sichert"
			}
		default:
			continue
		}
		if !seen[m.Source] {
			seen[m.Source] = true
			src = append(src, m.Source)
		}
	}
	sort.Strings(src)
	return src, ""
}

// ── Image-Zeile der Compose-Datei ─────────────────────────────────────────

// svcComposeEdit ersetzt in content die Zeile „image: <old>“ des Dienstes service durch „image: <new>“. ok=false, wenn
// der Dienst nicht eindeutig gefunden wird, er mehr als eine image-Zeile hat oder die Zeile nicht genau den erwarteten
// Text trägt (z. B. eine Variable). Der Rest der Datei bleibt Byte für Byte erhalten (auch Zeilenenden).
func svcComposeEdit(content, service, old, newImage string) (string, bool) {
	if !svcSafeName(service) || old == "" || newImage == "" || strings.ContainsAny(newImage, "\r\n") {
		return "", false
	}
	lines := strings.SplitAfter(content, "\n")
	start := -1
	for i, l := range lines {
		if strings.TrimRight(l, " \t\r\n") == "services:" {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	// Einrückung der Dienstnamen: die der ersten Zeile unter „services:“
	sind := -1
	for i := start + 1; i < len(lines) && sind < 0; i++ {
		if t := strings.TrimSpace(lines[i]); t != "" && !strings.HasPrefix(t, "#") {
			sind = indentOf(lines[i])
		}
	}
	if sind <= 0 {
		return "", false
	}
	hdr := regexp.MustCompile(`^(\s+)` + regexp.QuoteMeta(service) + `:\s*(#.*)?\r?\n?$`)
	var hi, hind = -1, 0
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
		if strings.TrimSpace(l) != "" && !strings.HasPrefix(strings.TrimSpace(l), "#") && indentOf(l) == 0 {
			break // nächster Abschnitt auf oberster Ebene
		}
		if m := hdr.FindStringSubmatch(l); m != nil && len(m[1]) == sind {
			if hi >= 0 {
				return "", false // doppelt
			}
			hi, hind = i, len(m[1])
		}
	}
	if hi < 0 {
		return "", false
	}
	imgRe := regexp.MustCompile(`^(\s+image:\s*)(["']?)` + regexp.QuoteMeta(old) + `(["']?)(\s*(#.*)?\r?\n?)$`)
	anyImg := regexp.MustCompile(`^\s+image:`)
	hit, imgs := -1, 0
	for i := hi + 1; i < len(lines); i++ {
		l := lines[i]
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(t, "#") && indentOf(l) <= hind {
			break
		}
		if indentOf(l) == hind+indentStep(lines, hi, hind) && anyImg.MatchString(l) {
			imgs++
			if m := imgRe.FindStringSubmatch(l); m != nil && m[2] == m[3] {
				hit = i
			}
		}
	}
	if imgs != 1 || hit < 0 {
		return "", false
	}
	lines[hit] = imgRe.ReplaceAllString(lines[hit], "${1}${2}"+strings.ReplaceAll(newImage, "$", "$$")+"${3}${4}")
	return strings.Join(lines, ""), true
}

func indentOf(l string) int {
	n := 0
	for _, r := range l {
		if r != ' ' && r != '\t' {
			break
		}
		n++
	}
	return n
}

// indentStep: Einrückung der Schlüssel unter dem Dienst (aus der ersten nicht leeren Zeile danach).
func indentStep(lines []string, hi, hind int) int {
	for i := hi + 1; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		if d := indentOf(lines[i]) - hind; d > 0 {
			return d
		}
		return 2
	}
	return 2
}

// svcComposeFilesOK: Dateien des Projekts, die das PDH lesen und ändern darf: sauber, absolut, im Arbeitsordner.
func svcComposeFilesOK(wd string, files []string) bool {
	if !svcSafePath(wd) || len(files) == 0 {
		return false
	}
	for _, f := range files {
		if !svcSafePath(f) || !strings.HasPrefix(f, wd+"/") || path.Dir(f) != wd {
			return false
		}
	}
	return true
}

// svcPlanComposeEdit sucht die eine Datei, in der die Image-Zeile des Dienstes steht, und liefert deren neuen Inhalt.
func svcPlanComposeEdit(contents map[string]string, files []string, service, old, newImage string) (file, edited string, ok bool) {
	for _, f := range files {
		if e, hit := svcComposeEdit(contents[f], service, old, newImage); hit {
			if file != "" {
				return "", "", false // in zwei Dateien: nicht eindeutig
			}
			file, edited = f, e
		}
	}
	return file, edited, file != ""
}
