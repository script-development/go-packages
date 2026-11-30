package fence

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The controls build for one fixed target, whatever the machine running them, and read no repository
// that holds their temporary directory.
var linuxRelease = []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOFLAGS=-mod=readonly -buildvcs=false", "GOWORK=off"}

func TestFenceJudgesEveryPackage(t *testing.T) {
	const own = "example.invalid/app"
	main := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`

	cases := []struct {
		name   string
		stream string
		want   string
	}{
		{"should name an error on a package", `{"ImportPath":"fmt","Standard":true,"Error":{"Err":"broken"}}` + main, "fmt: broken"},
		{"should name an error in a package's deps", `{"ImportPath":"fmt","Standard":true,"DepsErrors":[{"Err":"broken below"}]}` + main, "fmt: broken below"},
		{"should name a package in no module", `{"ImportPath":"loose"}` + main, "loose is in no module"},
		{"should name a package of a lookalike module", `{"ImportPath":"example.invalid/app/extra","Module":{"Path":"example.invalid/app/extra"}}` + main, "example.invalid/app/extra is from example.invalid/app/extra"},
		{"should name the own module replaced", `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app","Replace":{"Path":"../elsewhere"}}}`, "example.invalid/app/cmd/app is replaced by ../elsewhere"},
		{"should name a list without the own module", `{"ImportPath":"fmt","Standard":true}`, "the list holds no package of example.invalid/app"},
		{"should name an empty list", ``, "go list gave no packages at all, so the fence judged nothing"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pkgs, err := decodeList(strings.NewReader(c.stream))
			if err != nil {
				t.Fatal(err)
			}

			found := violations(pkgs, own, nil)
			if !containsLine(found, c.want) {
				t.Errorf("violations = %q, want %q among them", found, c.want)
			}
		})
	}

	clean := `{"ImportPath":"fmt","Standard":true}` + main
	pkgs, err := decodeList(strings.NewReader(clean))
	if err != nil {
		t.Fatal(err)
	}
	if found := violations(pkgs, own, nil); len(found) > 0 {
		t.Errorf("violations of a clean list = %q, want none", found)
	}
}

func TestFenceHoldsAnAllowedModuleToItsVersion(t *testing.T) {
	const own = "example.invalid/app"
	main := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`
	allowed := map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")}

	cases := []struct {
		name   string
		stream string
		want   []string
	}{
		{"should pass the allowed module at its version", `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.1.0"}}` + main, nil},
		{"should name the allowed module at another version", `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.0.0"}}` + main, []string{"example.invalid/packer/zstd is from example.invalid/packer v1.0.0, not v1.1.0"}},
		{"should name the allowed module replaced", `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.1.0","Replace":{"Path":"../packer"}}}` + main, []string{"example.invalid/packer/zstd is replaced by ../packer"}},
		{"should name a lookalike of the allowed module", `{"ImportPath":"example.invalid/packer2","Module":{"Path":"example.invalid/packer2","Version":"v1.1.0"}}` + main, []string{"example.invalid/packer2 is from example.invalid/packer2", "example.invalid/packer is allowed, but the build takes in nothing from it"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pkgs, err := decodeList(strings.NewReader(c.stream))
			if err != nil {
				t.Fatal(err)
			}

			if found := violations(pkgs, own, allowed); !slices.Equal(found, c.want) {
				t.Errorf("violations = %q, want %q", found, c.want)
			}
		})
	}
}

func TestFenceRefusesWhatAnAllowedModulePullsIn(t *testing.T) {
	const own = "example.invalid/app"
	main := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`
	allowed := map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")}
	stream := `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.1.0"}}` +
		`{"ImportPath":"example.invalid/bits/huff","Module":{"Path":"example.invalid/bits","Version":"v0.3.0"}}` + main

	t.Run("should name the module an allowed one pulls in, and only that one", func(t *testing.T) {
		found, err := Judge(strings.NewReader(stream), own, allowed)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"example.invalid/bits/huff is from example.invalid/bits"}; !slices.Equal(found, want) {
			t.Errorf("violations = %q, want %q", found, want)
		}
	})

	t.Run("should pass it once it is allowed too", func(t *testing.T) {
		allowed := map[string]Rule{"example.invalid/packer": Exactly("v1.1.0"), "example.invalid/bits": Exactly("v0.3.0")}
		found, err := Judge(strings.NewReader(stream), own, allowed)
		if err != nil {
			t.Fatal(err)
		}
		if len(found) > 0 {
			t.Errorf("violations = %q, want none", found)
		}
	})
}

