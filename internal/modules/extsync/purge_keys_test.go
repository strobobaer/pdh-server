package extsync

import (
	"context"
	"errors"
	"testing"
)

func TestSourceKeysIgnoresWindowAndPages(t *testing.T) {
	f := newInFix(t, fixOpt{})
	for i := int64(1); i <= 2500; i++ {
		f.row(i, "K", "hoch", "offen")
	}
	f.p.WindowDays = 1
	keys, err := SourceKeys(context.Background(), f.p, f.ff, f.d, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2500 || !keys[EncodeKey([]string{"2500"})] || !keys[EncodeKey([]string{"1"})] {
		t.Fatalf("Schlüssel: %d", len(keys))
	}
	miss := MissingKeys([]string{EncodeKey([]string{"1"}), EncodeKey([]string{"9999"})}, keys)
	if len(miss) != 1 || miss[0] != EncodeKey([]string{"9999"}) {
		t.Fatalf("fehlend: %v", miss)
	}
}

func TestSourceKeysIncomplete(t *testing.T) {
	f := newInFix(t, fixOpt{})
	for i := int64(1); i <= 1500; i++ {
		f.row(i, "K", "hoch", "offen")
	}
	f.ff.failQuery[2] = errors.New("Verbindung weg")
	keys, err := SourceKeys(context.Background(), f.p, f.ff, f.d, nil)
	if !errors.Is(err, ErrKeysIncomplete) || keys != nil {
		t.Fatalf("erwartet ErrKeysIncomplete, bekam %v %v", len(keys), err)
	}
}
