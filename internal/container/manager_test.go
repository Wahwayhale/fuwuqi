package container

import (
	"reflect"
	"strings"
	"testing"
)

func TestBuildCreateArgsLegacyPortAndSortedLabels(t *testing.T) {
	t.Parallel()

	got, err := buildCreateArgs(CreateOpts{
		Name:  "svc_1",
		Image: "homeserv_1:latest",
		Port:  3000,
		Labels: map[string]string{
			"z.example/revision": "rev-2",
			"a.example/service":  "service 1;$(ignored)",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"run", "-d",
		"--name", "svc_1",
		"--network", "homeserv_internal",
		"-p", "3000:3000",
		"--label", "a.example/service=service 1;$(ignored)",
		"--label", "z.example/revision=rev-2",
		"homeserv_1:latest",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestBuildCreateArgsPortModes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		opts CreateOpts
		want string
	}{
		{
			name: "explicit host port",
			opts: CreateOpts{Name: "candidate", Image: "image", Port: 3000, HostPort: 18080},
			want: "18080:3000",
		},
		{
			name: "random host port",
			opts: CreateOpts{Name: "candidate", Image: "image", Port: 3000, PublishRandomPort: true},
			want: "127.0.0.1::3000",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := buildCreateArgs(tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			for i := range got {
				if got[i] == "-p" && i+1 < len(got) {
					if got[i+1] != tc.want {
						t.Fatalf("published port = %q, want %q", got[i+1], tc.want)
					}
					return
				}
			}
			t.Fatalf("-p argument missing from %#v", got)
		})
	}
}

func TestBuildCreateArgsRejectsInvalidPortModes(t *testing.T) {
	t.Parallel()

	for _, opts := range []CreateOpts{
		{Name: "candidate", Image: "image", Port: 3000, HostPort: 18080, PublishRandomPort: true},
		{Name: "candidate", Image: "image", HostPort: 18080},
		{Name: "candidate", Image: "image", PublishRandomPort: true},
	} {
		if _, err := buildCreateArgs(opts); err == nil {
			t.Fatalf("expected validation error for %#v", opts)
		}
	}
}

func TestParsePublishedPort(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		out  string
		want int
	}{
		{name: "IPv4", out: "0.0.0.0:49153\n", want: 49153},
		{name: "IPv6", out: "[::]:49154\r\n", want: 49154},
		{name: "mapping", out: "3000/tcp -> 127.0.0.1:49155\n", want: 49155},
		{name: "plain port", out: "49156", want: 49156},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parsePublishedPort(tc.out)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("port = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestParsePublishedPortRejectsInvalidOutput(t *testing.T) {
	t.Parallel()

	for _, out := range []string{"", "no port", "0.0.0.0:0", "0.0.0.0:70000"} {
		if _, err := parsePublishedPort(out); err == nil {
			t.Fatalf("expected parse error for %q", out)
		}
	}
}

func TestParseContainerImage(t *testing.T) {
	t.Parallel()

	got, err := parseContainerImage("\r\nhomeserv_service:rev-42\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != "homeserv_service:rev-42" {
		t.Fatalf("image = %q", got)
	}
	if _, err := parseContainerImage(" \r\n "); err == nil {
		t.Fatal("expected empty image error")
	}
}

func TestParseImageExists(t *testing.T) {
	t.Parallel()

	exists, err := parseImageExists("sha256:abc123\n")
	if err != nil || !exists {
		t.Fatalf("exists = %v, err = %v", exists, err)
	}
	if _, err := parseImageExists("\r\n"); err == nil {
		t.Fatal("expected empty image ID error")
	}
}

func TestIsMissingImageMessage(t *testing.T) {
	t.Parallel()

	for _, message := range []string{
		"FATA image homeserv:test: not found",
		"FATA homeserv:test: not found",
		"No such image: homeserv:test",
		"requested image does not exist",
	} {
		if !isMissingImageMessage(message) {
			t.Fatalf("expected missing image match for %q", message)
		}
	}
	if isMissingImageMessage("permission denied while inspecting image") {
		t.Fatal("permission error must not be treated as a missing image")
	}
}

func TestBuildTagImageArgs(t *testing.T) {
	t.Parallel()

	got, err := buildTagImageArgs(
		"  registry.example.com/team/service@sha256:abc123  ",
		"  homeserv_service:legacy-job-42  ",
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"image",
		"tag",
		"registry.example.com/team/service@sha256:abc123",
		"homeserv_service:legacy-job-42",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestBuildTagImageArgsRejectsEmptyReferences(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		source  string
		target  string
		wantErr string
	}{
		{name: "empty source", source: " \r\n\t ", target: "homeserv_service:legacy", wantErr: "source image is required"},
		{name: "empty target", source: "homeserv_service:latest", target: " \r\n\t ", wantErr: "target image is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := buildTagImageArgs(tc.source, tc.target)
			if err == nil {
				t.Fatal("expected validation error")
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseRunningContainerOutput(t *testing.T) {
	t.Parallel()

	running, err := parseRunningContainerOutput("true\r\n")
	if err != nil || !running {
		t.Fatal("expected running container")
	}
	running, err = parseRunningContainerOutput("false\n")
	if err != nil || running {
		t.Fatal("expected stopped or missing container")
	}
	if _, err := parseRunningContainerOutput("unknown"); err == nil {
		t.Fatal("expected invalid state error")
	}
}

func TestBuildUpdateResourcesArgs(t *testing.T) {
	t.Parallel()
	got, err := buildUpdateResourcesArgs("abc123", 768, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"update", "--memory=768m", "--cpus=1.5", "abc123"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args = %#v, want %#v", got, want)
	}
}

func TestBuildUpdateResourcesArgsRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		container string
		memoryMB  int
		cpuLimit  float64
	}{
		{name: "missing container", memoryMB: 512, cpuLimit: 1},
		{name: "missing memory", container: "abc", cpuLimit: 1},
		{name: "missing CPU", container: "abc", memoryMB: 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := buildUpdateResourcesArgs(tc.container, tc.memoryMB, tc.cpuLimit); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}
