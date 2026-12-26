package designsystem

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

type bundleHeader struct {
	Format     int          `json:"format"`
	Namespace  string       `json:"namespace"`
	Components []headerName `json:"components"`
}

type headerName struct {
	Name string `json:"name"`
}

func (b *builder) writeScript() error {
	header := bundleHeader{Format: 4, Namespace: b.cat.Namespace}
	for _, part := range b.cat.Components {
		header.Components = append(header.Components, headerName{part.Name})
	}
	first, err := json.Marshal(header)
	if err != nil {
		return err
	}
	result := api.Build(api.BuildOptions{
		EntryPoints:   []string{b.source(sourceDir, "preview.ts")},
		Tsconfig:      b.source("tsconfig.json"),
		Bundle:        true,
		Format:        api.FormatIIFE,
		Platform:      api.PlatformBrowser,
		Target:        api.ES2022,
		LegalComments: api.LegalCommentsInline,
		Banner:        map[string]string{"js": "/* @ds-bundle: " + string(first) + " */"},
		Write:         false,
		LogLevel:      api.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		lines := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		return errors.New(strings.TrimSpace(strings.Join(lines, "")))
	}
	if len(result.OutputFiles) != 1 {
		return fmt.Errorf("the script bundle came out as %d files", len(result.OutputFiles))
	}
	code := result.OutputFiles[0].Contents
	lower := strings.ToLower(string(code))
	for _, ending := range []string{"</script", "<!--"} {
		if strings.Contains(lower, ending) {
			return fmt.Errorf("the script bundle holds %q, which would end or escape the element a page puts it in", ending)
		}
	}
	return b.put("components/bundle.js", code)
}