func TestFenceNamesAStaleAllowance(t *testing.T) {
	const own = "example.invalid/app"
	main := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`
	packer := `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.1.0"}}`

	cases := []struct {
		name    string
		stream  string
		allowed map[string]Rule
		want    []string
	}{
		{"should name an allowed module the build no longer takes in", main,
			map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")},
			[]string{"example.invalid/packer is allowed, but the build takes in nothing from it"}},
		{"should pass once that entry is removed", main, map[string]Rule{}, nil},
		{"should name only the allowance that went stale", packer + main,
			map[string]Rule{"example.invalid/packer": Exactly("v1.1.0"), "example.invalid/bits": Exactly("v0.3.0")},
			[]string{"example.invalid/bits is allowed, but the build takes in nothing from it"}},
		{"should pass an allowance the build takes in", packer + main, map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")}, nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			found, err := Judge(strings.NewReader(c.stream), own, c.allowed)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(found, c.want) {
				t.Errorf("violations = %q, want %q", found, c.want)
			}
		})
	}
}

func TestFenceNamesAnEmptyList(t *testing.T) {
	const own = "example.invalid/app"
	allowed := map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")}

	t.Run("should name a list with no packages at all as that, and nothing else", func(t *testing.T) {
		found, err := Judge(strings.NewReader(""), own, allowed)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"go list gave no packages at all, so the fence judged nothing"}; !slices.Equal(found, want) {
			t.Errorf("violations = %q, want %q", found, want)
		}
	})

	t.Run("should pass once the list holds the build's packages", func(t *testing.T) {
		stream := `{"ImportPath":"example.invalid/packer/zstd","Module":{"Path":"example.invalid/packer","Version":"v1.1.0"}}` +
			`{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`
		found, err := Judge(strings.NewReader(stream), own, allowed)
		if err != nil {
			t.Fatal(err)
		}
		if len(found) > 0 {
			t.Errorf("violations = %q, want none", found)
		}
	})
}

