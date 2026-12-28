package ui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ironpark/gvx-desktop/internal/dockerapi"
	"github.com/ironpark/gvx-desktop/internal/engine"
)

func TestImageNotice(t *testing.T) {
	t.Cleanup(func() { SetLanguage(LangEnglish) })
	seen := map[string]bool{}
	for _, lang := range languages {
		SetLanguage(lang.tag)
		for _, tc := range []struct {
			n    imageNotice
			want string // in the body, in every language
		}{
			{imageNotice{engine.ImageGone, "app:local", true}, "docker compose up -d --build"},
			{imageNotice{engine.ImageGone, "app:local", false}, "app:local"},
			{imageNotice{engine.ImageMoved, "ts:stable", false}, "ts:stable"},
			{imageNotice{engine.ImagePullFailed, "ts:stable", false}, "ts:stable"},
		} {
			title, body := tc.n.text()
			if title == "" || !strings.Contains(body, tc.want) || !strings.Contains(body, tc.n.image) {
				t.Errorf("%s %+v: %q %q", lang.tag, tc.n, title, body)
			}
			if seen[body] {
				t.Errorf("%s %+v is not translated, or says what another says: %q", lang.tag, tc.n, body)
			}
			seen[body] = true
		}
		for _, state := range []string{"", engine.ImagePulling} {
			if title, _ := (imageNotice{state: state}).text(); title != "" {
				t.Errorf("%s: a notice for %q", lang.tag, state)
			}
		}
	}
}

// A start whose request ran out while the image downloads has not failed.
func TestImageDownloads(t *testing.T) {
	for state, want := range map[string]bool{engine.ImagePulling: true, engine.ImageGone: false, "": false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `[{"Id":"other","ImageState":"pulling"},{"Id":"abc","ImageState":"`+state+`"}]`)
		}))
		c, err := dockerapi.New("tcp://" + srv.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		if imageDownloads(t.Context(), c, "abc") {
			t.Errorf("%q: a request that did not run out", state)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
		<-ctx.Done()
		if got := imageDownloads(ctx, c, "abc"); got != want {
			t.Errorf("%q: %v, want %v", state, got, want)
		}
		cancel()
		c.Close()
		srv.Close()
	}
}
