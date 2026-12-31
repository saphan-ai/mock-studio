package skillcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	shared "github.com/saphan-ai/mock-studio/conformance/internal/runner"
)

// Options say what to check and how.
type Options struct {
	Root         string        // repository root: where an example runs unless it says from=skill
	Dir          string        // the mock directory, holding SKILL.md
	SkillPath    string        // the skill text to check; default Dir/SKILL.md (a test mutates a shipped skill without touching it)
	ManifestPath string        // default: Dir/mocks.manifest.json, else the only Dir/examples/*/mocks.manifest.json (of those beside a SKILL.md when several)
	Out          io.Writer     // the report; every byte is passed through the credential redactor
	Verbose      bool          // one line per passing example, naming the credentials it sends
	ServeWait    time.Duration // how long the serve block has to answer /_mock/v1/health
	ExampleWait  time.Duration // bound on one example
	// Redact is the credential redactor the check writes through; nil makes a fresh one. A test replaces
	// it to prove the redaction is what keeps a value out of the output.
	Redact *Redactor
}

// ExampleResult is the verdict on one marked block.
type ExampleResult struct {
	Name    string
	Line    int
	Status  string // PASS, FAIL or UNRUN
	Secrets []string
}

// Result is the verdict on one skill.
type Result struct {
	Dir      string
	Skill    string
	Findings []Finding
	Examples []ExampleResult
}

// Refused counts the findings that refuse the skill (an UNRUN does not).
func (r *Result) Refused() int {
	n := 0
	for _, f := range r.Findings {
		if !f.Unrun {
			n++
		}
	}
	return n
}

// Unrun counts the UNRUN findings.
func (r *Result) Unrun() int { return len(r.Findings) - r.Refused() }

// ResolveManifest finds the manifest of a mock directory.
func ResolveManifest(dir string) (string, error) {
	own := filepath.Join(dir, "mocks.manifest.json")
	if _, err := os.Stat(own); err == nil {
		return own, nil
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "examples", "*", "mocks.manifest.json"))
	if len(matches) == 1 {
		return matches[0], nil
	}
	// Several examples: the one that carries a skill of its own is the one this directory's skill describes.
	var withSkill []string
	for _, m := range matches {
		if _, err := os.Stat(filepath.Join(filepath.Dir(m), "SKILL.md")); err == nil {
			withSkill = append(withSkill, m)
		}
	}
	if len(withSkill) == 1 {
		return withSkill[0], nil
	}
	return "", fmt.Errorf("%s holds no mocks.manifest.json and %d under examples/*/; pass --manifest", dir, len(matches))
}

// Check runs every rule over the skill in o.Dir.
func Check(ctx context.Context, o Options) (*Result, error) {
	if o.ServeWait == 0 {
		o.ServeWait = 180 * time.Second
	}
	if o.ExampleWait == 0 {
		o.ExampleWait = 90 * time.Second
	}
	if o.Redact == nil {
		o.Redact = &Redactor{}
	}
	skillPath := o.SkillPath
	if skillPath == "" {
		skillPath = filepath.Join(o.Dir, "SKILL.md")
	}
	raw, err := os.ReadFile(skillPath)
	if err != nil {
		return nil, err
	}
	if o.ManifestPath == "" {
		if o.ManifestPath, err = ResolveManifest(o.Dir); err != nil {
			return nil, err
		}
	}
	m, err := LoadManifest(o.ManifestPath)
	if err != nil {
		return nil, err
	}
	s := Parse(skillPath, string(raw))
	res := &Result{Dir: o.Dir, Skill: skillPath}
	for _, b := range s.Blocks { // credentials are learnt from the blocks only, never from prose
		o.Redact.Learn(b.Text)
	}
	res.Findings = append(res.Findings, frontMatterFindings(s, m)...)
	res.Findings = append(res.Findings, namesFindings(s, m)...)
	res.Findings = append(res.Findings, tmpdirFindings(s)...)
	res.Findings = append(res.Findings, s.markerProbs...)
	(&runner{o: o, s: s, m: m, res: res}).run(ctx)
	return res, nil
}

