package shell

import (
	"slices"
	"testing"
)

// Formatters that rewrite files in place are writers (D127, #296): their files are
// targets of kind ToolInPlace, a folder is the folder, and a flag that stops
// writing (--check, --diff, -l) gives none. The flags are the tools' own,
// read from their help or documentation (gofmt and terraform were run).
func TestFormatters(t *testing.T) {
	dir := forRoot(t)
	for _, tt := range []struct {
		name, command string
		want          []string // relative to the folder; nil: nothing is written
		over          bool
	}{
		// Go.
		{"gofmt -w", `gofmt -w x.go`, []string{"x.go"}, false},
		{"gofmt -w -l -d still writes", `gofmt -w -l -d x.go`, []string{"x.go"}, false},
		{"gofmt -l", `gofmt -l x.go`, nil, false},
		{"gofmt -d", `gofmt -d x.go`, nil, false},
		{"gofmt prints", `gofmt x.go`, nil, false},
		{"gofmt -w on stdin", `gofmt -w`, nil, false},
		{"gofmt -w a folder", `gofmt -w .`, []string{"."}, false},
		{"gofmt -w ./", `gofmt -w ./`, []string{"."}, false},
		{"gofmt -w a sub folder", `gofmt -w sub`, []string{"sub"}, false},
		{"gofmt -w=false", `gofmt -w=false x.go`, nil, false},
		{"gofmt -w=true", `gofmt -w=true x.go`, []string{"x.go"}, false},
		{"gofmt: a flag after the operands is an operand", `gofmt . -w`, nil, false},
		{"gofmt -s -w", `gofmt -s -w x.go y.go`, []string{"x.go", "y.go"}, false},
		{"gofmt -r takes a rule", `gofmt -r 'a -> b' -w x.go`, []string{"x.go"}, false},
		{"gofmt -w a glob", `gofmt -w *.go`, []string{"x.go", "y.go"}, false},
		{"gofmt --w", `gofmt --w x.go`, []string{"x.go"}, false},
		{"gofmt by a path", `/usr/local/go/bin/gofmt -w x.go`, []string{"x.go"}, false},
		{"gofmt.exe", `gofmt.exe -w x.go`, []string{"x.go"}, false},
		{"gofmt after a cd", `cd sub && gofmt -w p.go`, []string{"sub/p.go"}, false},
		{"goimports -w", `goimports -w -local example.com x.go`, []string{"x.go"}, false},
		{"goimports -l", `goimports -l .`, nil, false},
		{"gofumpt -w", `gofumpt -w -extra .`, []string{"."}, false},
		{"gofumpt -l", `gofumpt -l .`, nil, false},
		{"go fmt ./...", `go fmt ./...`, []string{"."}, false},
		{"go fmt a tree", `go fmt ./sub/...`, []string{"sub"}, false},
		{"go fmt", `go fmt`, []string{"."}, false},
		{"go fmt -n", `go fmt -n ./...`, nil, false},
		{"go fix", `go fix ./...`, []string{"."}, false},
		{"go vet", `go vet ./...`, nil, false},
		{"go fmt an import path", `go fmt example.com/x/y`, nil, true},
		// JavaScript.
		{"prettier --write .", `prettier --write .`, []string{"."}, false},
		{"prettier -w", `prettier -w sub`, []string{"sub"}, false},
		{"prettier prints", `prettier .`, nil, false},
		{"prettier --check", `prettier --check .`, nil, false},
		{"prettier --list-different", `prettier -l .`, nil, false},
		{"prettier --write a file", `prettier --write --config c.json x.go`, []string{"x.go"}, false},
		{"prettier --print-width takes a number", `prettier --print-width 100 --write x.go`, []string{"x.go"}, false},
		{"prettier --write a quoted glob", `prettier --write "sub/**/*.ts"`, []string{"sub"}, false},
		{"prettier --write a quoted glob at the root", `prettier --write "**/*.md"`, []string{"."}, false},
		{"prettier --write an unquoted glob", `prettier --write *.go`, []string{"x.go", "y.go"}, false},
		{"eslint --fix", `eslint --fix sub`, []string{"sub"}, false},
		{"eslint --fix, no operand", `eslint --fix`, []string{"."}, false},
		{"eslint", `eslint sub`, nil, false},
		{"eslint --fix --ext takes a value", `eslint --fix --ext .js,.ts sub`, []string{"sub"}, false},
		{"eslint --fix a quoted glob", `eslint --fix 'sub/**/*.js'`, []string{"sub"}, false},
		{"eslint --fix on stdin", `eslint --fix --stdin`, nil, false},
		{"npx prettier", `npx prettier --write .`, []string{"."}, false},
		{"npx -y prettier", `npx -y prettier --write x.go`, []string{"x.go"}, false},
		{"npx prettier --check", `npx prettier --check .`, nil, false},
		{"pnpm exec prettier", `pnpm exec prettier --write .`, []string{"."}, false},
		{"yarn prettier", `yarn prettier --write .`, []string{"."}, false},
		{"npm exec prettier", `npm exec -- prettier --write .`, []string{"."}, false},
		{"npm pkg set", `npm pkg set name=x`, []string{"package.json"}, false},
		{"npm pkg get", `npm pkg get name`, nil, false},
		{"npm pkg set in a workspace", `npm pkg set -w sub name=x`, []string{"package.json"}, true},
		{"npm --silent pkg set", `npm --silent pkg set a=b`, []string{"package.json"}, false},
		{"npm install", `npm install`, nil, false},
		// Python.
		{"black .", `black .`, []string{"."}, false},
		{"black a file", `black x.go y.go`, []string{"x.go", "y.go"}, false},
		{"black --check", `black --check .`, nil, false},
		{"black --diff", `black --diff x.go`, nil, false},
		{"black -c", `black -c "x = 1"`, nil, false},
		{"black on stdin", `black -`, nil, false},
		{"black --line-length takes a number", `black --line-length 100 x.go`, []string{"x.go"}, false},
		{"black -l takes a number", `black -l 100 x.go`, []string{"x.go"}, false},
		{"black -qS", `black -qS x.go`, []string{"x.go"}, false},
		{"black --check --diff", `black --check --diff .`, nil, false},
		{"python -m black", `python -m black .`, []string{"."}, false},
		{"python3 -m black --check", `python3 -m black --check .`, nil, false},
		{"uvx ruff format", `uvx ruff format .`, []string{"."}, false},
		{"poetry run black", `poetry run black .`, []string{"."}, false},
		{"uv run black", `uv run black x.go`, []string{"x.go"}, false},
		{"isort", `isort x.go`, []string{"x.go"}, false},
		{"isort --check-only", `isort --check-only .`, nil, false},
		{"isort -c", `isort -c .`, nil, false},
		{"isort --diff", `isort --diff x.go`, nil, false},
		{"isort -d", `isort -d x.go`, nil, false},
		{"isort --profile takes a value", `isort --profile black x.go`, []string{"x.go"}, false},
		{"ruff format", `ruff format .`, []string{"."}, false},
		{"ruff format, no operand", `ruff format`, []string{"."}, false},
		{"ruff format --check", `ruff format --check .`, nil, false},
		{"ruff format --diff", `ruff format --diff x.go`, nil, false},
		{"ruff check", `ruff check .`, nil, false},
		{"ruff check --fix", `ruff check --fix .`, []string{"."}, false},
		{"ruff check --fix, no operand", `ruff check --fix`, []string{"."}, false},
		{"ruff check --fix --diff", `ruff check --fix --diff .`, nil, false},
		{"ruff check --fix --no-fix", `ruff check --fix --no-fix .`, nil, false},
		{"ruff --fix", `ruff --fix .`, []string{"."}, false},
		{"ruff check --select takes a value", `ruff check --fix --select I x.go`, []string{"x.go"}, false},
		{"ruff check --add-noqa", `ruff check --add-noqa .`, []string{"."}, false},
		{"ruff on stdin", `ruff format -`, nil, false},
		{"autopep8 -i", `autopep8 -i x.go`, []string{"x.go"}, false},
		{"autopep8 --in-place", `autopep8 --in-place --aggressive x.go`, []string{"x.go"}, false},
		{"autopep8", `autopep8 x.go`, nil, false},
		{"autopep8 -ri", `autopep8 -ri .`, []string{"."}, false},
		{"autopep8 --max-line-length takes a value", `autopep8 --max-line-length 100 -i x.go`, []string{"x.go"}, false},
		{"yapf -i", `yapf -i x.go`, []string{"x.go"}, false},
		{"yapf -d", `yapf -d x.go`, nil, false},
		{"yapf", `yapf x.go`, nil, false},
		{"yapf -ri", `yapf -ri .`, []string{"."}, false},
		{"yapf --style takes a value", `yapf --style google -i x.go`, []string{"x.go"}, false},
		// Rust, C++, Terraform, shell, Lua.
		{"rustfmt", `rustfmt x.go`, []string{"x.go"}, false},
		{"rustfmt in a folder", `rustfmt sub/main.rs`, []string{"sub/main.rs"}, false},
		{"rustfmt --check", `rustfmt --check x.go`, nil, false},
		{"rustfmt --edition", `rustfmt --edition 2021 sub/lib.rs`, []string{"sub/lib.rs"}, false},
		{"rustfmt --emit stdout", `rustfmt --emit stdout x.go`, nil, false},
		{"rustfmt --emit=files", `rustfmt --emit=files x.go`, []string{"x.go"}, false},
		{"rustfmt on stdin", `rustfmt`, nil, false},
		{"cargo fmt", `cargo fmt`, []string{"."}, false},
		{"cargo fmt --check", `cargo fmt --check`, nil, false},
		{"cargo fmt -- --check", `cargo fmt -- --check`, nil, false},
		{"cargo fmt --all", `cargo fmt --all`, []string{"."}, false},
		{"cargo fmt --all -- --check", `cargo fmt --all -- --check`, nil, false},
		{"cargo fmt --manifest-path", `cargo fmt --manifest-path sub/Cargo.toml`, []string{"sub"}, false},
		{"cargo +nightly fmt", `cargo +nightly fmt`, []string{"."}, false},
		{"cargo fmt -p", `cargo fmt -p foo`, []string{"."}, false},
		{"cargo build", `cargo build`, nil, false},
		{"clang-format -i", `clang-format -i x.go`, []string{"x.go"}, false},
		{"clang-format", `clang-format x.go`, nil, false},
		{"clang-format -i -style=file", `clang-format -i -style=file x.go`, []string{"x.go"}, false},
		{"clang-format -i -style file", `clang-format -i -style file x.go`, []string{"x.go"}, false},
		{"clang-format -i --dry-run", `clang-format -i --dry-run x.go`, nil, false},
		{"clang-format -i --files", `clang-format -i --files=list`, nil, true},
		{"terraform fmt", `terraform fmt`, []string{"."}, false},
		{"terraform fmt a folder", `terraform fmt -recursive sub`, []string{"sub"}, false},
		{"terraform fmt -check", `terraform fmt -check`, nil, false},
		{"terraform fmt -write=false", `terraform fmt -write=false`, nil, false},
		{"terraform fmt -diff still writes", `terraform fmt -diff`, []string{"."}, false},
		{"terraform fmt on stdin", `terraform fmt -`, nil, false},
		{"terraform -chdir", `terraform -chdir=sub fmt`, []string{"sub"}, false},
		{"terraform plan", `terraform plan`, nil, false},
		{"tofu fmt", `tofu fmt`, []string{"."}, false},
		{"shfmt -w", `shfmt -w x.go`, []string{"x.go"}, false},
		{"shfmt -i 2 -w", `shfmt -i 2 -w .`, []string{"."}, false},
		{"shfmt -l", `shfmt -l .`, nil, false},
		{"shfmt -d", `shfmt -d x.go`, nil, false},
		{"stylua", `stylua .`, []string{"."}, false},
		{"stylua --check", `stylua --check .`, nil, false},
		{"stylua --config-path takes a value", `stylua --config-path s.toml x.go`, []string{"x.go"}, false},
		// Prefixes, wrappers, loops.
		{"an environment prefix", `CI=1 prettier --write .`, []string{"."}, false},
		{"sudo", `sudo gofmt -w x.go`, []string{"x.go"}, false},
		{"a loop over a glob", `for f in *.go; do gofmt -w "$f"; done`, []string{"x.go", "y.go"}, false},
		{"a loop over words", `for f in a.go b.go; do gofmt -w "$f"; done`, []string{"a.go", "b.go"}, false},
		{"xargs gofmt -w", `git ls-files | xargs gofmt -w`, nil, true},
		{"xargs black", `git ls-files | xargs black`, nil, true},
		{"xargs gofmt -l", `git ls-files | xargs gofmt -l`, nil, false},
		{"xargs black --check", `git ls-files | xargs black --check`, nil, false},
		{"xargs prettier --write", `git ls-files | xargs npx prettier --write`, nil, true},
		{"--help", `black --help`, nil, false},
		{"--version", `ruff --version`, nil, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := Read(tt.command, dir)
			if r.Over != tt.over {
				t.Errorf("Over = %v, want %v (targets %v, unknown %d)", r.Over, tt.over, rels(t, r, dir), r.Unknown)
			}
			got := rels(t, r, dir)
			if tt.over && tt.want == nil {
				return
			}
			if !slices.Equal(sorted(got), sorted(tt.want)) {
				t.Errorf("targets %v, want %v", got, tt.want)
			}
			for _, tg := range r.Targets {
				if tg.Kind != ToolInPlace || !tg.Kind.Writes() {
					t.Errorf("kind of %s = %v, want ToolInPlace, a writer", tg.Path, tg.Kind)
				}
			}
		})
	}
}

