package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"runner"
)

// Programs run under Linux's limits, as in every language image. CI runs these
// tests on Linux; on a Mac, run them in Docker (README.md).
func needLinux(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("running programs needs Linux")
	}
}

// A language whose programs are shell scripts, so the tests need no compiler
func shell(compile string) *runner.Language {
	return &runner.Language{
		ID:         "shell",
		SourceFile: "main.sh",
		Compile:    compile,
		Run:        "sh main.sh",
		Limits:     runner.Limits{CPUSeconds: 2, WallSeconds: 3, MemoryKb: 64000, OutputKb: 1024},
	}
}

func mustRun(t *testing.T, language *runner.Language, req *Request, processes int) *Result {
	t.Helper()
	needLinux(t)
	result, err := execute(context.Background(), plan(language, req), processes)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRunsAProgramWithItsInput(t *testing.T) {
	res := mustRun(t, shell(""), &Request{Source: `read name; echo "hello, $name"; echo oops >&2`, Stdin: "world\n"}, 0)

	if res.Status != "ok" || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("got %+v", res)
	}
	if res.Stdout != "hello, world\n" || res.Stderr != "oops\n" || res.CompileOutput != "" {
		t.Fatalf("got %+v", res)
	}
	if res.WallSeconds <= 0 {
		t.Fatalf("no run time: %+v", res)
	}
}

func TestCompilesThenRuns(t *testing.T) {
	language := shell("echo compiling; cp main.sh built.sh")
	language.Run = "sh built.sh"

	res := mustRun(t, language, &Request{Source: "echo built"}, 0)

	if res.Status != "ok" || res.CompileOutput != "compiling\n" || res.Stdout != "built\n" {
		t.Fatalf("got %+v", res)
	}
}

func TestStopsAtACompileError(t *testing.T) {
	res := mustRun(t, shell("echo 'main.sh:1: bad' >&2; exit 3"), &Request{Source: "echo never"}, 0)

	if res.Status != "compile_error" || res.CompileOutput != "main.sh:1: bad\n" || res.ExitCode != nil || res.Stdout != "" || res.WallSeconds != 0 {
		t.Fatalf("got %+v", res)
	}
}

func TestSaysHowAProgramEnded(t *testing.T) {
	// Over the output limit, the kernel and the agent race to end the program
	const anyCode = -1
	cases := []struct {
		name, source, status string
		limits               runner.Limits
		exitCode             int
	}{
		{"fails", "exit 7", "failed", runner.Limits{}, 7},
		{"crashes", "kill -SEGV $$", "failed", runner.Limits{}, 139},
		{"isn't there", "exec ./nothing", "failed", runner.Limits{}, 127},
		{"uses up its CPU time", "while :; do :; done", "timed_out", runner.Limits{CPUSeconds: 1, WallSeconds: 5}, 152},
		{"uses up its CPU time, ignoring the warning", "trap '' XCPU; while :; do :; done", "timed_out", runner.Limits{CPUSeconds: 1, WallSeconds: 5}, 137},
		{"runs too long", "sleep 30", "timed_out", runner.Limits{WallSeconds: 1}, 137},
		{"runs too long in the background", "sleep 30 & wait", "timed_out", runner.Limits{WallSeconds: 1}, 137},
		{"prints too much", "exec yes", "output_limit", runner.Limits{OutputKb: 1}, anyCode},
		{"prints too much, ignoring the signal", "trap '' XFSZ; yes; exit 1", "output_limit", runner.Limits{OutputKb: 1}, anyCode},
		{"prints too much, then waits", "trap '' XFSZ; yes; sleep 30", "output_limit", runner.Limits{OutputKb: 1, WallSeconds: 20}, anyCode},
		{"prints too many errors", "exec yes >&2", "output_limit", runner.Limits{OutputKb: 1}, anyCode},
		// A program's own exit code isn't taken for one of the runner's
		{"exits with a time-out's code", "exit 124", "failed", runner.Limits{}, 124},
		{"exits with the CPU limit's code", "exit 152", "failed", runner.Limits{}, 152},
		{"exits with the output limit's code", "exit 153", "failed", runner.Limits{}, 153},
		{"exits with a kill's code", "exit 137", "failed", runner.Limits{}, 137},
		// dd holds a block this big in memory
		{"uses too much memory", "exec dd if=/dev/zero of=/dev/null bs=200M count=1000", "out_of_memory", runner.Limits{MemoryKb: 64000}, 137},
		{"uses the memory it may", "dd if=/dev/zero of=/dev/null bs=20M count=20 2>/dev/null", "ok", runner.Limits{MemoryKb: 64000}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			started := time.Now()

			res := mustRun(t, shell(""), &Request{Source: c.source, Limits: c.limits}, 0)

			if res.Status != c.status || res.ExitCode == nil || (c.exitCode != anyCode && *res.ExitCode != c.exitCode) {
				code := -1
				if res.ExitCode != nil {
					code = *res.ExitCode
				}
				t.Errorf("got %s, exit %d; want %s, exit %d (stderr %q)", res.Status, code, c.status, c.exitCode, res.Stderr)
			}
			if time.Since(started) > 5*time.Second {
				t.Errorf("took %s", time.Since(started))
			}
		})
	}
}

