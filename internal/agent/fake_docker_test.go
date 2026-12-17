package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for the docker command when this variable names a
// state directory.
const fakeDockerEnv = "JARPILOT_FAKE_DOCKER"

// testPrograms are other programs the test binary stands in for when it is run
// through a link of that name.
var testPrograms = map[string]func(args []string) int{}

func TestMain(m *testing.M) {
	if run := testPrograms[filepath.Base(os.Args[0])]; run != nil {
		os.Exit(run(os.Args[1:]))
	}
	if dir := os.Getenv(fakeDockerEnv); dir != "" {
		os.Exit(fakeDocker(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakeImage struct {
	Tags    []string
	Arch    string
	Volumes []string
	Ports   []string
	Exit    int    // exit code right after the start, -1 keeps running
	Log     string // output at the start
	Health  string
}

type fakeContainer struct {
	ID, Name, Image, ImageRef string
	Labels                    map[string]string
	Args                      []string
	Env                       []string
	Mounts                    []map[string]string
	Running, OOM              bool
	Exit                      int
	StartedAt                 time.Time
	Log                       string
	Starts                    int
}

type fakeDockerState struct {
	Down       bool
	StopFails  bool
	StartFails string
	Images     map[string]*fakeImage
	Containers map[string]*fakeContainer
	Volumes    map[string]bool
	Calls      [][]string
	Login      string
	Next       int
}

func fakeID(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func withFakeDocker(dir string, change func(*fakeDockerState)) {
	lock := filepath.Join(dir, "lock")
	for i := 0; os.Mkdir(lock, 0o700) != nil; i++ {
		if i > 2000 {
			panic("fake docker is locked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer os.Remove(lock)
	state := &fakeDockerState{}
	if data, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if err := json.Unmarshal(data, state); err != nil {
			panic(err)
		}
	}
	if state.Images == nil {
		state.Images, state.Containers, state.Volumes = map[string]*fakeImage{}, map[string]*fakeContainer{}, map[string]bool{}
	}
	change(state)
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
		panic(err)
	}
}

func (s *fakeDockerState) container(name string) *fakeContainer {
	for _, c := range s.Containers {
		if c.Name == name || strings.HasPrefix(c.ID, name) {
			return c
		}
	}
	return nil
}

func (s *fakeDockerState) image(ref string) string {
	for id, image := range s.Images {
		if "sha256:"+id == ref || id == ref {
			return id
		}
		for _, tag := range image.Tags {
			if tag == ref {
				return id
			}
		}
	}
	return ""
}

func fakeDocker(dir string, args []string) (code int) {
	fail := func(format string, values ...any) int {
		fmt.Fprintf(os.Stderr, format+"\n", values...)
		return 1
	}
	if len(args) > 0 && args[0] == "--config" {
		args = args[2:]
	}
	if len(args) == 0 {
		return fail("no command")
	}
	var input string
	if args[0] == "login" {
		data, _ := io.ReadAll(os.Stdin)
		input = string(data)
	}
	withFakeDocker(dir, func(state *fakeDockerState) {
		state.Calls = append(state.Calls, args)
		if state.Down && args[0] != "--version" {
			code = fail("Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?")
			return
		}
		arg := func(i int) string {
			if i < len(args) {
				return args[i]
			}
			return ""
		}
		last := args[len(args)-1]
		switch args[0] + " " + arg(1) {
		case "network ls":
			fmt.Println("bridge\nhost\nnone\nappnet")
			return
		case "image inspect":
			id := state.image(arg(2))
			if id == "" {
				code = fail("Error response from daemon: No such image: %s", arg(2))
				return
			}
			image := state.Images[id]
			set := func(list []string) map[string]struct{} {
				out := map[string]struct{}{}
				for _, item := range list {
					out[item] = struct{}{}
				}
				return out
			}
			out, _ := json.Marshal([]map[string]any{{"Id": "sha256:" + id, "RepoTags": image.Tags, "Os": "linux", "Architecture": image.Arch, "Size": 1000,
				"Config": map[string]any{"ExposedPorts": set(image.Ports), "Volumes": set(image.Volumes)}}})
			fmt.Println(string(out))
			return
		case "image rm":
			id := state.image(arg(2))
			for _, c := range state.Containers {
				if c.Image == id {
					code = fail("Error response from daemon: conflict: unable to remove repository reference %q - container %s is using its referenced image", arg(2), c.ID[:12])
					return
				}
			}
			delete(state.Images, id)
			return
		case "volume inspect":
			if !state.Volumes[arg(2)] {
				code = fail("Error response from daemon: get %s: no such volume", arg(2))
			}
			return
		case "volume rm":
			delete(state.Volumes, arg(2))
			return
		case "container inspect":
			c := state.container(arg(2))
			if c == nil {
				code = fail("Error response from daemon: No such container: %s", arg(2))
				return
			}
			status := "created"
			if c.Running {
				status = "running"
			} else if c.Starts > 0 {
				status = "exited"
			}
			info := map[string]any{"Status": status, "Running": c.Running, "OOMKilled": c.OOM, "Pid": 0, "ExitCode": c.Exit, "StartedAt": c.StartedAt}
			if health := state.Images[c.Image].Health; health != "" {
				info["Health"] = map[string]string{"Status": health}
			}
			out, _ := json.Marshal([]map[string]any{{"Id": c.ID, "Name": "/" + c.Name, "Image": "sha256:" + c.Image, "State": info,
				"Config": map[string]any{"Image": c.ImageRef, "Labels": c.Labels}, "Mounts": c.Mounts}})
			fmt.Println(string(out))
			return
		}
		switch args[0] {
		case "--version":
			fmt.Println("Docker version 24.0.7, build fake")
		case "info":
			fmt.Println(`{"ServerVersion":"24.0.7","OSType":"linux","Architecture":"x86_64","LoggingDriver":"json-file"}`)
		case "images":
			for id, image := range state.Images {
				repo, tag := "<none>", "<none>"
				if len(image.Tags) > 0 {
					repo, tag, _ = strings.Cut(image.Tags[0], ":")
				}
				fmt.Printf("%s\t%s\tsha256:%s\t10MB\n", repo, tag, id)
			}
		case "ps":
			all := arg(1) == "-a"
			filter := ""
			for i, a := range args {
				if a == "--filter" {
					filter = strings.TrimPrefix(args[i+1], "label=")
				}
			}
			for _, c := range state.Containers {
				key, value, _ := strings.Cut(filter, "=")
				if (all || c.Running) && (filter == "" || c.Labels[key] == value) {
					fmt.Println(c.Name)
				}
			}
		case "load":
			data, err := os.ReadFile(arg(2))
			if err != nil || !strings.HasPrefix(string(data), "IMAGES ") {
				code = fail("open /var/lib/docker/tmp/docker-import-1/bin/json: no such file or directory")
				return
			}
			for _, name := range strings.Fields(strings.TrimPrefix(string(data), "IMAGES ")) {
				if strings.HasPrefix(name, "@") {
					state.Images[fakeID(name)] = &fakeImage{Arch: "amd64", Exit: -1}
					fmt.Printf("Loaded image ID: sha256:%s\n", fakeID(name))
					continue
				}
				if state.image(name) == "" {
					state.Images[fakeID(name)] = &fakeImage{Tags: []string{name}, Arch: "amd64", Exit: -1}
				}
				fmt.Printf("Loaded image: %s\n", name)
			}
		case "tag":
			image := state.Images[state.image(arg(1))]
			image.Tags = append(image.Tags, arg(2))
		case "login":
			state.Login = input + " @ " + last
		case "pull":
			if strings.Contains(last, "missing") {
				code = fail("Error response from daemon: manifest for %s not found: manifest unknown", last)
				return
			}
			state.Images[fakeID(last)] = &fakeImage{Tags: []string{last}, Arch: "amd64", Exit: -1}
		case "create":
			code = fakeDockerCreate(state, args, fail)
		case "start":
			c := state.container(last)
			if c == nil {
				code = fail("Error response from daemon: No such container: %s", last)
				return
			}
			if state.StartFails != "" {
				code = fail("%s", state.StartFails)
				return
			}
			image := state.Images[c.Image]
			c.Starts++
			c.StartedAt = time.Now()
			c.Log += image.Log
			c.Running, c.Exit, c.OOM = image.Exit < 0, 0, false
			if image.Exit >= 0 {
				c.Exit = image.Exit
			}
			fmt.Println(c.Name)
		case "stop":
			if state.StopFails {
				code = fail("Error response from daemon: cannot stop container: tried to kill container, but did not receive an exit event")
				return
			}
			if c := state.container(last); c != nil {
				c.Running, c.Exit = false, 143
			} else {
				code = fail("Error response from daemon: No such container: %s", last)
			}
		case "rename":
			c := state.container(arg(1))
			if c == nil || state.container(arg(2)) != nil {
				code = fail("Error response from daemon: cannot rename")
				return
			}
			c.Name = arg(2)
		case "rm":
			c := state.container(last)
			if c == nil {
				code = fail("Error response from daemon: No such container: %s", last)
				return
			}
			delete(state.Containers, c.ID)
		case "logs":
			c := state.container(last)
			if c == nil {
				code = fail("Error response from daemon: No such container: %s", last)
				return
			}
			fmt.Print(c.Log)
		default:
			code = fail("docker: '%s' is not a docker command.", args[0])
		}
	})
	return code
}

func fakeDockerCreate(state *fakeDockerState, args []string, fail func(string, ...any) int) int {
	c := &fakeContainer{Labels: map[string]string{}, Args: args}
	i := 1
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		name, value, joined := strings.Cut(args[i], "=")
		if !joined {
			switch name {
			case "--init", "--privileged":
				continue
			}
			i++
			value = args[i]
		}
		switch name {
		case "--name":
			c.Name = value
		case "--label":
			key, label, _ := strings.Cut(value, "=")
			c.Labels[key] = label
		case "--env-file":
			data, err := os.ReadFile(value)
			if err != nil {
				return fail("open %s: no such file", value)
			}
			c.Env = append(c.Env, strings.Split(strings.TrimSpace(string(data)), "\n")...)
		case "-e":
			c.Env = append(c.Env, value)
		case "-v":
			parts := strings.SplitN(value, ":", 3)
			mount := map[string]string{"Type": "bind", "Source": parts[0], "Destination": parts[1]}
			if !strings.HasPrefix(parts[0], "/") {
				mount = map[string]string{"Type": "volume", "Name": parts[0], "Destination": parts[1]}
				state.Volumes[parts[0]] = true
			}
			c.Mounts = append(c.Mounts, mount)
		case "--cpus":
			if value == "99" {
				return fail("Error response from daemon: range of CPUs is from 0.01 to 8.00, as there are only 8 CPUs available")
			}
		}
	}
	if i >= len(args) {
		return fail("docker create requires at least 1 argument")
	}
	if state.container(c.Name) != nil {
		return fail("Error response from daemon: Conflict. The container name %q is already in use", "/"+c.Name)
	}
	c.ImageRef = args[i]
	if c.Image = state.image(c.ImageRef); c.Image == "" {
		return fail("Unable to find image '%s' locally", c.ImageRef)
	}
	for _, volume := range state.Images[c.Image].Volumes {
		covered := false
		for _, mount := range c.Mounts {
			covered = covered || mount["Destination"] == volume
		}
		if !covered {
			state.Next++
			c.Mounts = append(c.Mounts, map[string]string{"Type": "volume", "Name": fakeID("volume" + strconv.Itoa(state.Next)), "Destination": volume})
		}
	}
	state.Next++
	c.ID = fakeID("container" + strconv.Itoa(state.Next))
	state.Containers[c.ID] = c
	fmt.Println(c.ID)
	return 0
}

// useFakeDocker installs the stand-in and speeds up the supervision.
func useFakeDocker(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(fakeDockerEnv, dir)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	oldLook, oldExtra := containerLookPath, containerExtraPaths
	oldTick, oldFast, oldSlow, oldHealth, oldDaemon := containerTick, containerInspectFast, containerInspectSlow, containerInspectHealth, containerDaemonWait
	oldStable, oldVerify := containerStartStable, containerVerifyTime
	containerLookPath = func(name string) (string, error) {
		if name == "docker" {
			return self, nil
		}
		return "", os.ErrNotExist
	}
	containerExtraPaths = nil
	containerTick, containerInspectFast, containerInspectSlow, containerInspectHealth, containerDaemonWait = 20*time.Millisecond, 40*time.Millisecond, 40*time.Millisecond, 40*time.Millisecond, 300*time.Millisecond
	containerStartStable, containerVerifyTime = 200*time.Millisecond, 400*time.Millisecond
	t.Cleanup(func() {
		containerLookPath, containerExtraPaths = oldLook, oldExtra
		containerTick, containerInspectFast, containerInspectSlow, containerInspectHealth, containerDaemonWait = oldTick, oldFast, oldSlow, oldHealth, oldDaemon
		containerStartStable, containerVerifyTime = oldStable, oldVerify
	})
	withFakeDocker(dir, func(state *fakeDockerState) {
		state.Images[fakeID("web1")] = &fakeImage{Tags: []string{"web:1"}, Arch: "amd64", Ports: []string{"80/tcp"}, Exit: -1, Log: "web 1 ready\n"}
		state.Images[fakeID("web2")] = &fakeImage{Tags: []string{"web:2"}, Arch: "amd64", Exit: -1, Log: "web 2 ready\n"}
		state.Images[fakeID("bad")] = &fakeImage{Tags: []string{"bad:1"}, Arch: "amd64", Exit: 3, Log: "config missing\n"}
		state.Images[fakeID("arm")] = &fakeImage{Tags: []string{"arm:1"}, Arch: "s390x", Exit: -1}
		state.Images[fakeID("db")] = &fakeImage{Tags: []string{"db:1"}, Arch: "amd64", Volumes: []string{"/var/lib/db"}, Exit: -1}
	})
	return dir
}
