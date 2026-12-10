package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Result is what happened to a program (docs/api.md). Every field is always
// there.
type Result struct {
	Status string `json:"status"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	// The program's own exit code, or 128 plus the signal that ended it. Null
	// when it never ran.
	ExitCode    *int    `json:"exitCode"`
	WallSeconds float64 `json:"wallSeconds"`
	// What the compiler said, whether or not it worked
	CompileOutput string `json:"compileOutput"`
}

// A Result's Status
const (
	statusOK           = "ok"
	statusFailed       = "failed"
	statusCompileError = "compile_error"
	statusTimedOut     = "timed_out"
	statusOutOfMemory  = "out_of_memory"
	statusOutputLimit  = "output_limit"
)

const (
	compileSeconds = 30
	nobody         = 65534
	// How often to look at a program's memory and output. It's the only
	// memory limit on Cloudflare, which gives every container the same
	// memory, whatever the run asked for.
	watchEvery = 20 * time.Millisecond
)

// A root agent, as in a container it has to itself, runs programs as nobody.
// A container that starts as nobody already does.
func runsAsNobody() bool { return os.Getuid() == 0 }

// The environment a program starts with: the image's own (PATH,
// JAVA_HOME...), less the agent's settings
func imageEnv() []string {
	env := []string{}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "RUNNER_") && !strings.HasPrefix(entry, "HOME=") {
			env = append(env, entry)
		}
	}
	return append(env, "HOME=/tmp")
}

// step is one command of a run: the compiler, or the program
type step struct {
	command string
	// ulimit lines the shell runs first
	limits         []string
	stdin          *os.File
	stdout, stderr *os.File
	timeout        time.Duration
	// What to end it for going over, while it runs. 0 means unwatched.
	memoryKb, outputKb int
}

// ending is how a step's command ended
type ending struct {
	exitCode    int
	signal      syscall.Signal
	cpu         time.Duration
	wall        time.Duration
	timedOut    bool
	outOfMemory bool
}

// do runs a step's command in dir, as nobody when the agent is root, in a
// process group of its own, and ends everything in the group afterwards.
func (j *job) do(ctx context.Context, dir string, s step) (ending, error) {
	// The limits come first, with the caller's variables set only after them,
	// for the command: LD_PRELOAD, say, can't get in before the limits do.
	script := strings.Join(append(s.limits, `exec env "$@"`), "\n")
	args := []string{"-c", script, "sh"}
	for name, value := range j.env {
		args = append(args, name+"="+value)
	}
	cmd := exec.Command("/bin/sh", append(args, "/bin/sh", "-c", s.command)...)
	cmd.Dir = dir
	cmd.Env = imageEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = s.stdin, s.stdout, s.stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if runsAsNobody() {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: nobody, Gid: nobody}
	}

	oomKills := kernelOOMKills()
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return ending{}, err
	}

	pid := cmd.Process.Pid
	kill := func() { syscall.Kill(-pid, syscall.SIGKILL) }
	var timedOut, tooBig atomic.Bool
	done := make(chan struct{})

	timer := time.AfterFunc(s.timeout, func() {
		timedOut.Store(true)
		kill()
	})
	stop := context.AfterFunc(ctx, kill)
	go func() {
		ticker := time.NewTicker(watchEvery)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			if s.memoryKb > 0 && memoryKb(pid) > s.memoryKb {
				tooBig.Store(true)
				kill()
				return
			}
			if s.outputKb > 0 && (full(s.stdout, s.outputKb) || full(s.stderr, s.outputKb)) {
				kill()
				return
			}
		}
	}()

	waitErr := cmd.Wait()
	wall := time.Since(started)
	close(done)
	timer.Stop()
	stop()
	// Anything it left running in the background
	kill()

	if ctx.Err() != nil {
		return ending{}, ctx.Err()
	}

	state := cmd.ProcessState
	if state == nil {
		return ending{}, waitErr
	}
	e := ending{cpu: state.UserTime() + state.SystemTime(), wall: wall, outOfMemory: tooBig.Load()}
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		e.signal = status.Signal()
		e.exitCode = 128 + int(e.signal)
	} else {
		e.exitCode = state.ExitCode()
	}
	// The timer can go off as the command ends by itself; only a kill is a
	// time-out
	e.timedOut = timedOut.Load() && e.signal == syscall.SIGKILL && !e.outOfMemory
	// The kernel may have seen it go over the container's own limit first
	if e.signal == syscall.SIGKILL && !e.timedOut && oomKills >= 0 {
		e.outOfMemory = e.outOfMemory || kernelOOMKills() > oomKills
	}
	return e, nil
}

// The lines that limit both steps. Where memory runs out, the kernel is to
// end the program, not the agent. No core dumps. And at most this many
// processes: dash calls that limit -p, and other shells -u. It counts all of
// nobody's processes, so it's for a machine the program has to itself.
func sharedLimits(processes int) []string {
	lines := []string{
		"{ echo 1000 > /proc/self/oom_score_adj; } 2>/dev/null",
		"ulimit -c 0",
	}
	if processes > 0 {
		lines = append(lines, fmt.Sprintf("ulimit -p %d 2>/dev/null || ulimit -u %d", processes, processes))
	}
	return lines
}

// The lines that limit the program: CPU seconds, and the size of each file it
// writes, in 512-byte blocks (dash's unit). Going over either ends it with
// SIGXCPU or SIGXFSZ. The hard CPU limit, a second later, is for a program
// that ignores SIGXCPU.
func (j *job) programLimits() []string {
	return []string{
		// The soft limit first: it can't be above the hard one
		fmt.Sprintf("ulimit -S -t %d", j.limits.CPUSeconds),
		fmt.Sprintf("ulimit -H -t %d", j.limits.CPUSeconds+1),
		fmt.Sprintf("ulimit -f %d", j.limits.OutputKb*2),
	}
}

// What became of the program
func (j *job) status(e ending, outputFull bool) string {
	switch {
	case e.outOfMemory:
		return statusOutOfMemory
	// Python, Java and others ignore SIGXFSZ, so full output says more than
	// how the program ended
	case outputFull || e.signal == syscall.SIGXFSZ:
		return statusOutputLimit
	case e.timedOut,
		e.signal == syscall.SIGXCPU,
		e.signal == syscall.SIGKILL && e.cpu >= time.Duration(j.limits.CPUSeconds)*time.Second:
		return statusTimedOut
	// Nothing else here kills it, so where the kernel doesn't say, it was
	// the kernel, out of memory
	case e.signal == syscall.SIGKILL && kernelOOMKills() < 0:
		return statusOutOfMemory
	case e.exitCode == 0:
		return statusOK
	default:
		return statusFailed
	}
}

// folder is where a run keeps its files. The program's own folder is separate
// from what it reads and writes, which the agent holds open: whatever the
// program does with files, it can't change what the agent reads back.
type folder struct {
	root    string
	program string
}

func newFolder() (*folder, error) {
	root, err := os.MkdirTemp("", "run-")
	if err != nil {
		return nil, err
	}
	f := &folder{root: root, program: filepath.Join(root, "program")}
	// The program runs as nobody, and works in its folder
	for _, err := range []error{
		os.Chmod(root, 0o711),
		os.Mkdir(f.program, 0o777),
		os.Chmod(f.program, 0o777),
	} {
		if err != nil {
			f.remove()
			return nil, err
		}
	}
	return f, nil
}

func (f *folder) remove() { os.RemoveAll(f.root) }

// file makes a file for a step's input or output. Anyone can open it, as a
// program that opens /dev/stdin or /dev/stdout does.
func (f *folder) file(name, content string) (*os.File, error) {
	file, err := os.OpenFile(filepath.Join(f.root, name), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return nil, err
	}
	_, writeErr := file.WriteString(content)
	_, seekErr := file.Seek(0, io.SeekStart)
	if err := errors.Join(writeErr, seekErr, file.Chmod(0o666)); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// What a step wrote to a file, up to the limit. It's read by position,
// because the step's command shares the file's own.
func written(file *os.File, limitKb int) string {
	data, _ := io.ReadAll(io.NewSectionReader(file, 0, int64(limitKb)<<10))
	return string(data)
}

// Whether a step has written as much to a file as it may
func full(file *os.File, limitKb int) bool {
	info, err := file.Stat()
	return err == nil && info.Size() >= int64(limitKb)<<10
}

func seconds(d time.Duration) float64 {
	return float64(d.Round(time.Millisecond).Milliseconds()) / 1000
}

// execute compiles and runs a program in a fresh folder, and removes
// everything it made. It fails only when the runner does. `processes` caps the
// program's processes, where it has the machine to itself.
func execute(ctx context.Context, j *job, processes int) (*Result, error) {
	f, err := newFolder()
	if err != nil {
		return nil, fmt.Errorf("can't make a working folder: %w", err)
	}
	defer f.remove()

	if err := os.WriteFile(filepath.Join(f.program, j.sourceFile), []byte(j.source), 0o666); err != nil {
		return nil, fmt.Errorf("can't write the program: %w", err)
	}

	files := map[string]*os.File{}
	for name, content := range map[string]string{"stdin": j.stdin, "stdout": "", "stderr": "", "compiler": "", "empty": ""} {
		file, err := f.file(name, content)
		if err != nil {
			return nil, fmt.Errorf("can't write %s: %w", name, err)
		}
		defer file.Close()
		files[name] = file
	}

	result := &Result{}

	if j.compile != "" {
		e, err := j.do(ctx, f.program, step{
			command: j.compile,
			limits:  sharedLimits(processes),
			stdin:   files["empty"],
			stdout:  files["compiler"],
			stderr:  files["compiler"],
			timeout: compileSeconds * time.Second,
		})
		if err != nil {
			return nil, fmt.Errorf("can't compile the program: %w", err)
		}
		result.CompileOutput = written(files["compiler"], j.limits.OutputKb)
		if e.exitCode != 0 {
			result.Status = statusCompileError
			switch {
			case e.timedOut:
				result.CompileOutput += fmt.Sprintf("\nCompiling took longer than %d seconds.\n", compileSeconds)
			case e.outOfMemory || e.signal == syscall.SIGKILL:
				result.CompileOutput += "\nThe compiler ran out of memory.\n"
			}
			return result, nil
		}
	}

	e, err := j.do(ctx, f.program, step{
		// exec, so that the program is the process the agent started, and how
		// it ended is the agent's to see
		command:  "exec " + j.run,
		limits:   append(sharedLimits(processes), j.programLimits()...),
		stdin:    files["stdin"],
		stdout:   files["stdout"],
		stderr:   files["stderr"],
		timeout:  time.Duration(j.limits.WallSeconds) * time.Second,
		memoryKb: j.limits.MemoryKb,
		outputKb: j.limits.OutputKb,
	})
	if err != nil {
		return nil, fmt.Errorf("can't run the program: %w", err)
	}

	result.Stdout = written(files["stdout"], j.limits.OutputKb)
	result.Stderr = written(files["stderr"], j.limits.OutputKb)
	result.Status = j.status(e, full(files["stdout"], j.limits.OutputKb) || full(files["stderr"], j.limits.OutputKb))
	result.ExitCode = &e.exitCode
	result.WallSeconds = seconds(e.wall)
	return result, nil
}
