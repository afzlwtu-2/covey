//go:build !slim || agents || mcp

// env_check: the toolchain pins a project declares (Go, Flutter/Dart, Node, JDK, Android SDK, Gradle) against what this device has, and whether offline caches (Go modules, pub, Gradle, npm) are enough to build without network.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func envCheckTool() mcpTool {
	return mcpTool{Name: "env_check", Description: "Before building: the toolchain versions a project pins (go.mod, pubspec.yaml, package.json/.nvmrc, Gradle and Android settings, AGENTS.md) against what this device has, what is missing or mismatched, and whether the Go, pub, Gradle and npm caches can build it offline. Log installs with tool_installed_add.",
		Schema: schema(map[string]string{"folder": "Absolute project folder (default: this chat's folder or cwd)."}), run: toolEnvCheck}
}

type envItem struct {
	Tool    string `json:"tool"`
	Wants   string `json:"wants,omitempty"`
	From    string `json:"from,omitempty"`
	Have    string `json:"have,omitempty"`
	Status  string `json:"status"` // ok, missing, mismatch, unknown
	Details string `json:"details,omitempty"`
}

var (
	reGoDirective  = regexp.MustCompile(`(?m)^go\s+(\d+\.\d+(?:\.\d+)?)`)
	reGoToolchain  = regexp.MustCompile(`(?m)^toolchain\s+go(\S+)`)
	reVersion      = regexp.MustCompile(`\d+\.\d+(?:\.\d+)?`)
	rePinVersion   = regexp.MustCompile(`\d+(?:\.\d+)*`)
	reFlutterEnv   = regexp.MustCompile(`(?m)^\s+flutter:\s*["']?([^"'\n]+)`)
	reDartEnv      = regexp.MustCompile(`(?m)^\s+sdk:\s*["']?([^"'\n]+)`)
	reCompileSdk   = regexp.MustCompile(`compileSdk(?:Version)?\s*[=(]?\s*(\d+)`)
	reNdk          = regexp.MustCompile(`ndkVersion\s*=?\s*["']([^"']+)`)
	reBuildTools   = regexp.MustCompile(`buildToolsVersion\s*=?\s*["']([^"']+)`)
	reJavaVersion  = regexp.MustCompile(`(?:JavaVersion\.VERSION_|jvmToolchain\(|JvmTarget\.JVM_)(\d+)`)
	reGradleDist   = regexp.MustCompile(`gradle-([\d.]+)-(?:bin|all)\.zip`)
	reAgentsPinned = regexp.MustCompile(`(?i)\b(Flutter|JDK|Temurin JDK|Node(?:\.js)?|Go)\s+v?(\d+\.\d+(?:\.\d+)?)`)
	reGoRequire    = regexp.MustCompile(`^\s*(?:require\s+)?([\w.\-~/]+\.[\w.\-~/]+)\s+(v\S+)`)
)

