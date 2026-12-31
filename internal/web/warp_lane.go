package web

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Zwei Zugänge derselben Bauart (warp.go): Handys und PCs mit angemeldeter Person, und Terminals mit eigenem Dienst-Token
// (warp_term.go). Jeder hat seinen Namen, seine Anwendung und Regel bei Cloudflare, seinen Stand und seinen Eingang; keiner lässt
// herein, was zum anderen gehört. warpLane trägt, was je Zugang getrennt ist. Alle Schritte, die einen Zugang betreffen, sind
// Methoden von warpLane; die gleichnamigen kurzen Methoden am Handler meinen den Zugang für Personen.

const (
	warpKindTerm    = "terminal"
	warpTermSetting = "warp.terminals"
)

type warpLane struct {
	*Handler
	kind      string // "" = Personen
	warpMu    *sync.Mutex
	warpStop  *atomic.Int32
	warpShut  *atomic.Int64
	warpWarn  *atomic.Value
	warpGate  *warpGateState
	warpStore func(set *warpState) (warpState, error)
}

// warpTermState: was der Handler für den Zugang der Terminals zusätzlich hält.
type warpTermState struct {
	mu    sync.Mutex
	stop  atomic.Int32
	shut  atomic.Int64
	warn  atomic.Value
	gate  warpGateState
	due   atomic.Value // string: Warnung zu den Token, "" = keine
	sweep atomic.Int64 // zuletzt nach den Token bei Cloudflare gesehen
	mixed sync.Map     // Paar vertauschter Terminals → zuletzt gemeldet

	store func(set *warpState) (warpState, error) // nur Tests
	rows  func() ([]warpTermRow, error)           // nur Tests: statt warp_terminals
}

func (h *Handler) warpDev() *warpLane {
	return &warpLane{Handler: h, warpMu: &h.warpMu, warpStop: &h.warpStop, warpShut: &h.warpShut, warpWarn: &h.warpWarn, warpGate: &h.warpGate, warpStore: h.warpStore}
}

func (h *Handler) warpTerm() *warpLane {
	t := &h.warpTerms
	return &warpLane{Handler: h, kind: warpKindTerm, warpMu: &t.mu, warpStop: &t.stop, warpShut: &t.shut, warpWarn: &t.warn, warpGate: &t.gate, warpStore: t.store}
}

func (h *Handler) warpLanes() [2]*warpLane { return [2]*warpLane{h.warpDev(), h.warpTerm()} }

func (h *warpLane) term() bool { return h.kind == warpKindTerm }

func (h *warpLane) setting() string {
	if h.term() {
		return warpTermSetting
	}
	return warpSetting
}

// other: der jeweils andere Zugang.
func (h *warpLane) other() *warpLane {
	if h.term() {
		return h.warpDev()
	}
	return h.Handler.warpTerm()
}

// warpText wählt den Satz für Personen oder Terminals.
func warpText(term bool, people, terminals string) string {
	if term {
		return terminals
	}
	return people
}

func (h *Handler) warpLoadE(ctx context.Context) (warpState, error) {
	return h.warpDev().warpLoadE(ctx)
}
func (h *Handler) warpSave(ctx context.Context, p *warpState) error {
	return h.warpDev().warpSave(ctx, p)
}
func (h *Handler) warpPeople(ctx context.Context) ([]warpPerson, error) {
	return h.warpDev().warpPeople(ctx)
}
func (h *Handler) warpHostTaken(ctx context.Context, host string) bool {
	return h.warpDev().warpHostTaken(ctx, host)
}
func (h *Handler) warpOpenStart(ctx context.Context, by, host string, ok func() error) error {
	return h.warpDev().warpOpenStart(ctx, by, host, ok)
}
func (h *Handler) warpCloseStart(ctx context.Context, why string) error {
	return h.warpDev().warpCloseStart(ctx, why)
}
func (h *Handler) warpRelease(ctx context.Context, ok func() error) error {
	return h.warpDev().warpRelease(ctx, ok)
}
func (h *Handler) warpRewrite(ctx context.Context) error        { return h.warpDev().warpRewrite(ctx) }
func (h *Handler) warpCheckNow(ctx context.Context) error       { return h.warpDev().warpCheckNow(ctx) }
func (h *Handler) warpOnce(ctx context.Context, now time.Time)  { h.warpDev().warpOnce(ctx, now) }
func (h *Handler) warpGateNow(ctx context.Context) warpGateView { return h.warpDev().warpGateNow(ctx) }
func (h *Handler) warpGateForget()                              { h.warpDev().warpGateForget() }

// warpGuard: Die allgemeine Pflege der Tunnel-Ziele lässt die Namen beider Zugänge in Ruhe.
func (h *Handler) warpGuard(ctx context.Context, host, old string) error {
	for _, l := range h.warpLanes() {
		c, err := l.warpLoadE(ctx)
		if err != nil {
			return errors.New(tr(ctxLang(ctx), "Der Stand des Zugangs für Cloudflare-Geräte ist gerade nicht lesbar. Bitte gleich noch einmal versuchen."))
		}
		if c.Active() && (cfSameHost(host, c.Host) || old != "" && cfSameHost(old, c.Host)) {
			return errors.New(tr(ctxLang(ctx), "%s gehört zum Zugang für Cloudflare-Geräte und lässt sich nur dort ändern oder entfernen (Netzwerk › Cloudflare-Geräte).", c.Host))
		}
		if slices.ContainsFunc(c.reserved(), func(n string) bool { return cfSameHost(host, n) }) {
			return errors.New(tr(ctxLang(ctx), "%s war ein Name für Cloudflare-Geräte und ist noch reserviert. Bitte zuerst dort freigeben (Netzwerk › Cloudflare-Geräte).", host))
		}
	}
	return nil
}
