package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"runner"
)

// The run script is for Linux, as in every language image: GNU timeout and
// date, and Linux's ulimit. CI runs these tests on Linux; on a Mac, run them
// in Docker (README.md).
func needLinuxTools(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("timeout"); err != nil || runtime.GOOS != "linux" {
		t.Skip("the run script needs Linux")
	}
}

// A language whose programs are shell scripts, so the tests need no compiler
func shell(compile string) *runner.Language {
	return &runner.Language{
		ID:         "shell",
		SourceFile: "main.sh",
		Compile:    compile,
		Run:        "sh main.sh",
		Limits:     runner.Limits{CPUSeconds: 2, WallSeconds: 3, MemoryKb: 64000},
	}
}

func mustPlan(t *testing.T, language *runner.Language, req *Request) *job {
	t.Helper()
	j, err := plan(language, req)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestRunsAProgramWithItsInput(t *testing.T) {
	needLinuxTools(t)
	j := mustPlan(t, shell(""), &Request{Source: `read name; echo "hello, $name"; echo oops >&2`, Stdin: "world\n"})

	res := execute(context.Background(), j, nil)

	if res.Error != "" || res.Compile != nil || res.Run == nil {
		t.Fatalf("got %+v", res)
	}
	if res.Run.ExitCode != 0 || res.Run.Stdout != "hello, world\n" || res.Run.Stderr != "oops\n" {
		t.Fatalf("got %+v", res.Run)
	}
	if res.Run.WallSeconds <= 0 {
		t.Fatalf("no run time: %+v", res.Run)
	}
}

func TestCompilesThenRuns(t *testing.T) {
	needLinuxTools(t)
	language := shell("echo compiling; cp main.sh built.sh")
	language.Run = "sh built.sh"
	j := mustPlan(t, language, &Request{Source: "echo built"})

	res := execute(context.Background(), j, nil)

	if res.Compile == nil || res.Compile.ExitCode != 0 || res.Compile.Output != "compiling\n" {
		t.Fatalf("compile: %+v", res.Compile)
	}
	if res.Run == nil || res.Run.Stdout != "built\n" {
		t.Fatalf("run: %+v", res.Run)
	}
}

func TestStopsAtACompileError(t *testing.T) {
	needLinuxTools(t)
	j := mustPlan(t, shell("echo 'main.sh:1: bad' >&2; exit 3"), &Request{Source: "echo never"})

	res := execute(context.Background(), j, nil)

	if res.Compile == nil || res.Compile.ExitCode != 3 || res.Compile.Output != "main.sh:1: bad\n" || res.Run != nil {
		t.Fatalf("got %+v", res)
	}
}

func TestEnforcesTheLimits(t *testing.T) {
	needLinuxTools(t)
	cases := []struct {
		name, source string
		limits       runner.Limits
		want         []int
	}{
		{"CPU", "while :; do :; done", runner.Limits{CPUSeconds: 1, WallSeconds: 5}, []int{152, 137}},
		{"wall clock", "sleep 30", runner.Limits{WallSeconds: 1}, []int{124}},
		{"output", "yes | head -c 3000000", runner.Limits{OutputKb: 1}, []int{153}},
		{"exit code", "exit 7", runner.Limits{}, []int{7}},
	}
	for _, c := range cases {
		j := mustPlan(t, shell(""), &Request{Source: c.source, Limits: c.limits})
		started := time.Now()

		res := execute(context.Background(), j, nil)

		if res.Run == nil {
			t.Errorf("%s: got %+v", c.name, res)
			continue
		}
		ok := false
		for _, code := range c.want {
			ok = ok || res.Run.ExitCode == code
		}
		if !ok {
			t.Errorf("%s: exit %d, want one of %v", c.name, res.Run.ExitCode, c.want)
		}
		if time.Since(started) > 10*time.Second {
			t.Errorf("%s: took %s", c.name, time.Since(started))
		}
	}
}

func TestKeepsTheAgentsSecretsFromThePrograms(t *testing.T) {
	needLinuxTools(t)
	os.Setenv("RUNNER_AGENT_SECRET", "s3cret")
	defer os.Unsetenv("RUNNER_AGENT_SECRET")
	j := mustPlan(t, shell(""), &Request{Source: "env", Env: map[string]string{"GREETING": "hi"}})

	res := execute(context.Background(), j, nil)

	if res.Run == nil || strings.Contains(res.Run.Stdout, "s3cret") {
		t.Fatalf("the secret reached the program, or it didn't run: %+v", res)
	}
	if !strings.Contains(res.Run.Stdout, "GREETING=hi") || !strings.Contains(res.Run.Stdout, "HOME=/tmp") {
		t.Fatalf("the program's environment is missing variables: %s", res.Run.Stdout)
	}
}

func TestFillsInTheLanguagesDefaults(t *testing.T) {
	language := shell("make")
	language.Env = map[string]string{"A": "1"}
	language.CompileMemoryKb = 512000

	j := mustPlan(t, language, &Request{Source: "x", Env: map[string]string{"B": "2"}})

	if j.sourceFile != "main.sh" || j.compile != "make" || j.run != "sh main.sh" {
		t.Fatalf("got %+v", j)
	}
	if j.env["A"] != "1" || j.env["B"] != "2" {
		t.Fatalf("env %v", j.env)
	}
	if j.limits != (runner.Limits{CPUSeconds: 2, WallSeconds: 3, MemoryKb: 64000, OutputKb: defaultOutputKb}) {
		t.Fatalf("limits %+v", j.limits)
	}
	if j.containerMemoryKb() != 512000 {
		t.Fatalf("the compiler's memory should win: %d", j.containerMemoryKb())
	}
	if j.timeout() != time.Duration(compileSeconds+3+15)*time.Second {
		t.Fatalf("timeout %s", j.timeout())
	}

	j = mustPlan(t, language, &Request{Source: "x", SourceFile: "Prog.sh", Compile: "true", Run: "sh Prog.sh", Limits: runner.Limits{CPUSeconds: 9}})
	if j.sourceFile != "Prog.sh" || j.compile != "true" || j.run != "sh Prog.sh" || j.limits.CPUSeconds != 9 {
		t.Fatalf("the request's settings should win: %+v", j)
	}
}

func TestRejectsBadRequests(t *testing.T) {
	cases := map[string]*Request{
		"no source":            {},
		"a folder in the name": {Source: "x", SourceFile: "../x"},
		"the script's file":    {Source: "x", SourceFile: ".run.sh"},
		"a bad variable":       {Source: "x", Env: map[string]string{"A=B": "c"}},
		"the script's limits":  {Source: "x", Env: map[string]string{"RUN_CPU_SECONDS": "999"}},
		"the agent's settings": {Source: "x", Env: map[string]string{"RUNNER_AGENT_SECRET": ""}},
		"too much CPU":         {Source: "x", Limits: runner.Limits{CPUSeconds: maxCPUSeconds + 1}},
		"too long":             {Source: "x", Limits: runner.Limits{WallSeconds: maxWallSeconds + 1}},
		"too much output":      {Source: "x", Limits: runner.Limits{OutputKb: maxOutputKb + 1}},
	}
	for name, req := range cases {
		if _, err := plan(shell(""), req); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if _, err := plan(nil, &Request{Source: "x"}); err == nil {
		t.Error("an unknown language must be refused")
	}
}

func TestOnceRunsTheImagesLanguage(t *testing.T) {
	needLinuxTools(t)
	os.Setenv("RUNNER_LANGUAGE", "javascript")
	defer os.Unsetenv("RUNNER_LANGUAGE")
	// JavaScript's settings, replaced to run a shell script
	body, _ := json.Marshal(Request{Source: "echo once", SourceFile: "main.sh", Run: "sh main.sh"})
	var out bytes.Buffer

	if code := once(bytes.NewReader(body), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	var res Response
	json.Unmarshal(out.Bytes(), &res)
	if res.Run == nil || res.Run.Stdout != "once\n" {
		t.Fatalf("got %s", out.String())
	}

	out.Reset()
	if code := once(strings.NewReader(`{"source": ""}`), &out); code == 0 || !strings.Contains(out.String(), "source is required") {
		t.Fatalf("a bad request should fail: %d %s", code, out.String())
	}
}

func TestAuthorized(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/run", nil)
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

func TestServeRunsOnceThenRefuses(t *testing.T) {
	needLinuxTools(t)
	handler := serveHandler(shell(""), "s", 1)
	post := func(token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/run", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	if w := post("wrong", `{"source": "echo served"}`); w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d without the secret", w.Code)
	}
	if w := post("s", `{"source": ""}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a bad request got %d", w.Code)
	}
	first := post("s", `{"source": "echo served"}`)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"stdout":"served\n"`) {
		t.Fatalf("first run: %d %s", first.Code, first.Body.String())
	}
	if w := post("s", `{"source": "echo again"}`); w.Code != http.StatusConflict {
		t.Fatalf("a second run got %d", w.Code)
	}

	health := httptest.NewRecorder()
	handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/ping", nil))
	if health.Code != http.StatusOK {
		t.Fatal("health checks must pass")
	}
}

func TestTheLanguageTable(t *testing.T) {
	if len(runner.All()) < 10 || runner.Release() < 1 {
		t.Fatalf("%d languages, release %d", len(runner.All()), runner.Release())
	}
	for _, l := range runner.All() {
		if l.Name == "" || l.Version == "" || l.Image == "" || l.Run == "" || l.Hello == "" || !fileName.MatchString(l.SourceFile) {
			t.Errorf("%s is missing a setting: %+v", l.ID, l)
		}
		if l.Limits.CPUSeconds == 0 || l.Limits.WallSeconds == 0 || l.Limits.MemoryKb == 0 {
			t.Errorf("%s needs limits", l.ID)
		}
	}

	list, _ := json.Marshal(languageList(runner.All()))
	if strings.Contains(string(list), `"image"`) || !strings.Contains(string(list), `"id":"python"`) {
		t.Fatalf("GET /languages should list languages without their images: %s", list)
	}
}
