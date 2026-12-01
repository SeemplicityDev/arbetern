# Pre-commit hooks

Applies to every commit you make to a repository, in a checkout or through the file tools.

- Before the first commit, read the repository's hook configuration at its root: .pre-commit-config.yaml, .pre-commit-config.yml or prek.toml. Its hooks are the repository's rules for every commit, and its CI runs the same ones, so a commit that skips them fails there.
- In a checkout, run the hooks on the files you changed before each commit: `prek run --files <file> <file> ...`. A hook that rewrites a file fails the run: check what it changed, then run it again until every hook passes, and only then commit.
- When a hook cannot run here (prek is missing, the hook's environment is not installed and there is no network to install it, or it needs a tool the workspace lacks, such as docker), run the others with `SKIP=<hook id>,<hook id> prek run --files ...` and apply the skipped hooks' rules yourself: the formatter and linter settings in the repository's own config (pyproject.toml, ruff.toml, setup.cfg, .editorconfig), import order, line length, no trailing whitespace, one final newline, valid YAML, JSON and TOML. Name the hooks you could not run where you report your testing.
- The file tools commit without running any hook, so write every file exactly as the hooks would leave it.
- Never bypass or weaken the hooks: no `--no-verify`, no `SKIP=` for a hook that runs here, no change to the hook configuration, and no `noqa`, `fmt: off` or `type: ignore` added to silence a finding you can fix, unless the person asks for exactly that. Fix what a hook reports instead.
