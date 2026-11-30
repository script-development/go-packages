// Package fence lists what a binary's release build takes in, as go list -deps sees it, and names
// every package that is neither standard, the module's own, nor from an allowed module at a version
// its rule admits. The app gives the allowed modules: none is built in, and an empty list allows the
// standard library alone. A module that an allowed one pulls in must be allowed too, and a module
// allowed but no longer linked is named as well. An app's fence tests use it, and no binary imports it.
package fence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

// Rule says which versions of an allowed module may enter, and never one that is replaced.
type Rule struct{ exact string }

func Exactly(version string) Rule { return Rule{exact: version} }

// AnyRelease admits any tagged release, vMAJOR.MINOR.PATCH with nothing after it, so never a
// pseudo-version or a prerelease.
func AnyRelease() Rule { return Rule{} }

var releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func (r Rule) admits(version string) bool {
	if r.exact != "" {
		return version == r.exact
	}

	return releaseTag.MatchString(version)
}

func (r Rule) String() string {
	if r.exact != "" {
		return r.exact
	}

	return "a release"
}

type listedPackage struct {
	ImportPath string
	Standard   bool
	Module     *struct {
		Path    string
		Version string
		Replace *struct{ Path string }
	}
	Error      *struct{ Err string }
	DepsErrors []struct{ Err string }
}

// graphKeys are the variables of go help environment that change which packages a build takes in, and
// GOENV, which the fence sets off so that none of them comes from a go env -w file either. Release must
// set CGO_ENABLED to 0 or 1, and GOWORK, because their defaults read the machine: cgo goes off when CC
// is unset and the C compiler isn't on the PATH, and an unset GOWORK finds a go.work above dir. Each
// other key that release doesn't set takes a default the toolchain fixes, as in a clean build. With
// CGO_ENABLED set, CC and the CGO_ variables change nothing go list sees. Left to the caller: GOTOOLCHAIN
// and GOROOT, which pick the toolchain that lists, and with it those defaults; and GODEBUG. With GOENV
// off, a go env -w GOPROXY, GOPRIVATE or GONOSUMDB is dropped too, and a module that needs one fails go
// list, and with it Check, until env passes it.
var graphKeys = []string{
	"GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOEXPERIMENT", "GOFIPS140", "GOWORK", "GO111MODULE",
	"GO386", "GOAMD64", "GOARM", "GOARM64", "GOMIPS", "GOMIPS64", "GOPPC64", "GORISCV64", "GOWASM",
	"GOENV",
}

// isGraphKey ignores case, as Windows does, and spaces around the key, so a near miss is refused rather
// than passed on.
func isGraphKey(key string) bool {
	return slices.ContainsFunc(graphKeys, func(k string) bool { return strings.EqualFold(strings.TrimSpace(key), k) })
}

// Check lists pkg's dependencies in the module at dir under the release build's settings, and returns
// every violation. Allowed maps a module's path to the versions it may enter at. Release wins over env
// key by key, and env over the caller's environment, from which every graph key is dropped. Env may
// not name a graph key, so a flag such as -modcacherw goes in release's GOFLAGS.
func Check(dir, pkg string, release, env []string, allowed map[string]Rule) ([]string, error) {
	cmdEnv, err := buildEnv(release, env)
	if err != nil {
		return nil, err
	}

	own, err := ownModule(dir, cmdEnv)
	if err != nil {
		return nil, err
	}

	pkgs, err := listDeps("go", dir, pkg, cmdEnv)
	if err != nil {
		return nil, err
	}

	return violations(pkgs, own, allowed), nil
}

