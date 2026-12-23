package messenger

import (
	"context"
	"strconv"
	"sync"
)

// Fake ist ein Anbieter für Tests: sammelt gesendete Nachrichten, liefert vorgegebene Eingänge.
type Fake struct {
	mu      sync.Mutex
	Sent    []FakeMsg
	Inbox   []Update
	FailErr error // wird bei Send zurückgegeben
	Photos  []FakePhoto
	// FailPhotoErr wird bei SendPhoto zurückgegeben
	FailPhotoErr error
	n       int
}

type FakeMsg struct{ To, Text string }

// FakePhoto: ein gesendetes Bild (Empfänger, Größe in Bytes).
type FakePhoto struct {
	To   string
	Size int
}

// SendPhoto sammelt das Bild; FailPhotoErr lässt das Senden scheitern.
func (f *Fake) SendPhoto(_ context.Context, to string, jpeg []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailPhotoErr != nil {
		return "", f.FailPhotoErr
	}
	f.n++
	f.Photos = append(f.Photos, FakePhoto{to, len(jpeg)})
	return strconv.Itoa(f.n), nil
}

// PhotoList: Kopie der gesendeten Bilder.
func (f *Fake) PhotoList() []FakePhoto {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakePhoto(nil), f.Photos...)
}

func (f *Fake) Kind() string { return "fake" }

func (f *Fake) Me(context.Context) (BotInfo, error) { return BotInfo{ID: 1, Username: "fake_bot"}, nil }

func (f *Fake) Send(_ context.Context, to, text string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailErr != nil {
		return "", f.FailErr
	}
	f.n++
	f.Sent = append(f.Sent, FakeMsg{to, text})
	return strconv.Itoa(f.n), nil
}

func (f *Fake) Updates(_ context.Context, offset int64, _ int) ([]Update, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Update
	for _, u := range f.Inbox {
		if u.ID >= offset {
			out = append(out, u)
		}
	}
	return out, nil
}

// Messages: Kopie der gesendeten Nachrichten.
func (f *Fake) Messages() []FakeMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeMsg(nil), f.Sent...)
}
