// Command iosbuild prepares an isolated MyGo tool and runtime for each iOS build.
package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const module = "github.com/egoist/mygo"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "Use make help")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func command(dir string, args ...string) (string, error) {
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	b, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s: %w\n%s", strings.Join(args, " "), err, b)
	}
	return strings.TrimSpace(string(b)), nil
}

func series(folder string, legacy bool) ([]string, error) {
	var selected []string
	seen := map[string]bool{}
	for _, file := range []string{"ios16.series", "common.series"} {
		data, err := os.ReadFile(filepath.Join(folder, file))
		if err != nil {
			return nil, err
		}
		names := strings.Fields(string(data))
		if len(names) == 0 {
			return nil, fmt.Errorf("empty %s", file)
		}
		for _, name := range names {
			if filepath.Base(name) != name || !strings.HasSuffix(name, ".patch") || seen[name] {
				return nil, fmt.Errorf("invalid or duplicate patch %q", name)
			}
			if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
				return nil, err
			}
			seen[name] = true
			if legacy || file == "common.series" {
				selected = append(selected, name)
			}
		}
	}
	files, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".patch") && !seen[file.Name()] {
			return nil, fmt.Errorf("unlisted patch %s", file.Name())
		}
	}
	return selected, nil
}

func digest(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func treeHash(dir string) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		sum, err := digest(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%s\x00%s\n", name, sum)
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil)), err
}

type build struct {
	Target   string            `json:"target"`
	Minimum  string            `json:"minimum"`
	MyGo     string            `json:"mygo"`
	Tools    map[string]string `json:"tools"`
	Base     string            `json:"base_commit,omitempty"`
	Changes  string            `json:"changes,omitempty"`
	Source   string            `json:"source_sha256"`
	Patches  map[string]string `json:"patches"`
	Arch     string            `json:"arch"`
	Artifact string            `json:"artifact"`
	SHA      string            `json:"sha256"`
}

func run(target string) error {
	if os.Getenv("DEVELOPER_DIR") == "" {
		if err := os.Setenv("DEVELOPER_DIR", "/Applications/Xcode.app/Contents/Developer"); err != nil {
			return err
		}
	}
	b := build{Target: target, Tools: map[string]string{}}
	for name, args := range map[string][]string{"go": {"go", "version"}, "xcode": {"xcodebuild", "-version"}, "iphoneos": {"xcrun", "--sdk", "iphoneos", "--show-sdk-version"}, "iphonesimulator": {"xcrun", "--sdk", "iphonesimulator", "--show-sdk-version"}} {
		v, err := command(".", args...)
		if err != nil {
			return err
		}
		b.Tools[name] = v
	}
	mod, err := command(".", "go", "list", "-m", "-f", "{{.Version}} {{.Dir}}", module)
	if err != nil {
		return err
	}
	version, source, ok := strings.Cut(mod, " ")
	if !ok {
		return fmt.Errorf("MyGo missing from local cache: %s", mod)
	}
	b.MyGo = version
	if _, err := os.Stat(".git"); err == nil {
		b.Base, err = command(".", "git", "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		b.Changes, err = command(".", "git", "status", "--porcelain", "--", "cmd", "internal", "resources", "go.mod", "go.sum", "mygo.json", "patches", "scripts/iosbuild", "Makefile")
		if err != nil {
			return err
		}
	}
	switch target {
	case "mobile-check":
		if err := b.prepare(source, false); err != nil {
			return err
		}
		return b.prepare(source, true)
	case "ipa", "ios-simulator":
		return b.prepare(source, false)
	case "ipa-ios16", "ios16-simulator":
		return b.prepare(source, true)
	default:
		return fmt.Errorf("unknown target %q", target)
	}
}

func (b build) prepare(source string, legacy bool) (err error) {
	folder := filepath.Join("patches", "mygo", b.MyGo)
	names, err := series(folder, legacy)
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "shoal-ios-")
	if err != nil {
		return err
	}
	defer func() {
		if e := os.RemoveAll(tmp); e != nil && err == nil {
			err = e
		}
	}()
	app, dep := filepath.Join(tmp, "shoal"), filepath.Join(tmp, "mygo")
	if err = os.Mkdir(app, 0700); err != nil {
		return err
	}
	if _, err = command(".", "cp", "-R", "cmd", "internal", "resources", "go.mod", "go.sum", "mygo.json", app); err != nil {
		return err
	}
	b.Source, err = treeHash(app)
	if err != nil {
		return err
	}
	if err = os.CopyFS(dep, os.DirFS(source)); err != nil {
		return err
	}
	b.Patches = map[string]string{}
	for _, name := range names {
		fmt.Println("Applying", name)
		patch := filepath.Join(folder, name)
		data, e := os.ReadFile(patch)
		if e != nil {
			return e
		}
		b.Patches[name] = fmt.Sprintf("%x", sha256.Sum256(data))
		cmd := exec.Command("git", "apply", "-")
		cmd.Dir = dep
		cmd.Stdin = strings.NewReader(string(data))
		cmd.Stderr = os.Stderr
		if err = cmd.Run(); err != nil {
			return err
		}
	}
	if _, err = command(app, "go", "mod", "edit", "-replace="+module+"=../mygo"); err != nil {
		return err
	}
	for _, pkg := range []string{"cmd/mygo", "ui"} {
		path, e := command(app, "go", "list", "-f", "{{.Dir}}", module+"/"+pkg)
		if e != nil {
			return e
		}
		actual, e := os.Stat(path)
		if e != nil {
			return e
		}
		expected, e := os.Stat(filepath.Join(dep, pkg))
		if e != nil {
			return e
		}
		if !os.SameFile(actual, expected) {
			return fmt.Errorf("unexpected source %s", path)
		}
	}
	const test = "TestKeyboardRequestAfterDismissal"
	result, err := command(app, "go", "test", "-v", "-count=1", "-run", "^"+test+"$", module+"/ui")
	if err != nil {
		return err
	}
	if !strings.Contains(result, "--- PASS: "+test+" ") {
		return fmt.Errorf("keyboard regression missing: %s", result)
	}
	fmt.Println("Passed", test)
	if b.Target == "mobile-check" {
		return nil
	}
	return b.compile(app, legacy)
}

