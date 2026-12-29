package shell

import "testing"

// overCorpus is a set of everyday agent commands, with whether each asks. The
// count of asks is the over-ask D127 measures: the second column is what the hook
// does since D127; the commands marked 1 are those whose written file the shell
// cannot name.
var overCorpus = []struct {
	over    bool
	command string
}{
	{false, `go test $(go list ./...)`},
	{false, `echo $(date)`},
	{false, `git commit -m "$(cat msg)"`},
	{false, `cd $(git rev-parse --show-toplevel)`},
	{false, `go build ./... && go vet ./...`},
	{false, `go test -count=1 -run "$(echo TestX)" ./...`},
	{false, `git add $(git ls-files -m)`},
	{false, `git diff $(git merge-base HEAD main)`},
	{false, `echo "built $(git rev-parse --short HEAD)" > /dev/null`},
	{false, `ls $(git rev-parse --show-toplevel)`},
	{false, `cat $(ls *.go | head -1)`},
	{false, `grep -rn foo $(git ls-files)`},
	{false, `wc -l $(git ls-files "*.go")`},
	{false, `for f in $(git ls-files "*.go"); do wc -l "$f"; done`},
	{false, `while read -r f; do echo "$f"; done < list`},
	{false, `read x; echo $x`},
	{false, `echo $(pwd)`},
	{false, `d=$(mktemp -d); touch "$d/a"; rm -r "$d"`},
	{false, `f=$(mktemp); echo hi > "$f"`},
	{false, `tmp=$(mktemp -d) && cp a.txt "$tmp/b.txt"`},
	{false, `echo "$(date +%F)" > "log-$(date +%F).txt"`},
	{false, `git log --oneline $(git describe --tags --abbrev=0)..HEAD`},
	{false, `N=$(nproc); make -j$N`},
	{false, `echo $(whoami) > who.txt`},
	{false, `OUT=out/a.txt; mkdir -p $(dirname $OUT); echo x > $OUT`},
	{false, `for i in $(seq 1 3); do echo $i > "f$i.txt"; done`},
	{false, `docker run --rm -v "$(pwd)":/w img`},
	{false, `curl -s $(cat url) | head`},
	{false, `tar tf $(ls *.tar | head -1)`},
	{false, `git checkout -b "feat/$(date +%s)"`},
	{false, `export V=$(cat VERSION); go build -ldflags "-X main.v=$V" ./...`},
	{false, `npm test -- $(git diff --name-only)`},
	{false, `diff <(sort a) <(sort b)`},
	{false, `echo hi | tee out.txt`},
	{false, `sed -i s/a/b/ file.txt`},
	{false, `gofmt -l .`},
	{false, `gofmt -w a.go b.go`},
	{false, `black --check .`},
	{false, `for f in *.go; do mv "$f" "${f%.go}.txt"; done`},
	{false, `v=hello.go; cp a "${v%.go}.bak"`},
	{false, `git status --short | wc -l`},
	{false, `cd "$(dirname "$0")" && ls`},
	{false, `ls -la "$(go env GOPATH)"`},
	{false, `echo "$(go env GOCACHE)" | head`},
	{false, `git push origin "$(git branch --show-current)"`},
	{false, `PKGS=$(go list ./...); go vet $PKGS`},
	{false, `files=$(git ls-files); wc -l $files`},
	{false, `echo x > "$(pwd)/a.txt"`},
	{false, `cd sub && cp a.txt "$(pwd)/b.txt"`},
	{false, `p=$(mktemp /tmp/x.XXXXXX); echo > "$p"`},
	{false, `tmp="$(mktemp -t foo.XXXX)"; rm "$tmp"`},
	{false, `d=$(mktemp -d -t x); touch "$d/a"`},
	{false, `for i in $(seq -w 01 10); do touch "f$i"; done`},
	{true, `touch $(git ls-files)`},
	{true, `read x; touch $x`},
	{true, `gofmt -w $(git ls-files "*.go")`},
	{true, `for f in $(git ls-files "*.go"); do gofmt -w "$f"; done`},
	{true, `while read -r f; do sed -i s/a/b/ "$f"; done < list`},
	{true, `ROOT=$(git rev-parse --show-toplevel); echo x > "$ROOT/out.txt"`},
	{true, `rm $(cat list)`},
	{true, `cp a $(cat dest)`},
	{true, `echo x > $(cat name)`},
	{true, `prettier --write $(git diff --name-only)`},
	{true, `git ls-files | xargs gofmt -w`},
	{true, `f=$(cat n); echo x > "$f"`},
	{true, `find . -name '*.go' | while read -r f; do gofmt -w "$f"; done`},
	// Loops and arrays (D128): none of these writes a file nobody can name.
	{false, `for ((i=0;i<3;i++)); do go test ./... ; done`},
	{false, `for ((i=0;i<n;i++)); do python run.py $i; done`},
	{false, `for ((i=1;i<=5;i++)); do echo $i >> log.txt; done`},
	{false, `for ((i=0;i<3;i++)); do curl -s -o out$i.json "http://x/$i"; done`},
	{false, `for ((i=0;i<30;i++)); do curl -sf localhost && break; sleep 1; done`},
	{false, `n=0; while [ $n -lt 3 ]; do n=$((n+1)); echo $n; done`},
	{false, `args=(-v -count=1); go test "${args[@]}" ./...`},
	{false, `args=(); [ -n "$RACE" ] && args+=(-race); go test "${args[@]}" ./...`},
	{false, `pkgs=(./a ./b); for p in "${pkgs[@]}"; do go vet "$p"; done`},
	{false, `files=(a.go b.go); gofmt -w "${files[@]}"`},
	{false, `files=(*.go); echo "${#files[@]} files"`},
	{false, `files=($(git ls-files)); echo "${#files[@]}"; wc -l "${files[@]}"`},
	{false, `declare -A seen; for f in a b; do seen[$f]=1; done; echo "${!seen[@]}"`},
	{false, `mapfile -t lines < list; printf '%s\n' "${lines[@]}"`},
	{false, `cmd=(go build ./...); "${cmd[@]}"`},
	{false, `cmd | tee log; echo "${PIPESTATUS[0]}" > rc.txt`},
	{false, `cd "$(dirname "${BASH_SOURCE[0]}")" && ls`},
	{false, `if [ -f go.mod ]; then go build ./...; fi > build.log 2>&1`},
	{false, `{ echo a; echo b; } > "${OUT:-out.txt}"`},
	{false, `for f in *.go; do echo "$f"; done | sort > list.txt`},
	{false, `while read -r l; do n=$((n+1)); done < list; echo $n > count.txt`},
	{false, `git ls-files | while read -r f; do wc -l "$f"; done > sizes.txt`},
	{false, `: ${OUT:=build}; mkdir -p "$OUT"`},
	{false, `echo "${VERSION:-$(git describe)}" > VERSION`},
	{false, `D=${D:-$(pwd)}; echo "$D"`},
	{false, `sed -i "s/$OLD/$NEW/g" file.txt`},
	{false, `source <(kubectl completion bash)`},
	{false, `while getopts v o; do echo "$o"; done`},
	{true, `files=($(git ls-files)); gofmt -w "${files[@]}"`},
	{true, `for ((i=0;i<n;i++)); do echo x > out$i.txt; done`},
	{true, `sed -i.$(date +%s) s/a/b/ file.txt`},
}

func TestOverAskCorpus(t *testing.T) {
	asks := 0
	for _, c := range overCorpus {
		got := Read(c.command, t.TempDir()).Over
		if got {
			asks++
		}
		if got != c.over {
			t.Errorf("%s: asks = %v, want %v", c.command, got, c.over)
		}
	}
	t.Logf("asks: %d of %d commands", asks, len(overCorpus))
}
