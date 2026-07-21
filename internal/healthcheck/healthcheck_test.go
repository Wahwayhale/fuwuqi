package healthcheck

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type fakeRunner struct {
	out        string
	err        error
	executable string
	args       []string
}

func (f *fakeRunner) RunArgsContextWithTimeout(_ context.Context, _ time.Duration, executable string, args ...string) (string, error) {
	f.executable = executable
	f.args = append([]string(nil), args...)
	return f.out, f.err
}

func TestNormalizeAndValidate(t *testing.T) {
	defaults := Normalize(Config{})
	if defaults != DefaultConfig() {
		t.Fatalf("defaults = %+v", defaults)
	}
	valid := []Config{
		DefaultConfig(),
		{Type: TypeHTTP, Path: "/health?deep=1", ExpectedStatus: 204, TimeoutSeconds: 5, IntervalSeconds: 10, FailureThreshold: 2},
	}
	for _, config := range valid {
		if err := Validate(config); err != nil {
			t.Fatalf("Validate(%+v): %v", config, err)
		}
	}
	invalid := []Config{
		{Type: "udp"},
		{Type: TypeHTTP, Path: "health"},
		{Type: TypeHTTP, Path: "//example.com"},
		{Type: TypeTCP, Path: "not-absolute"},
		{Type: TypeTCP, TimeoutSeconds: 31},
		{Type: TypeTCP, IntervalSeconds: 1},
		{Type: TypeTCP, FailureThreshold: 11},
	}
	for _, config := range invalid {
		if err := Validate(config); err == nil {
			t.Fatalf("Validate(%+v) succeeded", config)
		}
	}
}

func TestProbeTCPAndHTTP(t *testing.T) {
	tcp := &fakeRunner{}
	message, err := Probe(context.Background(), tcp, "127.0.0.1", 8080, DefaultConfig())
	if err != nil || message == "" || tcp.executable != "bash" {
		t.Fatalf("TCP probe = %q, %v, executable=%q", message, err, tcp.executable)
	}

	httpRunner := &fakeRunner{out: "204"}
	config := Normalize(Config{Type: TypeHTTP, Path: "/ready", ExpectedStatus: 204})
	message, err = Probe(context.Background(), httpRunner, "127.0.0.1", 8080, config)
	if err != nil || message == "" || httpRunner.executable != "curl" {
		t.Fatalf("HTTP probe = %q, %v, executable=%q", message, err, httpRunner.executable)
	}
	wantTail := []string{"--", "http://127.0.0.1:8080/ready"}
	if !reflect.DeepEqual(httpRunner.args[len(httpRunner.args)-2:], wantTail) {
		t.Fatalf("HTTP args = %#v", httpRunner.args)
	}

	httpRunner.out = "500"
	if _, err := Probe(context.Background(), httpRunner, "127.0.0.1", 8080, config); err == nil {
		t.Fatal("expected status mismatch")
	}
	httpRunner.err = errors.New("connection refused")
	if _, err := Probe(context.Background(), httpRunner, "127.0.0.1", 8080, config); err == nil {
		t.Fatal("expected probe error")
	}
}