func TestKeepsTheOutputOfAProgramItStops(t *testing.T) {
	res := mustRun(t, shell(""), &Request{Source: "echo first; sleep 30", Limits: runner.Limits{WallSeconds: 1}}, 0)

	if res.Status != "timed_out" || res.Stdout != "first\n" || res.WallSeconds < 1 {
		t.Fatalf("got %+v", res)
	}

	res = mustRun(t, shell(""), &Request{Source: "exec yes", Limits: runner.Limits{OutputKb: 2}}, 0)
	if len(res.Stdout) != 2048 {
		t.Fatalf("kept %d bytes of 2048", len(res.Stdout))
	}
}

func TestCapsTheProcesses(t *testing.T) {
	// More than the cap allows, however many this user already runs
	source := `i=0; while [ $i -lt 400 ]; do sleep 2 & i=$((i+1)); done; echo all`

	res := mustRun(t, shell(""), &Request{Source: source}, 100)

	if res.Status != "failed" || strings.Contains(res.Stdout, "all") {
		t.Fatalf("got %+v", res)
	}
}

func TestAProgramCantForgeItsResult(t *testing.T) {
	// It can reach its output's files by name, and swap them if they're its own
	source := `ln -sf /etc/passwd ../stdout; ln -sf /etc/passwd ../stderr; echo real; exit 3`

	res := mustRun(t, shell(""), &Request{Source: source}, 0)

	if res.Status != "failed" || *res.ExitCode != 3 || strings.Contains(res.Stdout+res.Stderr, "root:") || !strings.Contains(res.Stdout, "real") {
		t.Fatalf("got %+v", res)
	}
}

func TestAProgramCanOpenItsStreamsByName(t *testing.T) {
	res := mustRun(t, shell(""), &Request{Source: `cat /dev/stdin >> /dev/stdout; echo err >> /dev/stderr`, Stdin: "in\n"}, 0)

	if res.Status != "ok" || res.Stdout != "in\n" || res.Stderr != "err\n" {
		t.Fatalf("got %+v", res)
	}
}

func TestKeepsTheAgentsSecretsFromThePrograms(t *testing.T) {
	t.Setenv("RUNNER_AGENT_SECRET", "s3cret")

	res := mustRun(t, shell(""), &Request{Source: "env", Env: map[string]string{"GREETING": "hi there"}}, 0)

	if res.Status != "ok" || strings.Contains(res.Stdout, "s3cret") {
		t.Fatalf("the secret reached the program, or it didn't run: %+v", res)
	}
	if !strings.Contains(res.Stdout, "GREETING=hi there\n") || !strings.Contains(res.Stdout, "HOME=/tmp\n") {
		t.Fatalf("the program's environment is missing variables: %s", res.Stdout)
	}
}

func TestLeavesNothingBehind(t *testing.T) {
	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "run-*"))

	mustRun(t, shell(""), &Request{Source: "echo x > made; mkdir folder; echo y > folder/made"}, 0)

	if after, _ := filepath.Glob(filepath.Join(os.TempDir(), "run-*")); len(after) != len(before) {
		t.Fatalf("left %v", after)
	}
}

