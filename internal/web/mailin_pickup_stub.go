package web

// Platzhalter bis zum Paket E1 (Abholung per Microsoft Graph): Die Einrichtung ist schon bedienbar, geholt wird noch nichts.

import (
	"context"
	"errors"
)

var errMailinPickupLater = errors.New("Die Abholung per Microsoft Graph folgt in einem späteren Paket.")

func (h *Handler) mailinCheck(ctx context.Context, mb mailinMailbox) error { return errMailinPickupLater }

func (h *Handler) mailinRun(ctx context.Context, mb mailinMailbox) (int, error) {
	return 0, errMailinPickupLater
}

func (h *Handler) mailinTestMail(ctx context.Context, mb mailinMailbox, to string) error {
	return errMailinPickupLater
}

func (h *Handler) StartMailIn(ctx context.Context) {}