type runner struct {
	o     Options
	s     *Skill
	m     *Manifest
	res   *Result
	ports map[int]int // port written in the skill -> free port used
	ctl   int
}

func (r *runner) add(f Finding) { r.res.Findings = append(r.res.Findings, f) }

var languages = map[string]string{"": "sh", "sh": "sh", "bash": "sh", "shell": "sh", "console": "sh", "python": "python", "py": "python", "steps": "steps"}

// block pairs a marked fence with its marker, for running.
type block struct {
	b    Block
	lang string
}

func (r *runner) run(ctx context.Context) {
	var serve *block
	var examples []block
	for _, b := range r.s.Blocks {
		if b.Marker == nil {
			continue
		}
		lang, ok := languages[b.Info]
		if !ok {
			r.add(Finding{Code: CodeMarkerInvalid, Line: b.Marker.Line,
				Message: fmt.Sprintf("The example at line %d is a %q block and the check runs only sh, python and steps blocks, so the skill is refused; change the fence or remove the marker.", b.Line, b.Info)})
			continue
		}
		bl := block{b: b, lang: lang}
		if b.Marker.Serve {
			if serve != nil {
				r.add(Finding{Code: CodeMarkerInvalid, Line: b.Marker.Line, Message: "The skill marks a second serve block and the check starts exactly one mock, so the skill is refused; keep one."})
				continue
			}
			if lang == "steps" {
				r.add(Finding{Code: CodeMarkerInvalid, Line: b.Marker.Line, Message: "The serve block is a steps block and a mock is started by a shell command, so the skill is refused."})
				continue
			}
			serve = &bl
			continue
		}
		examples = append(examples, bl)
	}
	seen := map[string]bool{}
	for _, e := range examples {
		if seen[e.b.Marker.Name] {
			r.add(Finding{Code: CodeMarkerInvalid, Line: e.b.Marker.Line, Subject: e.b.Marker.Name,
				Message: fmt.Sprintf("The example name %q is used twice and the skill is refused; every example has its own name.", e.b.Marker.Name)})
		}
		seen[e.b.Marker.Name] = true
	}
	if serve == nil {
		r.add(Finding{Code: CodeServeMissing, Message: "The skill has no serve block, so no mock can be started to run its examples and the skill is refused; mark the command that starts the mock with <!-- example serve --> directly above its fence."})
		return
	}
	if len(examples) == 0 {
		r.add(Finding{Code: CodeExampleFailed, Subject: "(none)", Message: "The skill has a serve block and no worked example, so nothing it says was run and the skill is refused; mark at least one example block with <!-- example <name> -->."})
		return
	}
	all := append([]block{*serve}, examples...)
	missing := ""
	for _, e := range all {
		for _, tool := range e.b.Marker.Requires {
			if _, err := exec.LookPath(tool); err != nil {
				missing = tool
				break
			}
		}
		if missing != "" {
			break
		}
	}
	if missing != "" { // later examples build on earlier ones, so none runs; each is counted
		for _, e := range all {
			why := fmt.Sprintf("it needs the mock and the examples before it, and the check stopped because this host has no %q", missing)
			for _, tool := range e.b.Marker.Requires {
				if _, err := exec.LookPath(tool); err != nil {
					why = fmt.Sprintf("it requires %q and this host has none", tool)
					break
				}
			}
			r.add(Finding{Code: CodeExampleUnrun, Line: e.b.Marker.Line, Subject: e.b.Marker.Name, Unrun: true,
				Message: fmt.Sprintf("The example at line %d did not run: %s, so it is UNRUN; it is not a pass.", e.b.Line, why)})
		}
		return
	}
	if !r.allocate(*serve, examples) {
		return
	}
	proc, ok := r.start(ctx, *serve)
	if !ok {
		return
	}
	defer proc.stop()
	for _, e := range examples {
		r.example(ctx, e)
	}
}