func TestFenceAdmitsAnyReleaseOfAModuleSoRuled(t *testing.T) {
	const own = "example.invalid/app"
	main := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}`
	allowed := map[string]Rule{"example.invalid/core": AnyRelease()}
	at := func(version string) string {
		return `{"ImportPath":"example.invalid/core/json","Module":{"Path":"example.invalid/core","Version":"` + version + `"}}` + main
	}

	cases := []struct {
		name    string
		version string
		want    []string
	}{
		{"should pass a release", "v0.1.0", nil},
		{"should pass a later release", "v12.30.4", nil},
		{"should name a pseudo-version", "v0.1.1-0.20261130101500-3d87f66a1b2c", []string{"example.invalid/core/json is from example.invalid/core v0.1.1-0.20261130101500-3d87f66a1b2c, not a release"}},
		{"should name a prerelease", "v0.2.0-rc.1", []string{"example.invalid/core/json is from example.invalid/core v0.2.0-rc.1, not a release"}},
		{"should name a build suffix", "v0.2.0+incompatible", []string{"example.invalid/core/json is from example.invalid/core v0.2.0+incompatible, not a release"}},
		{"should name a version with a leading zero", "v0.01.0", []string{"example.invalid/core/json is from example.invalid/core v0.01.0, not a release"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			found, err := Judge(strings.NewReader(at(c.version)), own, allowed)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(found, c.want) {
				t.Errorf("violations = %q, want %q", found, c.want)
			}
		})
	}
}

func TestJudge(t *testing.T) {
	t.Run("should refuse a stream it can't read", func(t *testing.T) {
		if found, err := Judge(strings.NewReader(`{"ImportPath":`), "example.invalid/app", nil); err == nil {
			t.Errorf("judged a stream cut short, with violations %q", found)
		}
	})
}

func TestFenceFailsWhenGoListFails(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "go")
	script := "#!/bin/sh\necho '{\"ImportPath\":\"example.invalid/app/cmd/app\",\"Module\":{\"Path\":\"example.invalid/app\"}}'\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err := listDeps(fake, t.TempDir(), "./cmd/app", linuxRelease); err == nil {
		t.Error("listDeps took the output of a go list that exited 1")
	}
}

func TestFenceRefusesOutputItCannotRead(t *testing.T) {
	stream := `{"ImportPath":"example.invalid/app/cmd/app","Module":{"Path":"example.invalid/app"}}{"ImportPath":`
	if _, err := decodeList(strings.NewReader(stream)); err == nil {
		t.Error("decodeList took a list cut short")
	}
}

func TestFenceEnv(t *testing.T) {
	refused := []struct{ name, entry string }{
		{"should refuse a flag the release must name", "GOFLAGS=-modcacherw"},
		{"should refuse a target", "GOOS=windows"},
		{"should refuse an architecture level", "GOAMD64=v3"},
		{"should refuse a go env file", "GOENV=/elsewhere/env"},
		{"should refuse a key in another case", "goflags=-tags=sneaky"},
		{"should refuse a key with spaces around it", " GOFLAGS =-tags=sneaky"},
		{"should refuse an entry with no value", "GOPROXY"},
	}
	for _, c := range refused {
		t.Run(c.name, func(t *testing.T) {
			if got, err := buildEnv(linuxRelease, []string{c.entry}); err == nil {
				t.Errorf("buildEnv took %q, giving %q", c.entry, got)
			}
		})
	}

	t.Run("should let the release win over env, key by key", func(t *testing.T) {
		got, err := buildEnv(append(slices.Clone(linuxRelease), "GOTOOLCHAIN=local"), []string{"GOTOOLCHAIN=auto", "GOPROXY=off"})
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOENV": "off"} {
			if v := lastValue(got, key); v != want {
				t.Errorf("%s = %q, want %q", key, v, want)
			}
		}
	})

	target := []string{"GOOS=linux", "GOARCH=amd64", "GOFLAGS=-mod=readonly"}
	unpinned := []struct {
		name    string
		release []string
	}{
		{"should refuse a release without CGO_ENABLED", append(slices.Clone(target), "GOWORK=off")},
		{"should refuse a release with CGO_ENABLED empty", append(slices.Clone(target), "GOWORK=off", "CGO_ENABLED=")},
		{"should refuse a release with CGO_ENABLED neither 0 nor 1", append(slices.Clone(target), "GOWORK=off", "CGO_ENABLED=auto")},
		{"should refuse a release whose last CGO_ENABLED is empty", append(slices.Clone(target), "GOWORK=off", "CGO_ENABLED=0", "CGO_ENABLED=")},
		{"should refuse a release without GOWORK", append(slices.Clone(target), "CGO_ENABLED=0")},
		{"should refuse a release with GOWORK empty", append(slices.Clone(target), "CGO_ENABLED=0", "GOWORK=")},
		{"should refuse a release with GOWORK auto", append(slices.Clone(target), "CGO_ENABLED=0", "GOWORK=auto")},
	}
	for _, c := range unpinned {
		t.Run(c.name, func(t *testing.T) {
			if _, err := buildEnv(c.release, nil); err == nil {
				t.Errorf("buildEnv took release %q", c.release)
			}
		})
	}

	t.Run("should drop a graph key from the caller's environment", func(t *testing.T) {
		t.Setenv("GOEXPERIMENT", "sneaky")

		got, err := buildEnv(linuxRelease, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := lookupLast(got, "GOEXPERIMENT"); ok {
			t.Errorf("GOEXPERIMENT = %q, want it dropped", v)
		}
	})
}

func lastValue(env []string, key string) string {
	v, _ := lookupLast(env, key)

	return v
}

func lookupLast(env []string, key string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, _ := strings.Cut(env[i], "="); k == key {
			return v, true
		}
	}

	return "", false
}

const fixtureGoMod = "module example.invalid/app\n\ngo 1.27\n"

const cleanMain = `package main

import (
	"fmt"

	"example.invalid/app/internal/greet"
)

func main() { fmt.Println(greet.Name()) }
`

func TestFenceControls(t *testing.T) {
	proxy := fixtureProxy(t)
	greet := "package greet\n\nfunc Name() string { return \"Marlowe\" }\n"

	t.Run("should pass the clean binary", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":                  fixtureGoMod,
			"cmd/app/main.go":         cleanMain,
			"internal/greet/greet.go": greet,
		}, true)

		assertFence(t, dir, env, nil)
	})

	t.Run("should stay green with a dev tool and a test-only helper", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":                  fixtureGoMod + "\ntool example.invalid/devtool/cmd/devtool\n",
			"cmd/app/main.go":         cleanMain,
			"cmd/app/main_test.go":    "package main\n\nimport (\n\t\"testing\"\n\n\t\"example.invalid/helper\"\n)\n\nfunc TestName(t *testing.T) { _ = helper.Name() }\n",
			"internal/greet/greet.go": greet,
		}, true)

		goMod, err := os.ReadFile(filepath.Join(dir, "go.mod"))
		if err != nil {
			t.Fatal(err)
		}
		for _, required := range []string{"example.invalid/devtool v1.0.0", "example.invalid/helper v1.0.0"} {
			if !strings.Contains(string(goMod), required) {
				t.Fatalf("go.mod does not require %s, so this control proves nothing:\n%s", required, goMod)
			}
		}

		assertFence(t, dir, env, nil)
	})

	t.Run("should turn red on a production import of an external package", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":          fixtureGoMod,
			"cmd/app/main.go": "package main\n\nimport \"example.invalid/helper\"\n\nfunc main() { println(helper.Name()) }\n",
		}, true)

		assertFence(t, dir, env, nil, "example.invalid/helper is from example.invalid/helper")
	})

	t.Run("should turn red on lookalikes of the module path", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":          fixtureGoMod,
			"cmd/app/main.go": "package main\n\nimport (\n\t\"example.invalid/app/extra\"\n\t\"example.invalid/apple\"\n)\n\nfunc main() { println(extra.Name(), apple.Name()) }\n",
		}, true)

		assertFence(t, dir, env, nil,
			"example.invalid/app/extra is from example.invalid/app/extra",
			"example.invalid/apple is from example.invalid/apple")
	})

	t.Run("should turn red on a replace to a local directory", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":           fixtureGoMod + "\nrequire example.invalid/helper v1.0.0\n\nreplace example.invalid/helper => ./helper\n",
			"cmd/app/main.go":  "package main\n\nimport \"example.invalid/helper\"\n\nfunc main() { println(helper.Name()) }\n",
			"helper/go.mod":    "module example.invalid/helper\n\ngo 1.27\n",
			"helper/helper.go": "package helper\n\nfunc Name() string { return \"Juniper\" }\n",
		}, true)

		assertFence(t, dir, env, nil, "example.invalid/helper is from example.invalid/helper")
	})

	t.Run("should let the release target and flags win over the caller's environment", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":                  fixtureGoMod,
			"cmd/app/main.go":         cleanMain,
			"cmd/app/release.go":      "//go:build linux && amd64 && !cgo && !sneaky\n\npackage main\n\nimport \"example.invalid/helper\"\n\nvar _ = helper.Name()\n",
			"internal/greet/greet.go": greet,
		}, true)

		elsewhere := filepath.Join(t.TempDir(), "go.work")
		writeFile(t, elsewhere, "go 1.27\n")
		t.Setenv("CGO_ENABLED", "1")
		t.Setenv("GOOS", "windows")
		t.Setenv("GOARCH", "arm64")
		t.Setenv("GOFLAGS", "-tags=sneaky")
		t.Setenv("GOWORK", elsewhere)

		assertFence(t, dir, env, nil, "example.invalid/helper is from example.invalid/helper")
	})

	sneaky := map[string]string{
		"go.mod":                  fixtureGoMod,
		"cmd/app/main.go":         cleanMain,
		"cmd/app/release.go":      "//go:build linux && amd64 && !cgo && !sneaky\n\npackage main\n\nimport \"example.invalid/helper\"\n\nvar _ = helper.Name()\n",
		"internal/greet/greet.go": greet,
	}
	noFlags := []string{"CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64", "GOWORK=off"}
	// With no GOFLAGS to carry -buildvcs=false, a PATH without git makes go list skip the repository instead.
	noGit := "PATH=/no-such-directory"

	t.Run("should refuse env that sets the build's tags", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, sneaky, true)

		found, err := Check(dir, "./cmd/app", linuxRelease, append(env, "GOFLAGS=-mod=readonly -tags=sneaky"), nil)
		if err == nil || !strings.Contains(err.Error(), "sets what the release build decides") {
			t.Errorf("fence took env that sets the build's tags: violations %q, error %v", found, err)
		}
	})

	t.Run("should drop the caller's flags when the release names none", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, sneaky, true)
		t.Setenv("GOFLAGS", "-tags=sneaky")

		assertFenceUnder(t, noFlags, dir, append(env, noGit), nil, "example.invalid/helper is from example.invalid/helper")
	})

	t.Run("should drop the flags of a go env file", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, sneaky, true)
		goEnv := filepath.Join(t.TempDir(), "env")
		writeFile(t, goEnv, "GOFLAGS=-tags=sneaky\n")
		t.Setenv("GOFLAGS", "")
		t.Setenv("GOENV", goEnv)

		assertFenceUnder(t, noFlags, dir, append(env, noGit), nil, "example.invalid/helper is from example.invalid/helper")
	})

	t.Run("should drop the flags of the user's go env -w file", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, sneaky, true)
		config := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", config)
		if userConfig, err := os.UserConfigDir(); err != nil || userConfig != config {
			t.Skipf("go env -w writes under %q here, not under XDG_CONFIG_HOME", userConfig)
		}
		writeFile(t, filepath.Join(config, "go", "env"), "GOFLAGS=-tags=sneaky\n")
		t.Setenv("GOFLAGS", "")

		assertFenceUnder(t, noFlags, dir, append(env, noGit), nil, "example.invalid/helper is from example.invalid/helper")
	})

	cgoOnly := map[string]string{
		"go.mod":                  fixtureGoMod,
		"cmd/app/main.go":         cleanMain,
		"cmd/app/cgo.go":          "//go:build cgo\n\npackage main\n\nimport \"example.invalid/helper\"\n\nvar _ = helper.Name()\n",
		"internal/greet/greet.go": greet,
	}

	t.Run("should refuse a release that leaves cgo to the machine", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, cgoOnly, true)
		release := []string{"GOOS=linux", "GOARCH=amd64", "GOWORK=off", "GOFLAGS=-buildvcs=false"}

		found, err := Check(dir, "./cmd/app", release, append(env, "PATH=/no-such-directory"), nil)
		if err == nil || !strings.Contains(err.Error(), "CGO_ENABLED") {
			t.Errorf("fence took a release without CGO_ENABLED: violations %q, error %v", found, err)
		}
	})

	t.Run("should report a cgo file's import with cgo on, with no C compiler to find", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, cgoOnly, true)
		release := []string{"CGO_ENABLED=1", "GOOS=linux", "GOARCH=amd64", "GOWORK=off", "GOFLAGS=-buildvcs=false"}

		assertFenceUnder(t, release, dir, append(env, "PATH=/no-such-directory"), nil, "example.invalid/helper is from example.invalid/helper")
	})

	t.Run("should pass a cgo file's import with cgo off", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, cgoOnly, true)

		assertFence(t, dir, env, nil)
	})

	t.Run("should drop an architecture level the release doesn't name", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":                  fixtureGoMod,
			"cmd/app/main.go":         cleanMain,
			"cmd/app/release.go":      "//go:build !amd64.v3\n\npackage main\n\nimport \"example.invalid/helper\"\n\nvar _ = helper.Name()\n",
			"internal/greet/greet.go": greet,
		}, true)
		t.Setenv("GOAMD64", "v3")

		assertFence(t, dir, env, nil, "example.invalid/helper is from example.invalid/helper")
	})

	packing := "package main\n\nimport \"example.invalid/packer\"\n\nfunc main() { println(packer.Name()) }\n"

	t.Run("should pass an allowed module at its version", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":          fixtureGoMod + "\nrequire example.invalid/packer v1.1.0\n",
			"cmd/app/main.go": packing,
		}, true)

		assertFence(t, dir, env, map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")})
	})

	t.Run("should turn red on an allowed module at another version", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":          fixtureGoMod + "\nrequire example.invalid/packer v1.0.0\n",
			"cmd/app/main.go": packing,
		}, true)

		assertFence(t, dir, env, map[string]Rule{"example.invalid/packer": Exactly("v1.1.0")},
			"example.invalid/packer is from example.invalid/packer v1.0.0, not v1.1.0")
	})

	t.Run("should turn red on an import go list cannot resolve", func(t *testing.T) {
		dir, env := fixtureModule(t, proxy, map[string]string{
			"go.mod":          fixtureGoMod,
			"cmd/app/main.go": "package main\n\nimport \"example.invalid/missing\"\n\nfunc main() { println(missing.Name()) }\n",
		}, false)

		// Any failure of go list is an error, so the control holds only when the error is this import's.
		found, err := Check(dir, "./cmd/app", linuxRelease, env, nil)
		if err == nil || !strings.Contains(err.Error(), "cannot find module providing package example.invalid/missing") {
			t.Errorf("fence didn't fail on the import go list cannot resolve: violations %q, error %v", found, err)
		}
	})
}

func assertFence(t *testing.T, dir string, env []string, allowed map[string]Rule, want ...string) {
	t.Helper()

	assertFenceUnder(t, linuxRelease, dir, env, allowed, want...)
}

func assertFenceUnder(t *testing.T, release []string, dir string, env []string, allowed map[string]Rule, want ...string) {
	t.Helper()

	found, err := Check(dir, "./cmd/app", release, env, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != len(want) {
		t.Fatalf("violations = %q, want %q", found, want)
	}
	for _, w := range want {
		if !containsLine(found, w) {
			t.Errorf("violations = %q, want %q among them", found, w)
		}
	}
}

func containsLine(lines []string, want string) bool {
	for _, l := range lines {
		if l == want {
			return true
		}
	}

	return false
}

// Modules come only from the fixture's proxy, so the controls run on a runner that can't reach the network.
func fixtureModule(t *testing.T, proxy string, files map[string]string, tidy bool) (string, []string) {
	t.Helper()

	root := t.TempDir()
	dir := filepath.Join(root, "app")
	for name, content := range files {
		writeFile(t, filepath.Join(dir, name), content)
	}

	env := []string{
		"GOPROXY=file://" + filepath.ToSlash(proxy),
		"GOSUMDB=off",
		"GONOPROXY=",
		"GONOSUMDB=",
		"GOPRIVATE=",
		"GOTOOLCHAIN=local",
		"GOMODCACHE=" + filepath.Join(root, "modcache"),
	}

	if tidy {
		cmd := exec.Command("go", "mod", "tidy")
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), env...), "GOFLAGS=-modcacherw", "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go mod tidy: %v\n%s", err, out)
		}
	}

	return dir, env
}

func fixtureProxy(t *testing.T) string {
	t.Helper()

	proxy := t.TempDir()
	modules := map[string]map[string]string{
		"example.invalid/helper": {
			"helper.go": "package helper\n\nfunc Name() string { return \"Juniper\" }\n",
		},
		"example.invalid/devtool": {
			"cmd/devtool/main.go": "package main\n\nfunc main() {}\n",
		},
		"example.invalid/app/extra": {
			"extra.go": "package extra\n\nfunc Name() string { return \"Wren\" }\n",
		},
		"example.invalid/apple": {
			"apple.go": "package apple\n\nfunc Name() string { return \"Wren\" }\n",
		},
		"example.invalid/packer": {
			"packer.go": "package packer\n\nfunc Name() string { return \"Wren\" }\n",
		},
	}
	versions := map[string][]string{"example.invalid/packer": {"v1.0.0", "v1.1.0"}}

	for path, files := range modules {
		goMod := "module " + path + "\n\ngo 1.27\n"
		files["go.mod"] = goMod
		at := filepath.Join(proxy, filepath.FromSlash(path), "@v")
		published := versions[path]
		if published == nil {
			published = []string{"v1.0.0"}
		}

		for _, version := range published {
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			for name, content := range files {
				w, err := zw.Create(path + "@" + version + "/" + name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, content); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}

			writeFile(t, filepath.Join(at, version+".info"), `{"Version":"`+version+`","Time":"2026-11-28T00:00:00Z"}`)
			writeFile(t, filepath.Join(at, version+".mod"), goMod)
			writeFile(t, filepath.Join(at, version+".zip"), archive.String())
		}
		writeFile(t, filepath.Join(at, "list"), strings.Join(published, "\n")+"\n")
	}

	return proxy
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
