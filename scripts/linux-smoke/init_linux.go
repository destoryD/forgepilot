//go:build linux && (amd64 || arm64)

// Command linux-smoke is PID 1 in the diskless guest of scripts/test-linux.sh.
// The controller and runner execute as UID/GID 10001. Only loopback is present.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	addr    = "127.0.0.1:18080"
	program = "/bin/forgepilot"
	userID  = 10001
	title   = "Verify Linux offline simulation"
)

func check(ok bool, format string, args ...any) {
	if !ok {
		panic(fmt.Sprintf(format, args...))
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func powerOff() {
	time.Sleep(150 * time.Millisecond)
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_POWER_OFF)
	_ = syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART) // QEMU -no-reboot
	os.Exit(1)
}

func main() {
	guard, _ := os.ReadFile("/.forgepilot-vm")
	if os.Getpid() != 1 || os.Geteuid() != 0 || string(guard) != "forgepilot-smoke-v1" {
		fmt.Fprintln(os.Stderr, "This fixture is only for the dedicated initramfs")
		os.Exit(2)
	}
	fmt.Printf("SMOKE boot linux/%s pid=1\n", runtime.GOARCH)
	watchdog := time.AfterFunc(120*time.Second, func() {
		fmt.Printf("FORGEPILOT_LINUX_SMOKE_FAIL arch=%s watchdog=120s\n", runtime.GOARCH)
		powerOff()
	})
	defer func() {
		if !watchdog.Stop() {
			select {}
		}
		if err := recover(); err != nil {
			fmt.Printf("FORGEPILOT_LINUX_SMOKE_FAIL arch=%s error=%v\n", runtime.GOARCH, err)
		} else {
			fmt.Printf("FORGEPILOT_LINUX_SMOKE_OK arch=%s\n", runtime.GOARCH)
		}
		powerOff()
	}()
	setup()
	run()
}

func setup() {
	for _, m := range []struct{ path, fs, options string }{
		{"/proc", "proc", ""}, {"/sys", "sysfs", ""}, {"/dev", "devtmpfs", "mode=0755"},
		{"/tmp", "tmpfs", "mode=1777,size=32m"}, {"/data", "tmpfs", "mode=0700,size=32m"},
	} {
		if err := syscall.Mount(m.fs, m.path, m.fs, syscall.MS_NOSUID, m.options); err != nil {
			panic(fmt.Sprintf("mount %s: %v", m.path, err))
		}
	}
	must(os.Chown("/data", userID, userID))
	nics, err := os.ReadDir("/sys/class/net")
	must(err)
	check(len(nics) == 1 && nics[0].Name() == "lo", "expected only lo, got %v", nics)
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_DGRAM|syscall.SOCK_CLOEXEC, 0)
	must(err)
	defer syscall.Close(fd)
	var req struct {
		Name  [16]byte
		Flags uint16
		Rest  [22]byte
	}
	copy(req.Name[:], "lo")
	ioctl := func(op uintptr) {
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), op, uintptr(unsafe.Pointer(&req)))
		if errno != 0 {
			panic(fmt.Sprintf("ioctl lo: %v", errno))
		}
	}
	ioctl(syscall.SIOCGIFFLAGS)
	req.Flags |= syscall.IFF_UP
	ioctl(syscall.SIOCSIFFLAGS)
	test, err := net.Listen("tcp4", "127.0.0.1:0")
	must(err)
	must(test.Close())
	fmt.Println("SMOKE proc sys devtmpfs tmpfs /data mounted, only loopback active")
}

func command(ctx context.Context, exe string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, exe, args...)
	c.Env = []string{"HOME=/data", "PATH=/bin", "TMPDIR=/tmp", "GOMAXPROCS=1", "FORGEPILOT_LOG_LEVEL=error"}
	c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: userID, Gid: userID, Groups: []uint32{userID}}}
	return c
}