// allocate assigns a free loopback port to the control port and to every port an example declares.
func (r *runner) allocate(serve block, examples []block) bool {
	r.ports = map[int]int{}
	want := []int{r.m.ControlPort()}
	for _, e := range append([]block{serve}, examples...) {
		want = append(want, e.b.Marker.Ports...)
	}
	for _, p := range want {
		if p == 0 {
			continue
		}
		if _, dup := r.ports[p]; dup {
			continue
		}
		free, err := shared.FreePort()
		if err != nil {
			r.add(Finding{Code: CodeServeFailed, Message: fmt.Sprintf("This host refused a loopback socket (%v), so no example can run; the examples are UNRUN and this is not a pass.", err), Unrun: true})
			return false
		}
		r.ports[p] = free
	}
	r.ctl = r.ports[r.m.ControlPort()]
	if r.ctl == 0 {
		r.add(Finding{Code: CodeServeFailed, Message: "The manifest's control.url carries no port, so the check cannot reach the mock it starts and the skill is refused."})
		return false
	}
	return true
}

// rewrite replaces each port the skill writes by the free port used instead.
func (r *runner) rewrite(s string) string {
	for from, to := range r.ports {
		s = regexp.MustCompile(`\b`+strconv.Itoa(from)+`\b`).ReplaceAllString(s, strconv.Itoa(to))
	}
	return s
}

func (r *runner) dir(b block) string {
	if b.b.Marker.FromSkil {
		return r.o.Dir
	}
	return r.o.Root
}

// keptEnv names the variables an example sees of the checker's own environment, and no others: an
// example is repository-authored text, but a failing `env` in it must not print what the checker holds.
// The go toolchain's own variables stay because the serve blocks of the Go mocks are `go run` commands.
var keptEnv = []string{"PATH", "HOME", "TMPDIR", "LANG",
	"GOCACHE", "GOMODCACHE", "GOPATH", "GOFLAGS", "GOROOT", "GOTOOLCHAIN", "GOPROXY", "GOSUMDB", "GOWORK", "GOENV", "GOTMPDIR"}

