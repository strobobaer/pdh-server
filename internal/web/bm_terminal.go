package web

import "net/http"

// Betriebsmittelausgabe am Terminal und Bestellungen (Teile 2 und 3) hängen sich hier an die Seite.

// bmTerminalActor: wer bucht am Terminal?
func (h *Handler) bmTerminalActor(r *http.Request) (string, bool) { return "", false }

// bmExtraTabs: zusätzliche Reiter (Terminal-Lager, Bestellungen, Übersicht) und ob sie allein den Zugang zur Seite erlauben.
func (h *Handler) bmExtraTabs(r *http.Request) ([]bmTab, bool) { return nil, false }

// bmExtraLoad lädt die Daten der zusätzlichen Reiter.
func (h *Handler) bmExtraLoad(r *http.Request, d *BMData, fail func(string, error)) {}
