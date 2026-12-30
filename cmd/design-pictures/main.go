// Command design-pictures takes the pictures of the console's pages that docs/DESIGN.md and the design system show.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/justmike1/arbetern/internal/designsystem"
)

const (
	picturesAtOnce = 6
	longestRun     = 5 * time.Minute
)

func main() {
	root := flag.String("root", ".", "the checkout to read, and to write the pictures into")
	browser := flag.String("chrome", "", "the Chrome or Chromium to use (default: the one that is installed)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/design-pictures [flags] [picture ...]")
		flag.PrintDefaults()
	}
	flag.Parse()
	if err := run(*root, *browser, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "design-pictures:", err)
		os.Exit(1)
	}
}

func run(root, browser string, names []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, longestRun)
	defer cancel()
	gallery, err := designsystem.ReadGallery(root)
	if err != nil {
		return err
	}
	pictures, err := named(gallery.Pictures, names)
	if err != nil {
		return err
	}
	s, err := openStudio(ctx, root, browser, gallery.Themes)
	if err != nil {
		return err
	}
	defer s.close()
	work, stopped := errgroup.WithContext(ctx)
	work.SetLimit(picturesAtOnce)
	for _, p := range pictures {
		work.Go(func() error {
			if stopped.Err() != nil {
				return nil
			}
			if err := s.take(p); err != nil {
				return fmt.Errorf("%s: %w", p.File, err)
			}
			fmt.Println(p.File)
			return nil
		})
	}
	if err := work.Wait(); err != nil {
		return err
	}
	if len(names) > 0 {
		return nil
	}
	return s.everyPageTaken()
}

func nameOf(p designsystem.Picture) string {
	return strings.TrimPrefix(strings.TrimSuffix(path.Base(p.File), ".png"), "design-")
}

func named(pictures []designsystem.Picture, names []string) ([]designsystem.Picture, error) {
	if len(names) == 0 {
		return pictures, nil
	}
	known := map[string]designsystem.Picture{}
	for _, p := range pictures {
		known[nameOf(p)] = p
	}
	var out []designsystem.Picture
	for _, name := range names {
		p, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("the catalogue has no picture named %q", name)
		}
		out = append(out, p)
	}
	return out, nil
}