// reducedEnv is the environment of an example: keptEnv from the checker's environment, each when set.
func reducedEnv() []string {
	var env []string
	for _, k := range keptEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// command builds the process of a block. A shell block runs with -e, so every line of it must work: the
// status of the block is not the status of its last command only.
func command(ctx context.Context, lang, dir, text string) *exec.Cmd {
	if lang != "python" {
		return shared.Shell(ctx, dir, reducedEnv(), text)
	}
	cmd := exec.CommandContext(ctx, "python3", "-I", "-")
	cmd.Stdin = strings.NewReader(text)
	cmd.Dir = dir
	cmd.Env = reducedEnv()
	shared.IsolateContext(cmd)
	return cmd
}

type capped struct {
	buf bytes.Buffer
	max int
	cut bool // bytes were dropped at the cap
}

func (c *capped) Write(p []byte) (int, error) {
	n := len(p)
	if room := c.max - c.buf.Len(); n > room {
		c.cut = true
		p = p[:max(room, 0)]
	}
	c.buf.Write(p)
	return n, nil
}

// text is what was captured. When the cap dropped bytes, the partial last line is dropped, the complete
// lines are redacted, and only then the last bytes are withheld as long as the longest credential the
// redactor knows. The order matters: a credential that straddles the cap is a prefix, which no redaction
// recognises (a shape the skill never held has lost its closing quote; a learnt value has lost its tail),
// and a withhold made before the redaction would cut the closing quote off a credential on a COMPLETE line.
// The withhold stays for a learnt value that spans lines.
func (c *capped) text(red *Redactor) string {
	s := c.buf.String()
	if c.cut {
		s = s[:strings.LastIndexByte(s, '\n')+1]
		s = red.Apply(s[:openQuotedShape(s)])
		s = s[:max(len(s)-red.maxLen(), 0)]
	}
	return s
}

// serving is the serve block held in the background, with the output it has printed.
type serving struct {
	*shared.Background
	log *capped
}

// stopGrace is how long the serve block has to exit after SIGTERM before the group is killed.
const stopGrace = 5 * time.Second

func (p *serving) stop() { p.Stop(stopGrace) }

// start runs the serve block in the background and waits until the control surface answers health.
func (r *runner) start(ctx context.Context, b block) (*serving, bool) {
	text := r.rewrite(b.b.Text)
	log := &capped{max: 1 << 16}
	cmd := command(context.WithoutCancel(ctx), b.lang, r.dir(b), text)
	cmd.Stdout, cmd.Stderr = log, log
	bg, err := shared.Start(cmd)
	if err != nil {
		r.add(Finding{Code: CodeServeFailed, Line: b.b.Marker.Line, Message: fmt.Sprintf("The serve block at line %d did not start (%v) and the skill is refused; fix the command.", b.b.Line, err)})
		return nil, false
	}
	p := &serving{Background: bg, log: log}
	url := "http://127.0.0.1:" + strconv.Itoa(r.ctl) + "/_mock/v1/health"
	switch p.WaitUp(ctx, url, r.o.ServeWait, 100*time.Millisecond) {
	case shared.Up:
		return p, true
	case shared.Ended:
		exit, _ := p.Exited()
		p.stop() // a child the block started may outlive it
		r.add(Finding{Code: CodeServeFailed, Line: b.b.Marker.Line, Message: fmt.Sprintf("The serve block at line %d ended before the control surface answered (%v) and the skill is refused; its output: %s", b.b.Line, exit, r.tail(log.text(r.o.Redact)))})
	case shared.TimedOut:
		p.stop()
		r.add(Finding{Code: CodeServeFailed, Line: b.b.Marker.Line, Message: fmt.Sprintf("The serve block at line %d did not answer %s within %s and the skill is refused; its output: %s", b.b.Line, url, r.o.ServeWait, r.tail(log.text(r.o.Redact)))})
	default: // the context ended
		p.stop()
	}
	return nil, false
}

// tail is the last bytes of a process's output: redacted whole first, then cut, then quoted, so a
// credential that straddles the cut is gone before there is a cut to straddle.
func (r *runner) tail(s string) string {
	s = r.o.Redact.Apply(strings.TrimSpace(s))
	if len(s) > 700 {
		s = "…" + s[len(s)-700:]
	}
	return strconv.Quote(s)
}

func (r *runner) example(ctx context.Context, b block) {
	mk := b.b.Marker
	er := ExampleResult{Name: mk.Name, Line: b.b.Line, Secrets: SecretNames(b.b.Text)}
	fail := func(code, format string, a ...any) {
		er.Status = "FAIL"
		r.add(Finding{Code: code, Line: b.b.Line, Subject: mk.Name, Message: fmt.Sprintf(format, a...)})
		r.res.Examples = append(r.res.Examples, er)
	}
	ectx, cancel := context.WithTimeout(ctx, r.o.ExampleWait)
	defer cancel()
	if b.lang == "steps" {
		if err := runSteps(ectx, r.stepsEnv(), r.rewrite(b.b.Text)); err != nil {
			fail(CodeExampleFailed, "The steps example %q (block at line %d) failed and the skill is refused: %s; fix the skill or the mock.", mk.Name, b.b.Line, r.o.Redact.Apply(err.Error()))
			return
		}
		er.Status = "PASS"
		r.res.Examples = append(r.res.Examples, er)
		return
	}
	var stdout, stderr capped
	stdout.max, stderr.max = 1<<20, 1<<16
	cmd := command(ectx, b.lang, r.dir(b), r.rewrite(b.b.Text))
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		how := err.Error()
		if ectx.Err() != nil {
			how = "it did not end within " + r.o.ExampleWait.String()
		}
		fail(CodeExampleFailed, "The example %q (block at line %d) did not exit 0 (%s) and the skill is refused; its stderr: %s; its stdout: %s", mk.Name, b.b.Line, how, r.tail(stderr.text(r.o.Redact)), r.tail(stdout.text(r.o.Redact)))
		return
	}
	if mk.Output != nil {
		want := r.rewrite(mk.Output.Text)
		if ok, why := outputMatches(want, stdout.text(r.o.Redact), r.o.Redact.Apply); !ok {
			fail(CodeOutputMismatch, "The output of the example %q (block at line %d) does not match the output block at line %d and the skill is refused: %s", mk.Name, b.b.Line, mk.Output.Line, why)
			return
		}
	}
	er.Status = "PASS"
	r.res.Examples = append(r.res.Examples, er)
}

