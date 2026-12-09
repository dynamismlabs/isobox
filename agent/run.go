package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"runner"
)

// Request is one program to run, in the language of the image the agent is in
// (or, for the dispatcher, of the URL). Source is required; everything else
// has a default from languages.json.
type Request struct {
	Source string        `json:"source"`
	Stdin  string        `json:"stdin,omitempty"`
	Limits runner.Limits `json:"limits"`
	// Optional: replace the language's own settings, for a caller whose
	// programs need other flags or a different file name. A program can run
	// any command in its sandbox anyway, so these grant nothing new.
	SourceFile string            `json:"sourceFile,omitempty"`
	Compile    string            `json:"compile,omitempty"`
	Run        string            `json:"run,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
}

// Response is what happened. Compile is there when the language compiles,
// and Run when the program got to run. Error is set instead when the runner
// itself failed, not the program.
type Response struct {
	Compile *Compiled `json:"compile,omitempty"`
	Run     *Ran      `json:"run,omitempty"`
	Error   string    `json:"error,omitempty"`
}

// Compiled is the compile step. ExitCode is the compiler's, or 124 when it ran
// past the compile time limit.
type Compiled struct {
	ExitCode int    `json:"exitCode"`
	Output   string `json:"output"`
}

// Ran is the program's run. ExitCode is the program's own, 124 when it ran
// past the wall-clock limit, or 128 plus the signal that ended it: 137
// (SIGKILL), 139 (SIGSEGV), 152 (SIGXCPU, the CPU limit) or 153 (SIGXFSZ, the
// output limit).
type Ran struct {
	ExitCode    int     `json:"exitCode"`
	Stdout      string  `json:"stdout"`
	Stderr      string  `json:"stderr"`
	WallSeconds float64 `json:"wallSeconds"`
}

const (
	maxRequestBytes = 8 << 20
	compileSeconds  = 30
	maxCPUSeconds   = 30
	maxWallSeconds  = 60
	maxMemoryKb     = 2048000
	defaultOutputKb = 1024
	maxOutputKb     = 8192
	nobody          = 65534
	scriptName      = ".run.sh"
)

// A source file name: no folders, and not one of the script's own (.stdin...)
var fileName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)

// job is a request with the language's defaults filled in and its limits
// checked
type job struct {
	language   *runner.Language
	source     string
	stdin      string
	sourceFile string
	compile    string
	run        string
	env        map[string]string
	limits     runner.Limits
}

func orDefault(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func plan(language *runner.Language, req *Request) (*job, error) {
	if language == nil {
		return nil, errors.New("unknown language")
	}
	if req.Source == "" {
		return nil, errors.New("source is required")
	}

	j := &job{
		language:   language,
		source:     req.Source,
		stdin:      req.Stdin,
		sourceFile: language.SourceFile,
		compile:    language.Compile,
		run:        language.Run,
		env:        map[string]string{},
	}
	if req.SourceFile != "" {
		j.sourceFile = req.SourceFile
	}
	if req.Compile != "" {
		j.compile = req.Compile
	}
	if req.Run != "" {
		j.run = req.Run
	}
	if !fileName.MatchString(j.sourceFile) {
		return nil, fmt.Errorf("bad sourceFile %q", j.sourceFile)
	}
	for key, value := range language.Env {
		j.env[key] = value
	}
	for key, value := range req.Env {
		// The script's own settings (RUN_*) and the agent's (RUNNER_*) can't be
		// replaced, or a request could lift its limits
		if key == "" || strings.ContainsAny(key, "=\x00") || strings.HasPrefix(key, "RUN_") || strings.HasPrefix(key, "RUNNER_") {
			return nil, fmt.Errorf("bad environment variable %q", key)
		}
		j.env[key] = value
	}

	limits := language.Limits
	j.limits = runner.Limits{
		CPUSeconds:  orDefault(req.Limits.CPUSeconds, limits.CPUSeconds),
		WallSeconds: orDefault(req.Limits.WallSeconds, limits.WallSeconds),
		MemoryKb:    orDefault(req.Limits.MemoryKb, limits.MemoryKb),
		OutputKb:    orDefault(req.Limits.OutputKb, orDefault(limits.OutputKb, defaultOutputKb)),
	}
	switch {
	case j.limits.CPUSeconds > maxCPUSeconds:
		return nil, fmt.Errorf("cpuSeconds can be at most %d", maxCPUSeconds)
	case j.limits.WallSeconds > maxWallSeconds:
		return nil, fmt.Errorf("wallSeconds can be at most %d", maxWallSeconds)
	case j.limits.MemoryKb > maxMemoryKb:
		return nil, fmt.Errorf("memoryKb can be at most %d", maxMemoryKb)
	case j.limits.OutputKb > maxOutputKb:
		return nil, fmt.Errorf("outputKb can be at most %d", maxOutputKb)
	}
	return j, nil
}

// The memory the run's container needs: the program's limit, or the
// compiler's when that's more
func (j *job) containerMemoryKb() int {
	if j.language.CompileMemoryKb > j.limits.MemoryKb {
		return j.language.CompileMemoryKb
	}
	return j.limits.MemoryKb
}

// How long the whole run may take: compiling, running, and a margin
func (j *job) timeout() time.Duration {
	return time.Duration(compileSeconds+j.limits.WallSeconds+15) * time.Second
}

// The script's environment: the image's own (PATH, JAVA_HOME...), less the
// agent's settings, then the job's variables, then the script's settings
func (j *job) scriptEnv(dir string, extra map[string]string) []string {
	vars := map[string]string{}
	for _, entry := range os.Environ() {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) == 2 && !strings.HasPrefix(parts[0], "RUNNER_") {
			vars[parts[0]] = parts[1]
		}
	}
	for key, value := range j.env {
		vars[key] = value
	}
	settings := map[string]string{
		"HOME":                "/tmp",
		"RUN_DIR":             dir,
		"RUN_COMPILE":         j.compile,
		"RUN_COMPILE_SECONDS": strconv.Itoa(compileSeconds),
		"RUN_PROGRAM":         j.run,
		"RUN_CPU_SECONDS":     strconv.Itoa(j.limits.CPUSeconds),
		"RUN_WALL_SECONDS":    strconv.Itoa(j.limits.WallSeconds),
		// ulimit -f counts 512-byte blocks in dash
		"RUN_FILE_BLOCKS": strconv.Itoa(j.limits.OutputKb * 2),
	}
	for key, value := range extra {
		settings[key] = value
	}
	for key, value := range settings {
		vars[key] = value
	}
	env := make([]string, 0, len(vars))
	for key, value := range vars {
		env = append(env, key+"="+value)
	}
	return env
}

func readFile(dir, name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(dir, name))
	return string(data), err == nil
}

func readNumber(dir, name string) (int, bool) {
	text, ok := readFile(dir, name)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(text))
	return n, err == nil
}

// The seconds between the two times the script wrote in .times
func wallSeconds(dir string) float64 {
	text, _ := readFile(dir, ".times")
	fields := strings.Fields(text)
	if len(fields) != 2 {
		return 0
	}
	started, err1 := strconv.ParseFloat(fields[0], 64)
	finished, err2 := strconv.ParseFloat(fields[1], 64)
	if err1 != nil || err2 != nil || finished < started {
		return 0
	}
	return float64(int((finished-started)*1000+0.5)) / 1000
}

// execute writes the program to a fresh folder, runs the script as nobody
// (when the agent is root) in its own process group, and reads what happened.
// Everything it made is removed afterwards.
func execute(ctx context.Context, j *job, extraEnv map[string]string) Response {
	dir, err := os.MkdirTemp("", "run-")
	if err != nil {
		return Response{Error: "can't make a working folder: " + err.Error()}
	}
	defer os.RemoveAll(dir)
	// The script runs as nobody and writes its results here
	if err := os.Chmod(dir, 0o777); err != nil {
		return Response{Error: err.Error()}
	}

	files := map[string]string{j.sourceFile: j.source, ".stdin": j.stdin, scriptName: runScript}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o666); err != nil {
			return Response{Error: "can't write " + name + ": " + err.Error()}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, j.timeout())
	defer cancel()

	cmd := exec.Command("/bin/sh", filepath.Join(dir, scriptName))
	cmd.Dir = dir
	cmd.Env = j.scriptEnv(dir, extraEnv)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if os.Getuid() == 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: nobody, Gid: nobody}
	}

	if err := cmd.Start(); err != nil {
		return Response{Error: "can't start the run script: " + err.Error()}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	select {
	case <-done:
	case <-ctx.Done():
		// The script's own timeouts should have ended it; end everything it started
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
	// Anything the program left running in the background
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)

	var response Response
	if j.compile != "" {
		output, _ := readFile(dir, ".compile_output")
		status, failed := readNumber(dir, ".compile_status")
		response.Compile = &Compiled{Output: output}
		if failed {
			response.Compile.ExitCode = status
			return response
		}
	}

	exitCode, ok := readNumber(dir, ".exit_status")
	if !ok {
		response.Error = "the program did not report how it finished"
		return response
	}
	stdout, _ := readFile(dir, ".stdout")
	stderr, _ := readFile(dir, ".stderr")
	response.Run = &Ran{
		ExitCode:    exitCode,
		Stdout:      stdout,
		Stderr:      stderr,
		WallSeconds: wallSeconds(dir),
	}
	return response
}