func TestStopsWhenTheCallerGoesAway(t *testing.T) {
	needLinux(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()

	_, err := execute(ctx, plan(shell(""), &Request{Source: "sleep 30", Limits: runner.Limits{WallSeconds: 20}}), 0)

	if err == nil || time.Since(started) > 2*time.Second {
		t.Fatalf("got %v after %s", err, time.Since(started))
	}
}

// What a caller reads: every field, every time
func TestEveryFieldIsAlwaysThere(t *testing.T) {
	want := []string{"status", "stdout", "stderr", "exitCode", "wallSeconds", "compileOutput"}
	for _, result := range []*Result{
		mustRun(t, shell(""), &Request{Source: "true"}, 0),
		mustRun(t, shell("exit 1"), &Request{Source: "true"}, 0),
	} {
		var out bytes.Buffer
		writeValue(&out, result)
		var fields map[string]json.RawMessage
		json.Unmarshal(out.Bytes(), &fields)
		for _, name := range want {
			if _, ok := fields[name]; !ok {
				t.Errorf("no %s in %s", name, out.String())
			}
		}
		if len(fields) != len(want) {
			t.Errorf("want only %v: %s", want, out.String())
		}
	}
}

func TestOnceRunsTheImagesLanguage(t *testing.T) {
	needLinux(t)
	t.Setenv("RUNNER_LANGUAGE", "javascript")
	// JavaScript's settings, replaced to run a shell script
	body := `{"language": "javascript", "source": "echo '<once>'", "sourceFile": "main.sh", "runCommand": "sh main.sh"}`
	var out bytes.Buffer

	if code := once(strings.NewReader(body), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), `"stdout":"<once>\n"`) {
		t.Fatalf("got %s", out.String())
	}

	for body, want := range map[string]string{
		`{"language": "javascript"}`:            "source is required",
		`{"language": "python", "source": "x"}`: "This container doesn't run python",
	} {
		out.Reset()
		if code := once(strings.NewReader(body), &out); code == 0 || !strings.Contains(out.String(), want) {
			t.Fatalf("a bad request should fail: %d %s", code, out.String())
		}
	}
}

func TestAuthorized(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/v1/run", nil)
	if !authorized(r, "") {
		t.Fatal("an empty secret allows everything")
	}
	if authorized(r, "s") {
		t.Fatal("a missing token must be refused")
	}
	r.Header.Set("Authorization", "Bearer s")
	if !authorized(r, "s") {
		t.Fatal("the right token must be allowed")
	}
}

func TestDockerArgsLockTheContainerDown(t *testing.T) {
	args := strings.Join(dockerArgs("name", "image:tag", "runsc", 256000), " ")
	for _, want := range []string{"--network none", "--read-only", "--user 65534:65534", "--cap-drop ALL", "--memory 256000k", "--pids-limit 256", "--runtime runsc", "--pull never"} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	if !strings.HasSuffix(args, "image:tag once") {
		t.Errorf("should run the image's agent once: %s", args)
	}
	if strings.Contains(strings.Join(dockerArgs("n", "i", "", 0), " "), "--runtime") {
		t.Error("no runtime flag unless asked")
	}
}

