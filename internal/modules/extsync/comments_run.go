package extsync

import (
	"context"
	"strings"
	"time"

	"pdh/pkg/database"
)

// Kommentare einlesen (Entwurf 3.7). Jeder echte Lauf holt nach den Zeilen die
// Kommentare zu ALLEN verknüpften Vorgängen, auch zu erledigten und
// archivierten (0.82.174): Ein neuer Kommentar ändert die Meldung nicht, mit
// einer Änderungsspalte würde sie sonst nie wieder gelesen. Stapel von
// commentLinkBatch Verknüpfungen, je Stapel:
//
//   - EINE Abfrage in sync_links.
//   - EINE Abfrage in die Kommentartabelle für alle Nummern des Stapels.
//   - Zwei Abfragen zu schon übernommenen und selbst gesendeten Kommentaren.
//   - Nur je NEUEM oder geändertem Kommentar: vormerken (sync_comment_imports),
//     eintragen, vormerken abschließen. Scheitert der Eintrag, wird die
//     Vormerkung zurückgenommen – der nächste Lauf holt ihn nach.
//
// Kommentare sind Beiwerk: ein Fehler hier hält den Lauf nicht an, sondern steht
// als Hinweis im Lauf.

// commentOwnAuthor: Verfasser, den das Hinausschreiben selbst setzt, wenn es
// keinen Benutzernamen kennt (commentValues). Solche Kommentare kommen nicht
// herein – sie sind die eigene Spur im Fremdsystem.
const commentOwnAuthor = "PDH"

// importAllComments holt die Kommentare aller Verknüpfungen des Profils. Ein
// Fehler beim Lesen beendet nur diesen Durchlauf, nie den Lauf; Fehler gibt es
// nur, wenn der Lauf abgebrochen wird.
func (r *inboundRun) importAllComments(ctx context.Context, f Foreign) error {
	if !r.commentsReadable(ctx, f) {
		return nil
	}
	after := ""
	for {
		if err := stopped(ctx); err != nil {
			return err
		}
		links, err := r.in.Store.CommentLinks(ctx, r.p.ID, after, commentLinkBatch)
		if err != nil {
			r.hint("comment", "Kommentare: "+database.UserError(err).Error())
			return nil
		}
		if len(links) == 0 {
			return nil
		}
		after = links[len(links)-1].ID
		keys := make([]string, 0, len(links))
		byKey := make(map[string]*Link, len(links))
		for i := range links {
			l := &links[i]
			kv, err := DecodeKey(l.ForeignKey)
			if err != nil || len(kv) != 1 || strings.TrimSpace(kv[0]) == "" {
				continue
			}
			keys = append(keys, strings.TrimSpace(kv[0]))
			byKey[l.ForeignKey] = l
		}
		if len(keys) > 0 {
			page, ok := r.commentsForLinks(ctx, f, keys, byKey)
			if !ok {
				return nil
			}
			if !r.importComments(ctx, page) {
				return nil
			}
		}
		if len(links) < commentLinkBatch {
			return nil
		}
	}
}

// importComments trägt neue Kommentare eines Stapels ein und zieht geänderte
// nach. false: abbrechen (Vormerken scheitert, Hinweis steht im Lauf).
func (r *inboundRun) importComments(ctx context.Context, page pageComments) bool {
	for _, c := range page.comments {
		link := page.links[encodeSingle(c.ForeignKey)]
		if link == nil || link.RefID == nil {
			continue // zu dieser Meldung gibt es (noch) keinen PDH-Datensatz
		}
		if strings.EqualFold(strings.TrimSpace(c.Author), commentOwnAuthor) {
			continue // eigener Kommentar im Fremdsystem
		}
		kind := linkRefType(link, r.p)
		target := r.targetOf(link.RefType)
		if ci := page.imported[link.ID][c.Key]; ci != nil {
			// Schon übernommen: das Ziel bleibt (Festlegung 7 – umstellen nur
			// rückwirkend); geänderter Text wird nachgezogen.
			r.commentChanged(ctx, target, link, ci, c)
			continue
		}
		want := EffectiveCommentTarget(kind, MatchComment(r.p.CommentRules, c.Row))
		already, err := r.in.Store.ClaimCommentImport(ctx, r.p.ID, link.ID, c, want)
		if err != nil {
			r.hint("comment", "Kommentar nicht vorgemerkt: "+database.UserError(err).Error())
			return false
		}
		if already {
			continue
		}
		if target == nil {
			_ = r.in.Store.ReleaseCommentImport(ctx, link.ID, c.Key)
			continue
		}
		id, err := target.AddImported(r.commentSilent(ctx, c), *link.RefID, c, want, r.in.SystemUser)
		if err != nil {
			_ = r.in.Store.ReleaseCommentImport(ctx, link.ID, c.Key)
			r.hint("comment", "Kommentar nicht eingetragen: "+database.UserError(err).Error())
			continue
		}
		if err := r.in.Store.FinishCommentImport(ctx, link.ID, c.Key, id); err != nil {
			r.hint("comment", "Kommentar nicht vermerkt: "+database.UserError(err).Error())
		}
		r.commentsIn++
	}
	return true
}

