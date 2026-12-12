// Command runner-tools turns runner/tools.yaml into the install steps runner/Dockerfile runs for one architecture.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	nameRe       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	packageRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]*$`)
	varRe        = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	reserved     = []string{"TARGETARCH", "NAME", "VERSION", "INPUTS", "HOME", "PATH"}
	sessionOwned = regexp.MustCompile(`^(ARBETERN_|INPUT_|XDG_|GIT_|OPENCODE_|ANTHROPIC_|HOME$|PATH$|TMPDIR$|SHELL$|USER$)`)
)

type config struct {
	Packages      []string `yaml:"packages"`
	BuildPackages []string `yaml:"build_packages"`
	Tools         []tool   `yaml:"tools"`
}

type tool struct {
	Name       string                       `yaml:"name"`
	Version    string                       `yaml:"version"`
	Env        map[string]string            `yaml:"env"`
	Arch       map[string]map[string]string `yaml:"arch"`
	Run        string                       `yaml:"run"`
	SessionEnv map[string]string            `yaml:"session_env"`
}

func main() {
	log.SetFlags(0)
	arch := flag.String("arch", "", "architecture being built, such as arm64 or amd64")
	out := flag.String("out", "", "directory the install steps are written to")
	local := flag.String("local", "", "file whose packages and tools are added when it exists")
	inputs := flag.String("inputs", "/run/runner-inputs", "where the build mounts the runner-inputs context")
	flag.Parse()
	if *arch == "" || *out == "" || flag.NArg() != 1 {
		log.Fatal("usage: runner-tools -arch <arch> -out <dir> [-local <file>] [-inputs <dir>] <tools.yaml>")
	}
	cfg, err := load(flag.Arg(0), false)
	if err != nil {
		log.Fatal(err)
	}
	if *local != "" {
		extra, err := load(*local, true)
		if err != nil {
			log.Fatal(err)
		}
		cfg.Packages = append(cfg.Packages, extra.Packages...)
		cfg.BuildPackages = append(cfg.BuildPackages, extra.BuildPackages...)
		cfg.Tools = append(cfg.Tools, extra.Tools...)
	}
	if err := cfg.check(*arch); err != nil {
		log.Fatal(err)
	}
	if err := cfg.write(*out, *arch, *inputs); err != nil {
		log.Fatal(err)
	}
}

func load(path string, optional bool) (config, error) {
	var cfg config
	raw, err := os.ReadFile(path)
	if optional && errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var docs []config
	if err := yaml.Load(raw, &docs, yaml.WithAllDocuments(), yaml.WithKnownFields()); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	switch len(docs) {
	case 0:
		return cfg, nil
	case 1:
		return docs[0], nil
	}
	return cfg, fmt.Errorf("%s: holds %d YAML documents, not one", path, len(docs))
}

func (c config) check(arch string) error {
	for _, p := range slices.Concat(c.Packages, c.BuildPackages) {
		if !packageRe.MatchString(p) {
			return fmt.Errorf("%q is not a Debian package name", p)
		}
	}
	seen := map[string]bool{}
	for _, t := range c.Tools {
		switch {
		case !nameRe.MatchString(t.Name):
			return fmt.Errorf("tool name %q must be lowercase letters, digits and hyphens", t.Name)
		case seen[t.Name]:
			return fmt.Errorf("tool %s is listed twice", t.Name)
		case strings.TrimSpace(t.Run) == "":
			return fmt.Errorf("tool %s has no run commands", t.Name)
		case len(t.Arch) > 0 && t.Arch[arch] == nil:
			return fmt.Errorf("tool %s has no values for architecture %s", t.Name, arch)
		}
		seen[t.Name] = true
		for k := range t.Env {
			if err := checkVar(t.Name, k); err != nil {
				return err
			}
		}
		for k := range t.Arch[arch] {
			if err := checkVar(t.Name, k); err != nil {
				return err
			}
			if _, dup := t.Env[k]; dup {
				return fmt.Errorf("tool %s sets %s in both env and arch", t.Name, k)
			}
		}
	}
	_, err := c.sessionEnv()
	return err
}

func (c config) sessionEnv() (map[string]string, error) {
	out, from := map[string]string{}, map[string]string{}
	for _, t := range c.Tools {
		for k, v := range t.SessionEnv {
			switch {
			case !varRe.MatchString(k) || sessionOwned.MatchString(k):
				return nil, fmt.Errorf("tool %s: sessions set %q themselves, or it is not a variable name", t.Name, k)
			case strings.ContainsAny(v, "\x00\r\n"):
				return nil, fmt.Errorf("tool %s: the value of %s must be one line", t.Name, k)
			case from[k] != "":
				return nil, fmt.Errorf("tools %s and %s both set %s for sessions", from[k], t.Name, k)
			}
			out[k], from[k] = v, t.Name
		}
	}
	return out, nil
}

func checkVar(tool, name string) error {
	if !varRe.MatchString(name) || slices.Contains(reserved, name) {
		return fmt.Errorf("tool %s: %q is not a variable it may set", tool, name)
	}
	return nil
}

func (c config) write(out, arch, inputs string) error {
	steps := filepath.Join(out, "steps")
	if err := os.MkdirAll(steps, 0o755); err != nil {
		return err
	}
	var all, buildOnly []string
	for _, p := range slices.Concat(c.Packages, c.BuildPackages) {
		if !slices.Contains(all, p) {
			all = append(all, p)
		}
	}
	for _, p := range c.BuildPackages {
		if !slices.Contains(c.Packages, p) && !slices.Contains(buildOnly, p) {
			buildOnly = append(buildOnly, p)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "packages"), []byte(lines(all)), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "build-only"), []byte(lines(buildOnly)), 0o644); err != nil {
		return err
	}
	env, err := c.sessionEnv()
	if err != nil {
		return err
	}
	var vars []string
	for _, k := range slices.Sorted(maps.Keys(env)) {
		vars = append(vars, k+"="+env[k])
	}
	if err := os.WriteFile(filepath.Join(out, "session.env"), []byte(lines(vars)), 0o644); err != nil {
		return err
	}
	for i, t := range c.Tools {
		vars := map[string]string{"TARGETARCH": arch, "NAME": t.Name, "VERSION": t.Version, "INPUTS": inputs + "/" + t.Name}
		var b strings.Builder
		b.WriteString("#!/bin/sh\nset -eu\n")
		for _, k := range reserved[:4] {
			fmt.Fprintf(&b, "export %s=%s\n", k, quote(vars[k]))
		}
		for _, values := range []map[string]string{t.Env, t.Arch[arch]} {
			keys := make([]string, 0, len(values))
			for k := range values {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				fmt.Fprintf(&b, "export %s=%s\n", k, quote(values[k]))
			}
		}
		b.WriteString("cd \"$(mktemp -d)\"\n")
		b.WriteString(strings.TrimRight(t.Run, "\n") + "\n")
		name := filepath.Join(steps, fmt.Sprintf("%03d-%s.sh", i+1, t.Name))
		if err := os.WriteFile(name, []byte(b.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func lines(items []string) string {
	if len(items) == 0 {
		return ""
	}
	return strings.Join(items, "\n") + "\n"
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
