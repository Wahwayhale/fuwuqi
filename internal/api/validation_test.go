package api

import "testing"

func TestValidationRejectsInjectionInputs(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
	}{
		{name: "branch shell", err: validateGitBranch("main;touch /tmp/pwn")},
		{name: "branch traversal", err: validateGitBranch("feature/../main")},
		{name: "git file scheme", err: validateGitURL("file:///tmp/repo")},
		{name: "scp unexpected user", err: validateGitURL("root@github.com:example/repo.git")},
		{name: "runtime newline", err: validateRuntimeVersion("20\nRUN evil")},
		{name: "environment option", err: validateEnvKey("A;touch")},
		{name: "hostname quote", err: validateHostname(`host"\nadmin = true`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.err == nil {
				t.Fatal("expected input to be rejected")
			}
		})
	}
}

func TestValidationAcceptsExpectedInputs(t *testing.T) {
	t.Parallel()
	if err := validateGitBranch("feature/safe-branch_1"); err != nil {
		t.Fatal(err)
	}
	if err := validateGitURL("https://github.com/example/repo.git"); err != nil {
		t.Fatal(err)
	}
	if err := validateGitURL("git@github.com:example/repo.git"); err != nil {
		t.Fatal(err)
	}
	if err := validateEnvKey("DATABASE_URL"); err != nil {
		t.Fatal(err)
	}
	if err := validateHostname("frp.example.com"); err != nil {
		t.Fatal(err)
	}
}