func plist(path, key string) (string, error) {
	return command(".", "plutil", "-extract", key, "raw", path)
}

func (b build) compile(app string, legacy bool) error {
	cfg := filepath.Join(app, "mygo.json")
	minimum, err := plist(cfg, "ios.minimumSystemVersion")
	if err != nil {
		return err
	}
	if minimum != "17.0" {
		return fmt.Errorf("review iOS profiles for minimum %s", minimum)
	}
	b.Minimum = minimum
	if legacy {
		b.Minimum = "16.0"
	}
	for _, args := range [][]string{
		{"plutil", "-replace", "ios.minimumSystemVersion", "-string", b.Minimum, cfg},
		{"plutil", "-insert", "ios.distribution", "-string", "unsigned", cfg},
	} {
		if _, err = command(".", args...); err != nil {
			return err
		}
	}
	if _, err = command(".", "plutil", "-convert", "json", cfg); err != nil {
		return err
	}
	sim := strings.HasSuffix(b.Target, "simulator")
	platform, out, ext := "ios", "ios-arm64", "*.ipa"
	if sim {
		platform, out, ext = "ios/simulator", "ios-simulator", "*.app"
	}
	cmd := exec.Command("go", "tool", "mygo", "build", "-platform", platform, "-skip-build-command")
	cmd.Dir = app
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		return err
	}
	paths, err := filepath.Glob(filepath.Join(app, "build", out, ext))
	if err != nil || len(paths) != 1 {
		return fmt.Errorf("expected one %s, found %v", ext, paths)
	}
	artifact := paths[0]
	bundle := artifact
	if !sim {
		if _, err = command(".", "unzip", "-tq", artifact); err != nil {
			return err
		}
		if _, err = command(".", "unzip", "-q", artifact, "-d", app); err != nil {
			return err
		}
		bundles, e := filepath.Glob(filepath.Join(app, "Payload", "*.app"))
		if e != nil || len(bundles) != 1 {
			return fmt.Errorf("invalid IPA payload %v", bundles)
		}
		bundle = bundles[0]
	}
	if err = b.verify(bundle, cfg, sim); err != nil {
		return err
	}
	profile := "ios" + strings.TrimSuffix(b.Minimum, ".0")
	b.Artifact = filepath.Base(artifact)
	if sim {
		b.SHA, err = treeHash(artifact)
	} else {
		b.SHA, err = digest(artifact)
		b.Artifact = strings.TrimSuffix(b.Artifact, ".ipa") + "-" + profile + "-unsigned.ipa"
	}
	if err != nil {
		return err
	}
	dest := filepath.Join("build", out, profile)
	if err = os.MkdirAll(dest, 0755); err != nil {
		return err
	}
	path := filepath.Join(dest, b.Artifact)
	if sim {
		if err = os.Rename(path, filepath.Join(app, "previous.app")); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err = os.Rename(artifact, path); err != nil {
		return err
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dest, "build-info.json"), append(data, '\n'), 0644); err != nil {
		return err
	}
	fmt.Println(path, b.SHA)
	return nil
}

func (b *build) verify(bundle, cfg string, sim bool) error {
	info := filepath.Join(bundle, "Info.plist")
	for key, field := range map[string]string{"MinimumOSVersion": "ios.minimumSystemVersion", "CFBundleIdentifier": "identifier", "CFBundleShortVersionString": "version"} {
		expected, err := plist(cfg, field)
		if err != nil {
			return err
		}
		actual, err := plist(info, key)
		if err != nil {
			return err
		}
		if expected != actual {
			return fmt.Errorf("%s: expected %s, got %s", key, expected, actual)
		}
	}
	name, err := plist(info, "CFBundleExecutable")
	if err != nil {
		return err
	}
	binary := filepath.Join(bundle, name)
	b.Arch, err = command(".", "xcrun", "lipo", "-archs", binary)
	if err != nil {
		return err
	}
	build, err := command(".", "xcrun", "vtool", "-show-build", binary)
	if err != nil {
		return err
	}
	platform := "IOS"
	if sim {
		platform = "IOSSIMULATOR"
	}
	if !regexp.MustCompile(`platform\s+`+platform+`\b`).MatchString(build) || !regexp.MustCompile(`minos\s+`+regexp.QuoteMeta(b.Minimum)+`\b`).MatchString(build) {
		return fmt.Errorf("unexpected Mach-O metadata: %s", build)
	}
	if sim {
		_, err = command(".", "codesign", "--verify", bundle)
		return err
	}
	if b.Arch != "arm64" {
		return fmt.Errorf("unexpected architecture %s", b.Arch)
	}
	result, err := exec.Command("codesign", "-dv", bundle).CombinedOutput()
	if err == nil || !strings.Contains(string(result), "not signed at all") {
		return fmt.Errorf("expected unsigned IPA: %s %v", result, err)
	}
	return nil
}