// pageComments: die Kommentare einer Seite samt Verknüpfungen und schon
// übernommenen Kommentaren (je eine Abfrage).
type pageComments struct {
	comments []ImportedComment
	links    map[string]*Link
	imported map[string]map[string]*CommentImport
}

// commentsReadable: gibt es eine vollständige Kommentartabelle, und lässt sich
// ihr Aufbau lesen (sonst Hinweis im Lauf)?
func (r *inboundRun) commentsReadable(ctx context.Context, f Foreign) bool {
	ct := r.p.CommentTable
	if ct == nil || ct.Table == "" || ct.FKColumn == "" || ct.TextColumn == "" || r.paused {
		return false
	}
	// Kommentare hängen am EINEN Schlüsselwert der Meldung; bei zusammengesetztem
	// Schlüssel sagt das Paket nichts (wie beim Hinausschreiben).
	if len(r.p.KeyColumns) != 1 {
		return false
	}
	if r.commentChild == nil {
		child, err := f.Describe(ctx, ct.Schema, ct.Table)
		if err != nil {
			r.hint("comment", "Kommentartabelle nicht lesbar: "+err.Error())
			return false
		}
		r.commentChild = child
	}
	return true
}

// readPageComments liest die Kommentare zu den Meldungen einer Seite
// (rückwirkendes Anwenden). ok = false: nichts zu tun oder ein Fehler (steht als
// Hinweis im Lauf).
func (r *inboundRun) readPageComments(ctx context.Context, f Foreign, rows []map[string]any) (pageComments, bool) {
	var pc pageComments
	if !r.commentsReadable(ctx, f) {
		return pc, false
	}
	keys := r.pageCommentKeys(rows)
	if len(keys) == 0 {
		return pc, false
	}
	// Die Verknüpfungen tragen den Schlüssel in der Form von EncodeKey (bis
	// 0.82.100 wurde hier der blanke Wert gesucht und nie eine gefunden).
	enc := make([]string, 0, len(keys))
	for _, k := range keys {
		enc = append(enc, encodeSingle(k))
	}
	links, err := r.in.Store.LinksForKeys(ctx, r.p.ID, enc)
	if err != nil {
		r.hint("comment", "Kommentare: Verknüpfungen nicht lesbar: "+err.Error())
		return pc, false
	}
	return r.commentsForLinks(ctx, f, keys, links)
}

// commentsForLinks liest die Kommentare zu den Nummern keys, deren
// Verknüpfungen links sind (Schlüssel: EncodeKey).
func (r *inboundRun) commentsForLinks(ctx context.Context, f Foreign, keys []string, links map[string]*Link) (pageComments, bool) {
	var pc pageComments
	ct := r.p.CommentTable
	comments, err := ReadComments(ctx, f, r.d, r.commentChild, ct, keys, r.fLoc, CommentRuleColumns(r.p.CommentRules))
	if err != nil {
		r.hint("comment", "Kommentare nicht lesbar: "+err.Error())
		return pc, false
	}
	if len(comments) == 0 {
		// Seite ohne Kommentare: weder Vermerke noch Warteliste abfragen.
		return pageComments{links: links}, true
	}
	linkIDs := make([]string, 0, len(links))
	for _, l := range links {
		if l.RefID != nil {
			linkIDs = append(linkIDs, l.ID)
		}
	}
	imported, err := r.in.Store.CommentImports(ctx, linkIDs)
	if err != nil {
		r.hint("comment", "Kommentare: "+database.UserError(err).Error())
		return pc, false
	}
	sent, err := r.in.Store.SentCommentTexts(ctx, linkIDs)
	if err != nil {
		r.hint("comment", "Kommentare: "+database.UserError(err).Error())
		return pc, false
	}
	// Kommentare, die das PDH selbst ins Fremdsystem geschrieben hat, kommen nicht
	// zurück (auch nicht die vor 0.82.101 geschriebenen): gleicher Text an derselben
	// Verknüpfung wie ein gesendeter Eintrag der Warteliste – auch gekürzt, wie der
	// Ausgang ihn kürzt.
	var textCol *Column
	if c, ok := findColumn(r.commentChild, ct.TextColumn); ok {
		textCol = c
	}
	keep := comments[:0]
	for _, c := range comments {
		if l := links[encodeSingle(c.ForeignKey)]; l != nil && sentByPDH(r.d, textCol, c.Text, sent[l.ID]) {
			continue
		}
		keep = append(keep, c)
	}
	return pageComments{comments: keep, links: links, imported: imported}, true
}

