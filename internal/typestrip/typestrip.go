// Package typestrip turns a TypeScript module into the JavaScript a browser runs, by removing its types.
package typestrip

import (
	"errors"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// Module is one TypeScript file as JavaScript, with the source map that leads back to what was written.
type Module struct {
	Code []byte
	Map  []byte
}

// Each file is read on its own, so an import says itself whether it is a type: verbatimModuleSyntax keeps every other
// import, including one whose names the file never uses.
const compilerOptions = `{"compilerOptions":{"verbatimModuleSyntax":true,"useDefineForClassFields":true}}`

// Strip removes the types from source; the source map shows the file as name, and a browser finds that map at mapURL.
func Strip(name, mapURL string, source []byte) (Module, error) {
	result := api.Transform(string(source), api.TransformOptions{
		Loader:      api.LoaderTS,
		Target:      api.ESNext,
		Charset:     api.CharsetUTF8,
		Sourcefile:  name,
		Sourcemap:   api.SourceMapExternal,
		TsconfigRaw: compilerOptions,
		LogLevel:    api.LogLevelSilent,
	})
	if len(result.Errors) > 0 {
		lines := api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})
		return Module{}, errors.New(strings.TrimSpace(strings.Join(lines, "")))
	}
	code := append(result.Code, "//# sourceMappingURL="+mapURL+"\n"...)
	return Module{Code: code, Map: result.Map}, nil
}