func (r *runner) stepsEnv() stepsEnv {
	port := 0
	for _, to := range r.ports { // the first declared non-control port serves $PORT
		if to != r.ctl && (port == 0 || to < port) {
			port = to
		}
	}
	if port == 0 {
		port, _ = shared.FreePort()
	}
	return stepsEnv{Control: "http://127.0.0.1:" + strconv.Itoa(r.ctl), Port: port, Wait: 10 * time.Second, Redact: r.o.Redact.Apply}
}

// outputMatches compares a shown output block with what the example printed. Trailing whitespace and
// surrounding blank lines are ignored; a line that is exactly "..." matches any run of lines; when
// neither side contains "..." and both are one JSON value, they are compared as JSON. An empty shown
// block is what an example that prints nothing prints. red redacts the text of a reason before it is cut,
// never the text compared: two different credentials would otherwise compare equal.
func outputMatches(want, got string, red func(string) string) (bool, string) {
	wl, gl := normalise(want), normalise(got)
	if len(wl) == 0 {
		if len(gl) == 0 {
			return true, ""
		}
		return false, "the output block is empty and the example printed " + clip(red, strings.Join(gl, " "))
	}
	hasWild := false
	for _, l := range wl {
		if l == "..." {
			hasWild = true
		}
	}
	if !hasWild {
		var wv, gv any
		if json.Unmarshal([]byte(strings.Join(wl, "\n")), &wv) == nil && json.Unmarshal([]byte(strings.Join(gl, "\n")), &gv) == nil {
			if reflect.DeepEqual(wv, gv) {
				return true, ""
			}
			return false, "both are JSON and differ: shown " + clip(red, strings.Join(wl, " ")) + " but the example printed " + clip(red, strings.Join(gl, " "))
		}
	}
	segs := [][]string{{}}
	for _, l := range wl {
		if l == "..." {
			segs = append(segs, []string{})
			continue
		}
		segs[len(segs)-1] = append(segs[len(segs)-1], l)
	}
	pos := 0
	for i, seg := range segs {
		if len(seg) == 0 {
			continue
		}
		first, last := i == 0, i == len(segs)-1
		at := -1
		for start := pos; start+len(seg) <= len(gl); start++ {
			if (first && start != 0) || (last && start+len(seg) != len(gl)) {
				if first && start != 0 {
					break
				}
				continue
			}
			if equalLines(gl[start:start+len(seg)], seg) {
				at = start
				break
			}
		}
		if at < 0 {
			return false, "shown line " + strconv.Itoa(i+1) + " of the output block, " + clip(red, seg[0]) + ", is not what the example printed: " + clip(red, firstDifference(seg, gl))
		}
		pos = at + len(seg)
	}
	return true, ""
}

func equalLines(a, b []string) bool {
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func firstDifference(seg, got []string) string {
	if len(got) == 0 {
		return "it printed nothing"
	}
	for i := range seg {
		if i >= len(got) || seg[i] != got[i] {
			if i < len(got) {
				return fmt.Sprintf("line %d printed %s", i+1, got[i])
			}
			return fmt.Sprintf("it printed %d lines and the output block has more", len(got))
		}
	}
	return "the lines are in another place or order"
}

func normalise(s string) []string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// clip redacts s whole, then cuts it at 160 bytes, then quotes it: a credential that straddles the cut
// is gone before there is a cut.
func clip(red func(string) string, s string) string {
	s = red(s)
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return strconv.Quote(s)
}
