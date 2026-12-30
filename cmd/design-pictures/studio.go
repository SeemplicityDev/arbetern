package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/justmike1/arbetern/console"
	"github.com/justmike1/arbetern/internal/designsystem"
)

const (
	// A page that shows its own address shows this one, not a local port that differs on every run.
	consoleHost = "arbetern.example.com"

	themesPath = "/themes"
	pageWidth  = 1280
	pageHeight = 900
	sheetWidth = 1920
)

// The clock of every picture stands at this moment, so a picture changes only when its page does.
var moment = time.Date(2026, time.December, 30, 14, 20, 0, 0, time.UTC)

var (
	//go:embed page.js
	pageScript string
	//go:embed settled.js
	settledScript string
	//go:embed themes.html
	themesPage string

	themesTemplate = template.Must(template.New("themes").Parse(themesPage))
)

type studio struct {
	root   string
	chrome *chrome
	server *httptest.Server
	themes []designsystem.Theme

	mu    sync.Mutex
	seen  map[string]bool
	sheet map[string][]byte
}

func openStudio(ctx context.Context, root, browser string, themes []designsystem.Theme) (*studio, error) {
	pages, err := console.New(os.DirFS(filepath.Join(root, "ui")), true)
	if err != nil {
		return nil, err
	}
	s := &studio{root: root, themes: themes, seen: map[string]bool{}, sheet: map[string][]byte{}}
	mux := http.NewServeMux()
	mux.Handle("/", pages)
	mux.HandleFunc(themesPath, func(w http.ResponseWriter, _ *http.Request) {
		_ = themesTemplate.Execute(w, map[string]any{"Themes": s.themes, "Path": themesPath})
	})
	mux.HandleFunc(themesPath+"/{file}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_, _ = w.Write(s.sheet[r.PathValue("file")])
	})
	s.server = httptest.NewUnstartedServer(mux)
	s.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.server.StartTLS()
	if s.chrome, err = startChrome(ctx, browser, consoleHost, s.server.Listener.Addr().String()); err != nil {
		s.server.Close()
		return nil, err
	}
	return s, nil
}

func (s *studio) close() {
	s.chrome.close()
	s.server.Close()
}

type frame struct {
	width, height int
	scale         float64
}

func (s *studio) take(p designsystem.Picture) error {
	shot, size := p.Shot, frame{pageWidth, p.Height, 2}
	if p.EveryTheme {
		if err := s.fillSheet(p.Shot); err != nil {
			return err
		}
		shot, size = designsystem.Shot{At: themesPath}, frame{sheetWidth, 0, 1}
	}
	picture, err := s.photograph(shot, size)
	if err != nil {
		return err
	}
	if picture, err = fewerColours(picture); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.root, filepath.FromSlash(p.File)), picture, 0o644)
}

func (s *studio) fillSheet(shot designsystem.Shot) error {
	var work errgroup.Group
	work.SetLimit(picturesAtOnce)
	for _, theme := range s.themes {
		for _, mode := range []string{"light", "dark"} {
			work.Go(func() error {
				themed := shot
				themed.Theme, themed.Mode = theme.ID, mode
				picture, err := s.photograph(themed, frame{pageWidth, shot.Height, 1.4})
				s.mu.Lock()
				defer s.mu.Unlock()
				s.sheet[theme.ID+"-"+mode+".png"] = picture
				return err
			})
		}
	}
	return work.Wait()
}

func (s *studio) photograph(shot designsystem.Shot, size frame) ([]byte, error) {
	t, err := s.chrome.open()
	if err != nil {
		return nil, err
	}
	defer t.close()
	with, err := json.Marshal(map[string]any{"now": moment.UnixMilli(), "theme": shot.Theme, "mode": shot.Mode, "answers": shot.Answers})
	if err != nil {
		return nil, err
	}
	height := size.height
	if height == 0 {
		height = pageHeight
	}
	stillness := []params{{"name": "prefers-reduced-motion", "value": "reduce"}, {"name": "prefers-color-scheme", "value": "light"}}
	var went struct{ ErrorText string }
	err = errors.Join(
		t.call("Page.enable", nil, nil),
		t.resize(size.width, height, size.scale),
		t.call("Emulation.setEmulatedMedia", params{"features": stillness}, nil),
		t.call("Page.addScriptToEvaluateOnNewDocument", params{"source": "(" + pageScript + ")(" + string(with) + ")"}, nil),
		t.call("Page.navigate", params{"url": "https://" + consoleHost + shot.At}, &went),
	)
	if err == nil && went.ErrorText != "" {
		err = errors.New(went.ErrorText)
	}
	if err != nil {
		return nil, err
	}
	var settled struct {
		Height int
		Page   string
	}
	if err := t.evaluate(settledScript, &settled); err != nil {
		return nil, err
	}
	if size.height == 0 {
		if err := errors.Join(t.resize(size.width, settled.Height, size.scale), t.evaluate(settledScript, &settled)); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	s.seen[settled.Page] = true
	s.mu.Unlock()
	var shown struct{ Data []byte }
	err = t.call("Page.captureScreenshot", params{"format": "png"}, &shown)
	return shown.Data, err
}

func (t *tab) resize(width, height int, scale float64) error {
	return t.call("Emulation.setDeviceMetricsOverride", params{"width": width, "height": height, "deviceScaleFactor": scale, "mobile": false}, nil)
}

func (s *studio) everyPageTaken() error {
	t, err := s.chrome.open()
	if err != nil {
		return err
	}
	defer t.close()
	if err := t.call("Page.navigate", params{"url": "https://" + consoleHost + "/ui/design/"}, nil); err != nil {
		return err
	}
	var pages []string
	if err := t.evaluate(`import('/ui/js/routes.js').then(routes => Object.keys(routes.PAGES))`, &pages); err != nil {
		return err
	}
	missing := slices.DeleteFunc(pages, func(page string) bool { return s.seen[page] })
	if len(missing) > 0 {
		return fmt.Errorf("no picture in the catalogue shows these pages: %s", strings.Join(missing, ", "))
	}
	return nil
}
