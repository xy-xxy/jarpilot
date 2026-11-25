package spec

import (
	"reflect"
	"strings"
	"testing"
)

func TestParsePort(t *testing.T) {
	for value, want := range map[string]PortMapping{
		"8080:80":              {HostFrom: 8080, HostTo: 8080, ContainerFrom: 80, ContainerTo: 80, Protocol: "tcp"},
		"127.0.0.1:53:53/udp":  {HostIP: "127.0.0.1", HostFrom: 53, HostTo: 53, ContainerFrom: 53, ContainerTo: 53, Protocol: "udp"},
		"[::1]:8080:80":        {HostIP: "::1", HostFrom: 8080, HostTo: 8080, ContainerFrom: 80, ContainerTo: 80, Protocol: "tcp"},
		"9000-9010:9000-9010":  {HostFrom: 9000, HostTo: 9010, ContainerFrom: 9000, ContainerTo: 9010, Protocol: "tcp"},
		"1.2.3.4:1-2:3-4/sctp": {HostIP: "1.2.3.4", HostFrom: 1, HostTo: 2, ContainerFrom: 3, ContainerTo: 4, Protocol: "sctp"},
	} {
		if got, err := ParsePort(value); err != nil || got != want {
			t.Errorf("%s: %+v %v", value, got, err)
		}
	}
	for _, value := range []string{"", "80", "80:", ":80", "0:80", "80:70000", "a:b", "80:80/icmp", "1-5:1-4", "5-1:5-1", "999.1.1.1:80:80", "80:80 --privileged", "-p:80", "1-60000:1-60000"} {
		if _, err := ParsePort(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestParseMount(t *testing.T) {
	for value, want := range map[string]MountMapping{
		"/data/app:/data":         {Source: "/data/app", Target: "/data"},
		"./conf:/etc/app:ro":      {Source: "./conf", Target: "/etc/app", Mode: "ro"},
		"app-data:/var/lib/app:z": {Source: "app-data", Target: "/var/lib/app", Mode: "z", Volume: true},
		`D:\data\app:/data:ro`:    {Source: `D:\data\app`, Target: "/data", Mode: "ro"},
		"/data/a b:/data:ro,z":    {Source: "/data/a b", Target: "/data", Mode: "ro,z"},
	} {
		if got, err := ParseMount(value); err != nil || got != want {
			t.Errorf("%s: %+v %v", value, got, err)
		}
	}
	for _, value := range []string{"", "/data", "/data:", ":/data", "/data:data", "/data:/", "/data:/x:exec", "../up:/data", "./a/../../b:/x", "./:/x", "conf/app:/x", "a:/x", "/data:/x\n--privileged"} {
		if _, err := ParseMount(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}

func TestNormalizeOptions(t *testing.T) {
	for _, test := range []struct{ in, want string }{
		{"--shm-size 1g --init", "--shm-size=1g --init"},
		{"--shm-size=1g", "--shm-size=1g"},
		{"-u 1000 -w /app", "--user=1000 --workdir=/app"},
		{"-u1000", "--user=1000"},
		{"-it --privileged", "--interactive --tty --privileged"},
		{"-h web --add-host a:1.2.3.4 --add-host b:1.2.3.5", "--hostname=web --add-host=a:1.2.3.4 --add-host=b:1.2.3.5"},
		{"--ulimit nofile=65535:65535 --gpus all", "--ulimit=nofile=65535:65535 --gpus=all"},
		{"--label team=a", "--label=team=a"},
		{"--read-only=false", "--read-only=false"},
	} {
		got, err := NormalizeOptions(strings.Fields(test.in))
		if err != nil || strings.Join(got, " ") != test.want {
			t.Errorf("%s: %q %v", test.in, got, err)
		}
		// What is stored is stable.
		if again, err := NormalizeOptions(got); err != nil || !reflect.DeepEqual(again, got) {
			t.Errorf("%s: not stable: %q %v", test.in, again, err)
		}
	}
	for _, in := range []string{"image:1", "--init image:1", "--shm-size", "--rm", "-d", "--name x", "-p 80:80", "-v /:/x", "--volume=/:/x", "-e A=1", "--restart=always", "--network host",
		"-m 1g", "-Z", "--label io.jarpilot.service=x", "-l io.jarpilot.base=x", "--", "-", "--Upper=1"} {
		if got, err := NormalizeOptions(strings.Fields(in)); err == nil {
			t.Errorf("accepted %q as %q", in, got)
		}
	}
	if _, err := NormalizeOptions([]string{"--env-host=a\nb"}); err == nil {
		t.Error("accepted a line break")
	}
}

func TestContainerServiceValidate(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	valid := func() *ServiceSpec {
		return &ServiceSpec{Name: "shop", Kind: KindContainer, WorkDir: "/srv/shop", Env: map[string]string{"A_B": "1", "spring.profiles": "x"},
			Container: &Container{Runtime: "docker", Image: "harbor.local:8443/app/shop:1.2", ImageID: id, Ports: []string{"8080:80"}, Mounts: []string{"./c:/c"}, Network: "appnet",
				Memory: "512m", CPUs: "0.5", Options: []string{"--init"}, StopSeconds: 30, History: []ContainerImage{{Image: "shop:1", ImageID: id}}}}
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*ServiceSpec){
		"kind without container": func(s *ServiceSpec) { s.Container = nil },
		"container without kind": func(s *ServiceSpec) { s.Kind = "" },
		"jar":                    func(s *ServiceSpec) { s.JarPath = "/a.jar" },
		"exec":                   func(s *ServiceSpec) { s.Exec = []string{"sh"} },
		"frontend":               func(s *ServiceSpec) { s.FrontendOnly = true },
		"short name":             func(s *ServiceSpec) { s.Name = "x" },
		"relative directory":     func(s *ServiceSpec) { s.WorkDir = "x" },
		"environment name":       func(s *ServiceSpec) { s.Env = map[string]string{"A=B": "1"} },
		"runtime":                func(s *ServiceSpec) { s.Container.Runtime = "sh" },
		"image option":           func(s *ServiceSpec) { s.Container.Image = "-v" },
		"no image":               func(s *ServiceSpec) { s.Container.Image = "" },
		"image id":               func(s *ServiceSpec) { s.Container.ImageID = "sha256:x" },
		"port":                   func(s *ServiceSpec) { s.Container.Ports = []string{"80"} },
		"port twice":             func(s *ServiceSpec) { s.Container.Ports = []string{"80:80", "80:81"} },
		"mount twice":            func(s *ServiceSpec) { s.Container.Mounts = []string{"./a:/x", "./b:/x/"} },
		"network option":         func(s *ServiceSpec) { s.Container.Network = "--privileged" },
		"host network and ports": func(s *ServiceSpec) { s.Container.Network = "host" },
		"memory":                 func(s *ServiceSpec) { s.Container.Memory = "lots" },
		"cpus":                   func(s *ServiceSpec) { s.Container.CPUs = "-1" },
		"entrypoint":             func(s *ServiceSpec) { s.Container.Entrypoint = "--rm" },
		"split option":           func(s *ServiceSpec) { s.Container.Options = []string{"--shm-size", "1g"} },
		"stray word":             func(s *ServiceSpec) { s.Container.Options = []string{"evil:1"} },
		"stop seconds":           func(s *ServiceSpec) { s.Container.StopSeconds = 601 },
		"history":                func(s *ServiceSpec) { s.Container.History = []ContainerImage{{Image: "x", ImageID: "y"}} },
		"too many": func(s *ServiceSpec) {
			s.Container.Command = make([]string, containerListMax+1)
		},
	} {
		s := valid()
		change(s)
		if err := s.Validate(); err == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}