// A formatter called from PowerShell as a native command is read by the same table:
// PowerShell passes its arguments as they are written (D127, #296).
func TestFormattersPowerShell(t *testing.T) {
	cwd := t.TempDir()
	for _, tt := range []struct {
		command string
		want    []string
		unknown int
	}{
		{`gofmt -w x.go`, []string{"x.go"}, 0},
		{`gofmt.exe -w .`, []string{"."}, 0},
		{`gofmt -l .`, nil, 0},
		{`gofmt -w sub/p.go`, []string{"sub/p.go"}, 0},
		{`prettier --write .`, []string{"."}, 0},
		{`prettier --check .`, nil, 0},
		{`prettier.cmd --write "src/**/*.ts"`, []string{"src"}, 0},
		{`npx prettier --write .`, []string{"."}, 0},
		{`black .`, []string{"."}, 0},
		{`black --check .`, nil, 0},
		{`python -m black x.py`, []string{"x.py"}, 0},
		{`ruff format`, []string{"."}, 0},
		{`ruff check --fix src`, []string{"src"}, 0},
		{`cargo fmt`, []string{"."}, 0},
		{`cargo fmt --check`, nil, 0},
		{`terraform fmt -recursive`, []string{"."}, 0},
		{`clang-format -i a.cc`, []string{"a.cc"}, 0},
		{`cd sub; gofmt -w p.go`, []string{"sub/p.go"}, 0},
		{`gofmt -w $unknown`, nil, 1},
		{`go fmt ./...`, []string{"."}, 0},
		{`go test ./...`, nil, 0},
	} {
		r := ReadPowerShell(tt.command, cwd)
		got := rels(t, r, cwd)
		if !slices.Equal(sorted(got), sorted(tt.want)) || r.Unknown != tt.unknown {
			t.Errorf("%s: targets %v unknown %d, want %v and %d", tt.command, got, r.Unknown, tt.want, tt.unknown)
		}
		for _, tg := range r.Targets {
			if tg.Kind != ToolInPlace {
				t.Errorf("%s: kind of %s = %v", tt.command, tg.Path, tg.Kind)
			}
		}
	}
}