func request(handler http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

// An answer's status and its error's code
func errorCode(w *httptest.ResponseRecorder) string {
	var answer failure
	if json.Unmarshal(w.Body.Bytes(), &answer) != nil || answer.Error == nil {
		return ""
	}
	return answer.Error.Code
}

func TestDispatchAnswersRequests(t *testing.T) {
	zero := 0
	var ran *job
	fail := false
	handler := dispatchHandler(map[string]string{"python": "an-image"}, "s", 1, func(_ context.Context, j *job, body []byte) (*Result, error) {
		ran = j
		if fail {
			return nil, errors.New("no such image")
		}
		return &Result{Status: "ok", Stdout: "hi\n", ExitCode: &zero}, nil
	})
	const program = `{"language": "python", "source": "print('hi')"}`

	cases := []struct {
		name, method, path, token, body string
		status                          int
		code                            string
	}{
		{"a program", "POST", "/v1/run", "s", program, 200, ""},
		{"no key", "POST", "/v1/run", "", program, 401, "unauthorized"},
		{"the wrong key", "POST", "/v1/run", "t", program, 401, "unauthorized"},
		{"a bad request", "POST", "/v1/run", "s", `{"language": "python"}`, 400, "invalid_request"},
		{"a language with no image", "POST", "/v1/run", "s", `{"language": "go", "source": "x"}`, 400, "unknown_language"},
		{"too big", "POST", "/v1/run", "s", strings.Repeat("x", maxRequestBytes+1), 413, "request_too_large"},
		{"another path", "POST", "/run/python", "s", program, 404, "not_found"},
		{"another method", "GET", "/v1/run", "s", "", 404, "not_found"},
		{"health", "GET", "/health", "", "", 200, ""},
		{"languages", "GET", "/v1/languages", "", "", 200, ""},
	}
	for _, c := range cases {
		w := request(handler, c.method, c.path, c.token, c.body)
		if w.Code != c.status || errorCode(w) != c.code {
			t.Errorf("%s: got %d %s, want %d %s", c.name, w.Code, w.Body.String(), c.status, c.code)
		}
	}
	if ran == nil || ran.language.ID != "python" || ran.source != "print('hi')" {
		t.Errorf("ran %+v", ran)
	}

	fail = true
	if w := request(handler, "POST", "/v1/run", "s", program); w.Code != 502 || errorCode(w) != "runner_error" {
		t.Errorf("a runner that fails: got %d %s", w.Code, w.Body.String())
	}
}

func TestServeRunsOnceThenRefuses(t *testing.T) {
	needLinux(t)
	python := *runner.Lookup("python")
	python.SourceFile, python.Run = "main.sh", "sh main.sh"
	handler := serveHandler(&python, "s", 1)
	post := func(token, body string) *httptest.ResponseRecorder {
		return request(handler, http.MethodPost, "/v1/run", token, body)
	}

	if w := post("wrong", `{"language": "python", "source": "echo served"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d without the secret", w.Code)
	}
	if w := post("s", `{"language": "python", "source": ""}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a bad request got %d", w.Code)
	}
	first := post("s", `{"language": "python", "source": "echo served"}`)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"stdout":"served\n"`) {
		t.Fatalf("first run: %d %s", first.Code, first.Body.String())
	}
	if w := post("s", `{"language": "python", "source": "echo again"}`); w.Code != http.StatusBadGateway || errorCode(w) != "runner_error" {
		t.Fatalf("a second run got %d", w.Code)
	}
	if w := request(handler, http.MethodGet, "/ping", "", ""); w.Code != http.StatusOK {
		t.Fatal("health checks must pass")
	}
}

func TestTheLanguageTable(t *testing.T) {
	if len(runner.All()) < 10 || runner.Release() < 1 {
		t.Fatalf("%d languages, release %d", len(runner.All()), runner.Release())
	}
	most := runner.MaxLimits()
	for _, l := range runner.All() {
		if l.Name == "" || l.Version == "" || l.Image == "" || l.Run == "" || l.Hello == "" || !fileName.MatchString(l.SourceFile) {
			t.Errorf("%s is missing a setting: %+v", l.ID, l)
		}
		for name, limit := range map[string][2]int{
			"cpuSeconds":  {l.Limits.CPUSeconds, most.CPUSeconds},
			"wallSeconds": {l.Limits.WallSeconds, most.WallSeconds},
			"memoryKb":    {l.Limits.MemoryKb, most.MemoryKb},
			"outputKb":    {l.Limits.OutputKb, most.OutputKb},
		} {
			if limit[0] < 1 || limit[0] > limit[1] {
				t.Errorf("%s's %s is %d, not from 1 to %d", l.ID, name, limit[0], limit[1])
			}
		}
	}

	list, _ := json.Marshal(languageList(runner.All()))
	if strings.Contains(string(list), `"image"`) || !strings.Contains(string(list), `"id":"python"`) {
		t.Fatalf("GET /v1/languages should list languages without their images: %s", list)
	}
	if !strings.Contains(string(list), `"compileCommand":null`) || !strings.Contains(string(list), `"outputKb":1024`) {
		t.Fatalf("GET /v1/languages should give every field: %s", list)
	}
}