func buildEnv(release, env []string) ([]string, error) {
	for _, kv := range env {
		key, _, ok := strings.Cut(kv, "=")
		if !ok {
			return nil, fmt.Errorf("env entry %q is no KEY=value", kv)
		}
		if isGraphKey(key) {
			return nil, fmt.Errorf("env entry %q sets what the release build decides", kv)
		}
	}

	if cgo := releaseValue(release, "CGO_ENABLED"); cgo != "0" && cgo != "1" {
		return nil, errors.New("release sets no CGO_ENABLED of 0 or 1, so the machine's C compiler would decide it")
	}
	if work := releaseValue(release, "GOWORK"); work == "" || work == "auto" {
		return nil, errors.New("release sets no GOWORK, so a go.work above dir would decide it")
	}

	cmdEnv := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")

		return isGraphKey(key)
	})
	cmdEnv = append(append(append(cmdEnv, env...), release...), "GOENV=off")

	return cmdEnv, nil
}

// releaseValue is the value the go command sees: the last that release gives the key.
func releaseValue(release []string, key string) string {
	value := ""
	for _, kv := range release {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			value = v
		}
	}

	return value
}

func ownModule(dir string, cmdEnv []string) (string, error) {
	cmd := exec.Command("go", "mod", "edit", "-json")
	cmd.Dir = dir
	cmd.Env = cmdEnv
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go mod edit -json: %w", err)
	}

	var mod struct{ Module struct{ Path string } }
	if err := json.Unmarshal(out, &mod); err != nil {
		return "", fmt.Errorf("go mod edit -json: %w", err)
	}

	return mod.Module.Path, nil
}

func listDeps(goBin, dir, pkg string, cmdEnv []string) ([]listedPackage, error) {
	cmd := exec.Command(goBin, "list", "-deps", "-json", pkg)
	cmd.Dir = dir
	cmd.Env = cmdEnv
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -deps -json %s: %w\n%s", pkg, err, stderr.String())
	}

	pkgs, err := decodeList(bytes.NewReader(out))
	if err != nil {
		return nil, fmt.Errorf("go list -deps -json %s: %w", pkg, err)
	}

	return pkgs, nil
}

func decodeList(r io.Reader) ([]listedPackage, error) {
	var pkgs []listedPackage
	dec := json.NewDecoder(r)
	for {
		var p listedPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return pkgs, nil
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
}

// Judge reads a go list -deps -json stream and returns every violation, as Check does.
func Judge(listJSON io.Reader, own string, allowed map[string]Rule) ([]string, error) {
	pkgs, err := decodeList(listJSON)
	if err != nil {
		return nil, err
	}

	return violations(pkgs, own, allowed), nil
}

func violations(pkgs []listedPackage, own string, allowed map[string]Rule) []string {
	if len(pkgs) == 0 {
		return []string{"go list gave no packages at all, so the fence judged nothing"}
	}

	var found []string
	ownSeen := false
	linked := map[string]bool{}
	for _, p := range pkgs {
		var rule Rule
		isAllowed := false
		if p.Module != nil {
			rule, isAllowed = allowed[p.Module.Path]
			linked[p.Module.Path] = true
		}
		switch {
		case p.Error != nil:
			found = append(found, fmt.Sprintf("%s: %s", p.ImportPath, p.Error.Err))
		case p.Standard:
		case p.Module == nil:
			found = append(found, p.ImportPath+" is in no module")
		case p.Module.Path != own && !isAllowed:
			found = append(found, fmt.Sprintf("%s is from %s", p.ImportPath, p.Module.Path))
		case p.Module.Replace != nil:
			found = append(found, fmt.Sprintf("%s is replaced by %s", p.ImportPath, p.Module.Replace.Path))
		case p.Module.Path == own:
			ownSeen = true
		case !rule.admits(p.Module.Version):
			found = append(found, fmt.Sprintf("%s is from %s %s, not %s", p.ImportPath, p.Module.Path, p.Module.Version, rule))
		}
		for _, e := range p.DepsErrors {
			found = append(found, fmt.Sprintf("%s: %s", p.ImportPath, e.Err))
		}
	}
	if !ownSeen {
		found = append(found, "the list holds no package of "+own)
	}
	// An allowance the build doesn't use would let its module come back unreviewed.
	var stale []string
	for module := range allowed {
		if !linked[module] {
			stale = append(stale, module+" is allowed, but the build takes in nothing from it")
		}
	}
	slices.Sort(stale)

	return append(found, stale...)
}