var client = &http.Client{
	Timeout:       4 * time.Second,
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func request(path, body string, dest any) error {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
	if err != nil {
		return err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s %s: HTTP %d", method, path, resp.StatusCode)
	}
	if strings.HasPrefix(path, "/api/") && resp.Header.Get("X-API-Version") != "1" {
		return errors.New("missing API version")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(dest)
}

func ready() error {
	var reply struct{ Status string }
	if err := request("/readyz", "", &reply); err != nil {
		return err
	}
	if reply.Status != "ok" {
		return errors.New("not ready")
	}
	return nil
}

func start() *exec.Cmd {
	return startWithData("/data")
}

func startWithData(dir string) *exec.Cmd {
	c := command(context.Background(), program, "-listen", addr, "-data", dir)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	must(c.Start())
	until := time.Now().Add(20 * time.Second)
	for {
		if err := ready(); err == nil {
			break
		} else if time.Now().After(until) {
			panic(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", c.Process.Pid))
	must(err)
	for _, field := range []string{"Uid", "Gid"} {
		check(bytes.Contains(status, []byte(field+":\t10001\t10001\t10001\t10001")), "unexpected service %s", field)
	}
	fmt.Printf("SMOKE readyz=ok pid=%d uid=10001 gid=10001\n", c.Process.Pid)
	return c
}

func stop(c *exec.Cmd) {
	must(c.Process.Signal(syscall.SIGTERM))
	must(c.Wait())
}

func oneShot(path string, input []byte, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	c := command(ctx, path, args...)
	c.Stdin = bytes.NewReader(input)
	output, err := c.CombinedOutput()
	must(ctx.Err())
	return string(output), err
}

func pull() string {
	var p struct {
		Mode   string
		Total  int
		Counts map[string]int
		Pulls  []struct {
			ID, Status, Title, Source, Repo, Group string
			Number                                 int    `json:"pr_number"`
			URL                                    string `json:"pr_url"`
		}
	}
	must(request("/api/v1/pulls", "", &p))
	check(p.Mode == "demo" && p.Total == len(p.Pulls) && p.Total <= 1, "pulls mode=%s total=%d", p.Mode, p.Total)
	if p.Total == 0 {
		return ""
	}
	row := p.Pulls[0]
	check(len(row.ID) == 16 && row.Title == title && row.Source == "manual" && row.Repo == "demo/checkout" &&
		row.Status == "pr_open" && row.Group == "tracking" && p.Counts["tracking"] == 1 && row.Number == 0 && row.URL == "", "invalid demo pull %+v", row)
	return row.ID
}

func checkUsage(id string) {
	var v struct {
		View, Mode string
		Labels     []struct{ Name, Stage, Provider, Model string }
		Planning   json.RawMessage `json:"planning_calls"`
		Tasks      []struct {
			ID    string
			Calls []struct {
				Label  *int
				Status string
				Cost   *float64 `json:"cost_usd"`
			} `json:"agent_calls"`
		}
	}
	must(request("/api/v1/state?view=usage", "", &v))
	check(v.View == "usage" && v.Mode == "demo" && v.Planning == nil, "unexpected usage scope")
	check(len(v.Tasks) == 1 && v.Tasks[0].ID == id && len(v.Tasks[0].Calls) > 0, "missing demo receipts")
	for _, c := range v.Tasks[0].Calls {
		check(c.Label != nil && *c.Label >= 0 && *c.Label < len(v.Labels), "invalid call label")
		check(c.Status == "simulated" && c.Cost != nil && *c.Cost == 0, "unexpected demo charge")
	}
	fmt.Printf("SMOKE usage task=%s calls=%d labels=%d simulated=true cost=0\n", id, len(v.Tasks[0].Calls), len(v.Labels))
}

func checkState(id string) {
	stat, err := os.Stat("/data/demo.json")
	must(err)
	check(stat.Sys().(*syscall.Stat_t).Uid == userID, "state owner")
	raw, err := os.ReadFile("/data/demo.json")
	must(err)
	var db struct {
		Mode   string
		Schema int     `json:"schema_version"`
		Spent  float64 `json:"spent_usd"`
		Tasks  []struct {
			ID, Title, Status, Diff string
			Attempt                 int
			Cost                    float64 `json:"cost_usd"`
		}
	}
	must(json.Unmarshal(raw, &db))
	check(db.Schema == 10 && db.Mode == "demo" && len(db.Tasks) == 1 && db.Spent == 0, "demo state schema=%d tasks=%d", db.Schema, len(db.Tasks))
	job := db.Tasks[0]
	check(job.ID == id && job.Attempt == 1 && job.Cost == 0 && job.Title == title && job.Status == "pr_open" && job.Diff != "", "task or cost changed")
	if out, err := oneShot(program, raw, "-check-state", "demo"); err != nil {
		panic(fmt.Sprintf("check-state %v %s", err, out))
	}
	fmt.Printf("SMOKE demo.json schema=10 owner=10001 task=%s attempt=1 cost=0 check-state=ok\n", id)
}

// Validate live snapshots over stdin before the demo opens /data.
func checkTokenCoverage() {
	const row = `{"schema_version":10,"mode":"live","day":"2026-12-01","tasks":[],"token_archive":{"rows":[
		{"day":"2026-12-01","repo":"demo/checkout","kind":"task","calls":4,"missing":1,
		"estimated":1,"failed":0,"input":20,"output":5,"read":3,"write":0,"cost_usd":0.01`
	for _, tc := range []struct {
		name, extra string
		valid       bool
	}{
		{"legacy", "", true},
		{"mixed", `,"cache_coverage":{"known":2,"reported":1}`, true},
		// Only three of the four calls have usage.
		{"overcount", `,"cache_coverage":{"known":4,"reported":1}`, false},
	} {
		raw := []byte(row + tc.extra + `}]}}`)
		for _, flag := range []string{"-check-state", "-check-token-archive"} {
			out, err := oneShot(program, raw, flag, "live")
			if tc.valid {
				check(err == nil, "%s %s: %v %s", flag, tc.name, err, out)
				continue
			}
			var exit *exec.ExitError
			check(errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(out, "state_check_failed"),
				"%s %s: %v %s", flag, tc.name, err, out)
		}
	}
	entries, err := os.ReadDir("/data")
	must(err)
	check(len(entries) == 0, "archive checks wrote to /data")
	fmt.Println("SMOKE token_archive legacy=ok cache_coverage=ok overcount=rejected /data=empty")
}

func run() {
	checkTokenCoverage()
	out, err := oneShot("/bin/forgepilot-runner", nil, "-help")
	check(err == nil && strings.Contains(out, "Usage of forgepilot-runner:") && strings.Contains(out, "-socket"), "runner -help %v %s", err, out)
	fmt.Println("SMOKE runner -help=ok, Docker not requested")
	first := start()
	check(pull() == "", "expected empty demo")
	// A different port prevents a listen conflict from masquerading as flock.
	out, err = oneShot(program, nil, "-listen", "127.0.0.1:18081", "-data", "/data")
	var exit *exec.ExitError
	check(errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(out, "state_open_failed"), "second instance %v %s", err, out)
	must(ready())
	fmt.Println("SMOKE second instance blocked by state lock, first still ready")
	var reply struct{ Message string }
	must(request("/api/v1/tasks", `{"repo":"demo/checkout","title":"`+title+`","description":"Local Linux demo process and storage smoke test"}`, &reply))
	check(reply.Message != "", "task not acknowledged")
	until := time.Now().Add(35 * time.Second)
	var id string
	for id == "" {
		time.Sleep(400 * time.Millisecond)
		id = pull()
		check(time.Now().Before(until), "timeout waiting for simulated PR")
	}
	fmt.Printf("SMOKE POST /api/v1/tasks -> GET /api/v1/pulls id=%s status=pr_open simulated=true\n", id)
	checkUsage(id)
	stop(first)
	checkState(id)
	// Inject a known interruption before replacement into the isolated tmpfs.
	// Both names must still refer to the original state when startup refuses it.
	const path = "/data/demo.json"
	const marker = path + ".precommit"
	must(os.Link(path, marker))
	out, err = oneShot(program, nil, "-listen", "127.0.0.1:18081", "-data", "/data")
	check(errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(out, "state_precommit_found"), "interrupted save %v %s", err, out)
	current, err := os.Stat(path)
	must(err)
	previous, err := os.Stat(marker)
	must(err)
	check(os.SameFile(current, previous), "startup changed an interrupted save")
	checkState(id)
	must(os.Remove(marker))
	fmt.Println("SMOKE interrupted save blocked, both snapshots retained")
	second := start()
	check(pull() == id, "PR was not preserved across service restart")
	checkUsage(id)
	stop(second)
	checkState(id)
	fmt.Println("SMOKE restart preserved task and simulated PR")
	checkLegacyBackup()
}

// Run separately from the original install. A migration retry must keep
// the original backup even if the two source files have identical contents.
func checkLegacyBackup() {
	const dir = "/data/legacy"
	const path = dir + "/demo.json"
	const backup = path + ".v0.bak"
	raw := []byte("{\"mode\":\"demo\"}\n")
	must(os.Mkdir(dir, 0700))
	must(os.Chown(dir, userID, userID))
	must(os.WriteFile(path, raw, 0600))
	must(os.Chown(path, userID, userID))
	must(os.Symlink(path, backup))
	out, err := oneShot(program, nil, "-listen", "127.0.0.1:18081", "-data", dir)
	var exit *exec.ExitError
	check(errors.As(err, &exit) && exit.ExitCode() == 1 && strings.Contains(out, "state_open_failed"), "backup symlink %v %s", err, out)
	target, err := os.Readlink(backup)
	must(err)
	before, err := os.ReadFile(path)
	must(err)
	check(target == path && bytes.Equal(before, raw), "source or backup link changed")
	must(os.Remove(backup))
	var first os.FileInfo
	for round := 0; round < 2; round++ {
		if round == 1 {
			// Replay the same legacy input after a completed migration.
			must(os.WriteFile(path, raw, 0600))
		}
		stop(startWithData(dir))
		info, err := os.Lstat(backup)
		must(err)
		saved, err := os.ReadFile(backup)
		must(err)
		check(info.Mode().IsRegular() && info.Mode().Perm() == 0600 && bytes.Equal(saved, raw), "bad migration backup")
		check(first == nil || os.SameFile(first, info), "migration retry replaced the original backup")
		first = info
		current, err := os.ReadFile(path)
		must(err)
		var state struct {
			Schema int `json:"schema_version"`
		}
		must(json.Unmarshal(current, &state))
		check(state.Schema == 10, "legacy state not migrated")
	}
	fmt.Println("SMOKE legacy backup rejected symlink, preserved bytes and inode across migration retry")
}
