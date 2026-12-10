package main

import (
	"os"
	"strconv"
	"strings"
	"syscall"
)

// The memory a program's processes hold. A root agent runs programs as
// nobody, so everything nobody runs is the program's, even what has left its
// process group; another agent counts the group. 0 where there's no /proc.
func memoryKb(pid int) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	total := 0
	for _, entry := range entries {
		other, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		if !runsAsNobody() {
			if group, err := syscall.Getpgid(other); err != nil || group != pid {
				continue
			}
		}
		status := processStatus(other)
		if runsAsNobody() && firstField(status["Uid"]) != strconv.Itoa(nobody) {
			continue
		}
		total += residentKb(status)
	}
	return total
}

// What can't be reclaimed: not the files it has mapped, where the kernel says
// which is which (gVisor doesn't)
func residentKb(status map[string]string) int {
	if _, ok := status["RssAnon"]; ok {
		return leadingNumber(status["RssAnon"]) + leadingNumber(status["RssShmem"])
	}
	return leadingNumber(status["VmRSS"])
}

func processStatus(pid int) map[string]string {
	data, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	status := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if name, value, ok := strings.Cut(line, ":"); ok {
			status[name] = strings.TrimSpace(value)
		}
	}
	return status
}

func firstField(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func leadingNumber(text string) int {
	n, _ := strconv.Atoi(firstField(text))
	return n
}

// How many processes the kernel has killed for going over the container's own
// memory limit, or -1 where it doesn't say
func kernelOOMKills() int {
	data, err := os.ReadFile("/sys/fs/cgroup/memory.events")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(data), "\n") {
		if count, ok := strings.CutPrefix(line, "oom_kill "); ok {
			return leadingNumber(count)
		}
	}
	return -1
}