func runVersion(ctx context.Context, name string, args ...string) string {
	if _, err := exec.LookPath(name); err != nil {
		return ""
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(cctx, name, args...).CombinedOutput()
	return strings.TrimSpace(string(out))
}

// versionAtLeast compares dotted versions numerically.
func versionAtLeast(have, want string) bool {
	h, w := strings.Split(have, "."), strings.Split(want, ".")
	for i := 0; i < len(w); i++ {
		var a, b int
		if i < len(h) {
			a = atoiSafe(h[i])
		}
		b = atoiSafe(w[i])
		if a != b {
			return a > b
		}
	}
	return true
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// constraintOK checks a version against a pin: "1.2.3" (exact prefix), ">=1.2", "^1.2" or a range.
func constraintOK(have, pin string) bool {
	pin = strings.TrimSpace(pin)
	if have == "" || pin == "" {
		return true
	}
	if strings.HasPrefix(pin, "^") {
		v := strings.TrimPrefix(pin, "^")
		return versionAtLeast(have, v) && strings.SplitN(have, ".", 2)[0] == strings.SplitN(v, ".", 2)[0]
	}
	if strings.Contains(pin, ">=") || strings.Contains(pin, "<") || strings.Contains(pin, ">") {
		for _, part := range strings.Fields(strings.ReplaceAll(pin, ",", " ")) {
			v := reVersion.FindString(part)
			switch {
			case strings.HasPrefix(part, ">="):
				if !versionAtLeast(have, v) {
					return false
				}
			case strings.HasPrefix(part, "<="):
				if !versionAtLeast(v, have) {
					return false
				}
			case strings.HasPrefix(part, "<"):
				if versionAtLeast(have, v) {
					return false
				}
			case strings.HasPrefix(part, ">"):
				if !versionAtLeast(have, v) || have == v {
					return false
				}
			}
		}
		return true
	}
	// An exact pin: "21" matches 21.x, "3.50.0" matches 3.50.0.
	v := rePinVersion.FindString(pin)
	return v == "" || have == v || strings.HasPrefix(have, v+".")
}

func readText(p string) string {
	b, err := os.ReadFile(p)
	if err != nil || len(b) > 4<<20 {
		return ""
	}
	return string(b)
}

// manifestDirs are the project root and its direct subfolders that hold a manifest (monorepos).
func manifestDirs(root string) []string {
	dirs := []string{root}
	entries, _ := os.ReadDir(root)
	for _, en := range entries {
		if !en.IsDir() || strings.HasPrefix(en.Name(), ".") || en.Name() == "node_modules" || en.Name() == "build" {
			continue
		}
		d := filepath.Join(root, en.Name())
		for _, m := range []string{"go.mod", "pubspec.yaml", "package.json", "build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts"} {
			if _, err := os.Stat(filepath.Join(d, m)); err == nil {
				dirs = append(dirs, d)
				break
			}
		}
	}
	return dirs
}

// goModCached reports whether a module version is in the module cache.
func goModCached(cache, path, version string) bool {
	var b strings.Builder
	for _, r := range path {
		if r >= 'A' && r <= 'Z' {
			b.WriteByte('!')
			b.WriteRune(r + 'a' - 'A')
		} else {
			b.WriteRune(r)
		}
	}
	_, err := os.Stat(filepath.Join(cache, "cache", "download", b.String(), "@v", version+".mod"))
	return err == nil
}

func toolEnvCheck(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	folder, err := resolveProjectFolder(ctx, e, argString(a, "folder"))
	if err != nil {
		return nil, err
	}
	root, _ := projectRoot(folder)
	home, _ := os.UserHomeDir()
	var items []envItem
	offline := map[string]any{}
	rel := func(p string) string {
		if r, err := filepath.Rel(root, p); err == nil {
			return r
		}
		return p
	}
	agents := readText(filepath.Join(root, "AGENTS.md"))

	for _, dir := range manifestDirs(root) {
		// Go
		if mod := readText(filepath.Join(dir, "go.mod")); mod != "" {
			want := ""
			if m := reGoToolchain.FindStringSubmatch(mod); m != nil {
				want = m[1]
			} else if m := reGoDirective.FindStringSubmatch(mod); m != nil {
				want = ">=" + m[1]
			}
			it := envItem{Tool: "go", Wants: want, From: rel(filepath.Join(dir, "go.mod"))}
			if v := reVersion.FindString(runVersion(ctx, "go", "version")); v == "" {
				it.Status = "missing"
			} else {
				it.Have = v
				it.Status = "ok"
				if !constraintOK(v, want) {
					it.Status = "mismatch"
				}
				cache := runVersion(ctx, "go", "env", "GOMODCACHE")
				missing, total := 0, 0
				sc := bufio.NewScanner(strings.NewReader(mod))
				inBlock := false
				for sc.Scan() {
					line := sc.Text()
					switch {
					case strings.HasPrefix(line, "require ("):
						inBlock = true
						continue
					case inBlock && strings.HasPrefix(line, ")"):
						inBlock = false
						continue
					}
					if !inBlock && !strings.HasPrefix(line, "require ") {
						continue
					}
					if m := reGoRequire.FindStringSubmatch(line); m != nil {
						total++
						if cache != "" && !goModCached(cache, m[1], m[2]) {
							missing++
						}
					}
				}
				offline["go_modules"] = map[string]any{"required": total, "not_cached": missing, "offline_ok": missing == 0}
			}
			items = append(items, it)
		}
		// Flutter / Dart
		if spec := readText(filepath.Join(dir, "pubspec.yaml")); spec != "" {
			fl := envItem{Tool: "flutter", From: rel(filepath.Join(dir, "pubspec.yaml"))}
			if m := reFlutterEnv.FindStringSubmatch(spec); m != nil {
				fl.Wants = strings.TrimSpace(m[1])
			}
			if m := reAgentsPinned.FindAllStringSubmatch(agents, -1); m != nil {
				for _, x := range m {
					if strings.EqualFold(x[1], "flutter") {
						fl.Wants, fl.From = x[2], "AGENTS.md"
					}
				}
			}
			var fv struct {
				FrameworkVersion string `json:"frameworkVersion"`
				DartSdkVersion   string `json:"dartSdkVersion"`
			}
			out := runVersion(ctx, "flutter", "--version", "--machine")
			if i := strings.Index(out, "{"); i >= 0 {
				_ = json.Unmarshal([]byte(out[i:]), &fv)
			}
			if fv.FrameworkVersion == "" {
				fl.Status = "missing"
			} else {
				fl.Have, fl.Status = fv.FrameworkVersion, "ok"
				if !constraintOK(fv.FrameworkVersion, fl.Wants) {
					fl.Status = "mismatch"
				}
			}
			items = append(items, fl)
			if m := reDartEnv.FindStringSubmatch(spec); m != nil && fv.DartSdkVersion != "" {
				d := envItem{Tool: "dart", Wants: strings.TrimSpace(m[1]), From: rel(filepath.Join(dir, "pubspec.yaml")), Have: reVersion.FindString(fv.DartSdkVersion), Status: "ok"}
				if !constraintOK(d.Have, d.Wants) {
					d.Status = "mismatch"
				}
				items = append(items, d)
			}
			// pub cache: every locked hosted package present.
			if lock := readText(filepath.Join(dir, "pubspec.lock")); lock != "" {
				pubCache := firstNonEmptyString(os.Getenv("PUB_CACHE"), filepath.Join(home, ".pub-cache"))
				missing, total := 0, 0
				var name, source, version string
				flush := func() {
					if name != "" && source == "hosted" && version != "" {
						total++
						if _, err := os.Stat(filepath.Join(pubCache, "hosted", "pub.dev", name+"-"+version)); err != nil {
							missing++
						}
					}
					name, source, version = "", "", ""
				}
				for _, line := range strings.Split(lock, "\n") {
					t := strings.TrimSpace(line)
					switch {
					case strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(line, ":"):
						flush()
						name = strings.TrimSuffix(t, ":")
					case strings.HasPrefix(line, "    source:"):
						source = strings.TrimSpace(strings.TrimPrefix(t, "source:"))
					case strings.HasPrefix(line, "    version:"):
						version = strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "version:")), `"`)
					}
				}
				flush()
				offline["pub"] = map[string]any{"locked": total, "not_cached": missing, "offline_ok": missing == 0, "hint": "flutter pub get --offline"}
			}
		}
		// Node
		if pkg := readText(filepath.Join(dir, "package.json")); pkg != "" {
			var p struct {
				Engines map[string]string `json:"engines"`
			}
			_ = json.Unmarshal([]byte(pkg), &p)
			it := envItem{Tool: "node", Wants: p.Engines["node"], From: rel(filepath.Join(dir, "package.json"))}
			for _, f := range []string{".nvmrc", ".node-version"} {
				if v := strings.TrimSpace(readText(filepath.Join(dir, f))); v != "" {
					it.Wants, it.From = strings.TrimPrefix(v, "v"), rel(filepath.Join(dir, f))
				}
			}
			if v := reVersion.FindString(runVersion(ctx, "node", "--version")); v == "" {
				it.Status = "missing"
			} else {
				it.Have, it.Status = v, "ok"
				if !constraintOK(v, it.Wants) {
					it.Status = "mismatch"
				}
			}
			items = append(items, it)
			_, err := os.Stat(filepath.Join(dir, "node_modules"))
			offline["npm"] = map[string]any{"node_modules": err == nil, "offline_ok": err == nil, "hint": "npm ci --prefer-offline"}
		}
	}

	// Android and Gradle (root, android/ and app/android/).
	for _, d := range []string{root, filepath.Join(root, "android"), filepath.Join(root, "app", "android")} {
		var gradle string
		for _, f := range []string{"app/build.gradle.kts", "app/build.gradle", "build.gradle.kts", "build.gradle"} {
			gradle += readText(filepath.Join(d, f))
		}
		wrapper := readText(filepath.Join(d, "gradle", "wrapper", "gradle-wrapper.properties"))
		if gradle == "" && wrapper == "" {
			continue
		}
		if m := reGradleDist.FindStringSubmatch(wrapper); m != nil {
			matches, _ := filepath.Glob(filepath.Join(home, ".gradle", "wrapper", "dists", "gradle-"+m[1]+"-*"))
			it := envItem{Tool: "gradle", Wants: m[1], From: rel(filepath.Join(d, "gradle", "wrapper", "gradle-wrapper.properties")), Status: "missing", Details: "wrapper distribution not downloaded"}
			if len(matches) > 0 {
				it.Status, it.Have, it.Details = "ok", m[1], ""
			}
			items = append(items, it)
			_, err := os.Stat(filepath.Join(home, ".gradle", "caches", "modules-2"))
			offline["gradle"] = map[string]any{"wrapper_cached": len(matches) > 0, "dependency_cache": err == nil, "hint": "./gradlew --offline (fails fast if a dependency is not cached)"}
		}
		sdk := firstNonEmptyString(os.Getenv("ANDROID_HOME"), os.Getenv("ANDROID_SDK_ROOT"))
		for _, line := range strings.Split(readText(filepath.Join(d, "local.properties")), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "sdk.dir="); ok {
				sdk = v
			}
		}
		check := func(tool, want, sub string) {
			if want == "" {
				return
			}
			it := envItem{Tool: tool, Wants: want, From: rel(d), Status: "missing"}
			if sdk == "" {
				it.Details = "no Android SDK (set sdk.dir in local.properties or ANDROID_HOME)"
			} else if _, err := os.Stat(filepath.Join(sdk, sub)); err == nil {
				it.Status, it.Have = "ok", want
			} else {
				it.Details = filepath.Join(sdk, sub) + " not installed"
			}
			items = append(items, it)
		}
		if m := reCompileSdk.FindStringSubmatch(gradle); m != nil {
			check("android-platform", m[1], filepath.Join("platforms", "android-"+m[1]))
		}
		if m := reNdk.FindStringSubmatch(gradle); m != nil {
			check("android-ndk", m[1], filepath.Join("ndk", m[1]))
		}
		if m := reBuildTools.FindStringSubmatch(gradle); m != nil {
			check("android-build-tools", m[1], filepath.Join("build-tools", m[1]))
		}
		if m := reJavaVersion.FindStringSubmatch(gradle); m != nil {
			items = append(items, envItem{Tool: "java-target", Wants: m[1], From: rel(d), Status: "ok", Details: "bytecode target; any JDK >= it builds"})
		}
		break
	}
	// JDK: the version AGENTS.md pins, else any JDK.
	jdkWant, jdkFrom := "", ""
	for _, x := range reAgentsPinned.FindAllStringSubmatch(agents, -1) {
		if strings.Contains(strings.ToLower(x[1]), "jdk") {
			jdkWant, jdkFrom = x[2], "AGENTS.md"
		}
	}
	if jdkWant != "" || len(items) > 0 && hasTool(items, "gradle") {
		it := envItem{Tool: "jdk", Wants: jdkWant, From: jdkFrom}
		if v := reVersion.FindString(runVersion(ctx, "java", "-version")); v == "" {
			it.Status = "missing"
		} else {
			it.Have, it.Status = v, "ok"
			if !constraintOK(v, jdkWant) {
				it.Status = "mismatch"
			}
		}
		items = append(items, it)
	}

	problems := []string{}
	for _, it := range items {
		if it.Status == "missing" || it.Status == "mismatch" {
			problems = append(problems, it.Tool+" "+it.Status)
		}
	}
	out := map[string]any{"project": root, "toolchain": items, "offline": offline, "problems": problems,
		"record": "Check ~/.afzl-covey/guides/tools-installed.md before installing; log installs with tool_installed_add. Large SDK downloads wait for office Wi-Fi."}
	if len(items) == 0 {
		out["note"] = "No toolchain pins found (go.mod, pubspec.yaml, package.json, Gradle)."
	}
	return out, nil
}

func hasTool(items []envItem, tool string) bool {
	for _, it := range items {
		if it.Tool == tool {
			return true
		}
	}
	return false
}
