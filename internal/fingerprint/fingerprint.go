// Package fingerprint groups log lines that describe the same error.
//
// Two lines get the same fingerprint when their messages match after removing
// the parts that vary (ids, numbers, quoted values) and their top in-app stack
// frames name the same functions in the same files. Line numbers are left out
// on purpose: a deploy that adds a line above a bug must not turn an old error
// into a "new" one.
package fingerprint

import (
	"crypto/sha1"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
)

// Frame is one stack frame.
type Frame struct {
	Func string `json:"func"`
	File string `json:"file"`
	Line int    `json:"line"`
}

// Signature is the stable identity of an error.
type Signature struct {
	ID       string  `json:"id"`
	Title    string  `json:"title"`
	Message  string  `json:"normalized_message"`
	Frames   []Frame `json:"frames,omitempty"` // in-app frames, top first
	Language string  `json:"language,omitempty"`
}

// Options tune how frames are read.
type Options struct {
	// StripPrefixes are removed from frame paths so they match repo paths,
	// for example "/app/" or "/home/runner/work/shop/shop/".
	StripPrefixes []string
	// MaxFrames is how many in-app frames go into the fingerprint (default 5).
	MaxFrames int
}

var (
	reUUID   = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reHexPtr = regexp.MustCompile(`(?i)\b0x[0-9a-f]+\b`)
	reLongHx = regexp.MustCompile(`(?i)\b[0-9a-f]{16,}\b`)
	reEmail  = regexp.MustCompile(`[\w.+-]+@[\w-]+\.[\w.]+`)
	reIP     = regexp.MustCompile(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b`)
	reQuoted = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	reNum    = regexp.MustCompile(`\b\d+(\.\d+)?(ms|s|m|h|µs|ns)?\b`)
	reSpace  = regexp.MustCompile(`\s+`)

	reGoFile   = regexp.MustCompile(`^\s+(\S+\.go):(\d+)`)
	reGoFunc   = regexp.MustCompile(`^([\w./*()\-\[\]]+)\(.*\)$`)
	rePyFrame  = regexp.MustCompile(`^\s*File "([^"]+)", line (\d+), in (\S+)`)
	reJavaLine = regexp.MustCompile(`^\s*at ([\w.$<>]+)\(([\w.$]+):(\d+)\)`)
	reNodeLine = regexp.MustCompile(`^\s*at (?:(\S+) \()?([^():]+):(\d+):\d+\)?$`)
	// .NET: "at Ns.Class.Method(args) in /src/File.cs:line 42"; the
	// "in file:line N" part is absent for framework frames. The
	// function must contain a dot (namespace) so a message line like
	// "at home (now)" is not read as a frame. Generic arity/method
	// type arguments (Repo`1.Find[T]) are part of the name.
	reDotNetLine = regexp.MustCompile(`^\s*at ((?:[\w` + "`" + `]+(?:\[[^\]]*\])?\.)+[\w` + "`" + `]+(?:\[[^\]]*\])?)\([^):]*\)(?: in (.+):line (\d+))?$`)
	// Ruby: "/app/models/order.rb:12:in 'total'" (older Rubies use a
	// backtick before the method name); the :in part may be absent.
	reRubyLine = regexp.MustCompile("^\s*(\S+\.rb):(\d+)(?::in [`'](.+?)['`])?$")
)

// NormalizeMessage removes the parts of a message that change between
// occurrences of the same error.
func NormalizeMessage(msg string) string {
	if i := strings.IndexAny(msg, "\n"); i >= 0 {
		msg = msg[:i]
	}
	m := reUUID.ReplaceAllString(msg, "<uuid>")
	m = reEmail.ReplaceAllString(m, "<email>")
	m = reIP.ReplaceAllString(m, "<ip>")
	m = reHexPtr.ReplaceAllString(m, "<hex>")
	m = reLongHx.ReplaceAllString(m, "<hex>")
	m = reQuoted.ReplaceAllString(m, "<str>")
	m = reNum.ReplaceAllString(m, "<n>")
	m = reSpace.ReplaceAllString(strings.TrimSpace(m), " ")
	if len(m) > 200 {
		m = m[:200]
	}
	return m
}

// ParseFrames reads frames from Go, Python, Java/Kotlin, Node.js, .NET and Ruby stack traces.
// It returns all frames (top first) and the detected language.
func ParseFrames(stack string) ([]Frame, string) {
	lines := strings.Split(strings.ReplaceAll(stack, "\r\n", "\n"), "\n")
	var frames []Frame
	lang := ""
	var pyFrames []Frame
	for i, ln := range lines {
		if m := reGoFile.FindStringSubmatch(ln); m != nil {
			lang = "go"
			fn := ""
			if i > 0 {
				if fm := reGoFunc.FindStringSubmatch(strings.TrimSpace(lines[i-1])); fm != nil {
					fn = fm[1]
				}
			}
			frames = append(frames, Frame{Func: fn, File: m[1], Line: atoi(m[2])})
			continue
		}
		if m := rePyFrame.FindStringSubmatch(ln); m != nil {
			lang = "python"
			pyFrames = append(pyFrames, Frame{Func: m[3], File: m[1], Line: atoi(m[2])})
			continue
		}
		if m := reDotNetLine.FindStringSubmatch(ln); m != nil {
			lang = "dotnet"
			frames = append(frames, Frame{Func: m[1], File: m[2], Line: atoi(m[3])})
			continue
		}
		if m := reRubyLine.FindStringSubmatch(ln); m != nil {
			lang = "ruby"
			frames = append(frames, Frame{Func: m[3], File: m[1], Line: atoi(m[2])})
			continue
		}
		if m := reJavaLine.FindStringSubmatch(ln); m != nil {
			lang = "java"
			frames = append(frames, Frame{Func: m[1], File: m[2], Line: atoi(m[3])})
			continue
		}
		if m := reNodeLine.FindStringSubmatch(ln); m != nil {
			lang = "node"
			frames = append(frames, Frame{Func: m[1], File: m[2], Line: atoi(m[3])})
		}
	}
	// Python prints the innermost frame last; flip it so the top comes first.
	for i := len(pyFrames) - 1; i >= 0; i-- {
		frames = append(frames, pyFrames[i])
	}
	return frames, lang
}

// InApp reports whether a frame belongs to the application rather than the
// runtime, the standard library or a dependency.
func InApp(f Frame) bool {
	p := f.File
	for _, s := range []string{
		"/usr/local/go/", "/usr/lib/go", "/go/pkg/mod/", "/vendor/", "runtime/", "net/http/",
		"site-packages/", "dist-packages/", "/lib/python", "node_modules/", "node:internal", "/gems/",
	} {
		if strings.Contains(p, s) || strings.HasPrefix(p, s) {
			return false
		}
	}
	for _, s := range []string{"runtime.", "java.", "javax.", "sun.", "jdk.", "kotlin.", "org.springframework.", "System.", "Microsoft."} {
		if strings.HasPrefix(f.Func, s) {
			return false
		}
	}
	return true
}

// Compute builds the signature for one error.
func Compute(message, stack string, opt Options) Signature {
	max := opt.MaxFrames
	if max <= 0 {
		max = 5
	}
	all, lang := ParseFrames(stack)
	var app []Frame
	for _, f := range all {
		if !InApp(f) {
			continue
		}
		f.File = stripPrefix(f.File, opt.StripPrefixes)
		app = append(app, f)
		if len(app) == max {
			break
		}
	}
	norm := NormalizeMessage(message)
	var b strings.Builder
	b.WriteString(norm)
	for _, f := range app {
		b.WriteString("|")
		b.WriteString(f.Func)
		b.WriteString("@")
		b.WriteString(f.File)
	}
	sum := sha1.Sum([]byte(b.String()))
	title := norm
	if len(app) > 0 && app[0].Func != "" {
		title += " in " + shortFunc(app[0].Func)
	}
	return Signature{ID: hex.EncodeToString(sum[:])[:12], Title: title, Message: norm, Frames: app, Language: lang}
}

func stripPrefix(p string, prefixes []string) string {
	for _, pre := range prefixes {
		if strings.HasPrefix(p, pre) {
			return strings.TrimPrefix(p, pre)
		}
	}
	// Go builds often record absolute paths; keep the part from a well-known
	// project directory onward so it lines up with repo paths.
	for _, dir := range []string{"/internal/", "/cmd/", "/pkg/", "/src/", "/app/"} {
		if i := strings.Index(p, dir); i >= 0 {
			return strings.TrimPrefix(p[i+1:], "app/")
		}
	}
	return strings.TrimPrefix(p, "/")
}

func shortFunc(fn string) string {
	if i := strings.LastIndex(fn, "/"); i >= 0 {
		fn = fn[i+1:]
	}
	return fn
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
