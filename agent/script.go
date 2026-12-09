package main

// runScript compiles and runs one program, as nobody, in the program's folder
// (RUN_DIR). The agent sets every RUN_ variable (run.go) and reads the files
// the script leaves: .compile_status (only when compiling failed),
// .compile_output, .exit_status, .stdout, .stderr and .times.
const runScript = `
cd "$RUN_DIR"
# Everything the run creates belongs to nobody. On a Linux host that includes
# folders a compiler makes (Kotlin's META-INF), whose files couldn't be
# deleted afterwards unless they're writable by all.
umask 000
# A process limit, where the program has the machine to itself (one container
# per run); Docker's --pids-limit does it elsewhere
if [ -n "$RUN_NPROC" ]; then
  ulimit -u "$RUN_NPROC"
fi
if [ -n "$RUN_COMPILE" ]; then
  timeout -k 1 "$RUN_COMPILE_SECONDS" sh -c "$RUN_COMPILE" > .compile_output 2>&1
  status=$?
  if [ "$status" -ne 0 ]; then
    echo "$status" > .compile_status
    exit 0
  fi
fi
# CPU seconds, and output in 512-byte blocks (dash's unit); going over either
# ends the program with SIGXCPU or SIGXFSZ. The hard CPU limit is a second
# above the soft one, or the kernel's SIGKILL arrives with the SIGXCPU and a
# time-out looks like running out of memory.
ulimit -H -t "$((RUN_CPU_SECONDS + 1))"
ulimit -S -t "$RUN_CPU_SECONDS"
ulimit -f "$RUN_FILE_BLOCKS"
started=$(date +%s.%N)
# A shell that waits on a program killed by a signal says so ("CPU time limit
# exceeded", "Killed") on its stderr. So the program's stderr is redirected
# only inside the shell that execs it, and that message stays out of it.
timeout -k 1 "$RUN_WALL_SECONDS" sh -c "exec $RUN_PROGRAM 2> .stderr" < .stdin > .stdout
echo $? > .exit_status
finished=$(date +%s.%N)
echo "$started $finished" > .times
`
