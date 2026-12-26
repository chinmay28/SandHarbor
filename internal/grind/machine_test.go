package grind

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseFacts(t *testing.T) {
	f := ParseFacts(strings.Join([]string{
		"os=Linux",
		"arch=x86_64",
		"home=/home/me",
		"df=/dev/vda1 41152736 9000000 30000000 24% /",
		"cpus=8",
		"mem=MemAvailable:    2048 kB",
		"cgmax=max",
		"cgcur=12345",
		"installed=/usr/local/bin/sand",
		"noise without an equals sign",
	}, "\n"))
	want := Facts{System: "Linux", Machine: "x86_64", Home: "/home/me", FreeDisk: 30000000 << 10,
		CPUs: 8, Memory: Memory{Available: 2048 << 10}, Installed: "/usr/local/bin/sand"}
	if f != want {
		t.Fatalf("got %+v\nwant %+v", f, want)
	}
}

// A machine that answers little — macOS, a busybox box — reads as unknowns,
// not as zeros that would be mistaken for an empty disk.
func TestParseFactsOfASparseMachine(t *testing.T) {
	f := ParseFacts("os=Darwin\narch=arm64\nhome=/Users/me\ndf=\ncpus=\nmem=\n")
	if f.FreeDisk != -1 || f.Memory.Known() || f.CPUs != 0 || f.Installed != "" {
		t.Fatalf("got %+v", f)
	}
}

// The script is run for real here, by this machine's sh, so a quoting slip
// in it fails a test rather than every machine.
func TestProbeScriptRunsUnderSh(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	out, err := exec.Command("sh", "-c", ProbeScript).Output()
	if err != nil {
		t.Fatalf("running the probe: %v", err)
	}
	f := ParseFacts(string(out))
	if f.System == "" || f.Machine == "" || f.Home == "" {
		t.Fatalf("the probe said %q", out)
	}
}

// A login is in a cgroup of its own — user.slice/user-N.slice/session-N.scope
// — and a MemoryMax is written there or on a slice above, never on the root.
// The probe has to find the same ceiling ReadMemory would on that machine.
func TestProbeScriptFindsTheCeilingOnTheLoginsOwnCgroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	cg, self := filepath.Join(dir, "cg"), filepath.Join(dir, "self-cgroup")
	slice := filepath.Join(cg, "user.slice")
	scope := filepath.Join(slice, "session-3.scope")
	os.MkdirAll(scope, 0o755)
	script := strings.ReplaceAll(ProbeScript, "/proc/self/cgroup", self)
	script = strings.ReplaceAll(script, "/sys/fs/cgroup", cg)
	probe := func() Memory {
		t.Helper()
		out, err := exec.Command("sh", "-c", script).Output()
		if err != nil {
			t.Fatalf("running the probe: %v", err)
		}
		return ParseFacts(string(out)).Memory
	}

	os.WriteFile(self, []byte("1:name=systemd:/x\n0::/user.slice/session-3.scope\n"), 0o644)
	os.WriteFile(filepath.Join(scope, "memory.max"), []byte("max\n"), 0o644)
	os.WriteFile(filepath.Join(scope, "memory.current"), []byte("1048576\n"), 0o644)
	if m := probe(); m.Limit != 0 || m.Used != 0 {
		t.Fatalf("got %+v, want no ceiling where none is set", m)
	}

	os.WriteFile(filepath.Join(scope, "memory.max"), []byte("4194304\n"), 0o644)
	if m := probe(); m.Limit != 4194304 || m.Used != 1048576 {
		t.Fatalf("got %+v, want the scope's ceiling and use", m)
	}

	// The slice allows more in all but has less of it left.
	os.WriteFile(filepath.Join(slice, "memory.max"), []byte("8388608\n"), 0o644)
	os.WriteFile(filepath.Join(slice, "memory.current"), []byte("7340032\n"), 0o644)
	if m := probe(); m.Limit != 8388608 || m.Used != 7340032 {
		t.Fatalf("got %+v, want the slice's ceiling, which has the least left", m)
	}

	// A container: its own cgroup is the root of what it can see.
	os.WriteFile(self, []byte("0::/\n"), 0o644)
	os.WriteFile(filepath.Join(cg, "memory.max"), []byte("2097152\n"), 0o644)
	os.WriteFile(filepath.Join(cg, "memory.current"), []byte("524288\n"), 0o644)
	if m := probe(); m.Limit != 2097152 || m.Used != 524288 {
		t.Fatalf("got %+v, want the root's ceiling", m)
	}

	// No /proc/self/cgroup at all: the root alone, as before.
	os.Remove(self)
	if m := probe(); m.Limit != 2097152 {
		t.Fatalf("got %+v, want the root's ceiling", m)
	}
}

func TestCommandQuotesThePath(t *testing.T) {
	for _, path := range []string{"/home/me/.cache/sand/grind/sand-v1-linux-amd64", "/home/it's me/sand"} {
		got, ok := CommandPath(Command(path))
		if !ok || got != path {
			t.Errorf("%q came back as %q, %v", path, got, ok)
		}
	}
	if _, ok := CommandPath(ProbeScript); ok {
		t.Error("the probe was read as a grind command")
	}
	out, err := exec.Command("sh", "-c", strings.Replace(Command("/x/it's here"), "exec ", "printf %s ", 1)).Output()
	if err == nil && string(out) != "/x/it's heregrind" {
		t.Errorf("sh read the quoted path as %q", out)
	}
}