// sentByPDH: ist text einer der Kommentare, die das PDH an diese Verknüpfung
// geschrieben hat (ganz oder so gekürzt, wie der Ausgang ihn für die Textspalte kürzt)?
func sentByPDH(d Dialect, textCol *Column, text string, sent []string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	for _, s := range sent {
		if strings.TrimSpace(s) == text {
			return true
		}
		if d == nil || textCol == nil {
			continue
		}
		// Hinten gekürzt wie jeder Kommentar, vorn gekürzt wie der Lösungskommentar.
		if strings.TrimSpace(d.TruncateText(*textCol, s)) == text || strings.TrimSpace(truncateHistory(d, *textCol, s)) == text {
			return true
		}
	}
	return false
}

// commentSilent: Kommentare mit einer Zeit vor dem Stichtag (commentCutoff) und
// Kommentare ohne Zeit kommen still herein – ohne Benachrichtigung. Sonst brächte
// der erste Lauf nach dem Update (vorher kam kein Kommentar herein) die ganze
// Geschichte als Hinweise. Kommentare ohne Zeitspalte melden sich deshalb nie.
func (r *inboundRun) commentSilent(ctx context.Context, c ImportedComment) context.Context {
	if IsSilent(ctx) || !c.AtOK || c.At.Before(commentCutoff(r.cutoff, r.p)) {
		return WithSilent(ctx)
	}
	return ctx
}

// commentCutoff: Stichtag stiller Kommentare – der Stichtag des Profils
// (NotifyFrom bzw. Tagesbeginn, wie bei rückwirkenden Meldungen) oder, wenn
// später, CommentsFrom (Migration 247: Zeitpunkt des Updates bei schon scharfen
// Profilen – ihr NotifyFrom kann Wochen zurückliegen).
func commentCutoff(cutoff time.Time, p *Profile) time.Time {
	if p != nil && p.CommentsFrom != nil && p.CommentsFrom.After(cutoff) {
		return *p.CommentsFrom
	}
	return cutoff
}

// commentChanged zieht geänderten Text eines schon übernommenen Kommentars nach
// (Entwurf Abschnitt 7: „geänderter Text ändert den Eintrag mit“). Erkannt wird
// das nur bei einem echten Schlüssel der Kommentartabelle – ein Prüfwert-
// Schlüssel ändert sich mit dem Text (dann ist es ein neuer Kommentar, der alte
// bleibt). Zeilen von vor 0.82.101 haben keinen Prüfwert: er wird ohne Änderung
// nachgetragen (was damals übernommen wurde, ist nicht bekannt).
func (r *inboundRun) commentChanged(ctx context.Context, target Target, link *Link, ci *CommentImport, c ImportedComment) {
	if ci.TextHash == commentTextHash(c) || r.opt.Dry {
		return // unverändert; im Trockenlauf wird nichts geschrieben
	}
	if ci.TextHash == "" {
		if err := r.in.Store.SetCommentImport(ctx, link.ID, c, ci.Target); err != nil {
			r.hint("comment", err.Error())
		}
		return
	}
	if target == nil || !commentHasRealKey(c) {
		return
	}
	if err := r.in.Store.SetCommentImport(ctx, link.ID, c, ci.Target); err != nil {
		r.hint("comment", err.Error())
		return
	}
	if err := target.UpdateImported(r.commentSilent(ctx, c), *link.RefID, ci.CommentID, c, ci.Target, r.in.SystemUser); err != nil {
		_ = r.in.Store.RestoreCommentImport(ctx, ci)
		r.hint("comment", "Geänderter Kommentar nicht übernommen: "+err.Error())
		return
	}
	r.commentsChanged++
}

// pageCommentKeys: die Schlüsselwerte einer Seite in der Form, die in der
// Kommentartabelle steht (der einzige Schlüsselwert der Verknüpfung).
func (r *inboundRun) pageCommentKeys(rows []map[string]any) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		kv, err := r.d.KeyValues(r.t, r.p.KeyColumns, row)
		if err != nil || len(kv) != 1 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// encodeSingle: derselbe Wert in der Form des Verknüpfungsschlüssels, damit
// LinksForKeys die Verknüpfung zur Nummer findet.
func encodeSingle(key string) string { return EncodeKey([]string{key}) }

// commentLinkBatch: Verknüpfungen je Stapel im Kommentar-Durchlauf.
var commentLinkBatch = 1000
