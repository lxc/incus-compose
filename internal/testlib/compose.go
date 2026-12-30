package testlib

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// ProjectName makes an Incus project name out of anything, so a test can pass
// t.Name() and get one back.
func ProjectName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, "/", "-"))
}

// Args builds the incus-compose arguments for a project, ahead of whatever the
// caller runs them with.
func Args(project string, args ...string) []string {
	return append([]string{"--debug", "--project-name", ProjectName(project)}, args...)
}

func KeepTestData() bool {
	_, keep := os.LookupEnv("INCUS_COMPOSE_TEST_KEEP")
	return keep
}

// CleanupCompose runs incus-compose on teardown and fails the test when it errors.
func CleanupCompose(t *testing.T, project string, args ...string) {
	t.Helper()

	if KeepTestData() {
		return
	}

	t.Cleanup(func() {
		_, err := RunCompose(context.Background(), t, project, "", nil, args...)
		if err != nil {
			t.Errorf("cleaning up project %s: %v", project, err)
		}
	})
}

// RunCompose runs incus-compose as a subprocess. An empty dir leaves
// --project-directory off, and a non-empty env implies --os-env.
func RunCompose(ctx context.Context, t *testing.T, project, dir string, env []string, args ...string) (string, error) {
	t.Helper()

	out, _, err := RunComposeStderr(ctx, t, project, dir, env, args...)

	return out, err
}

// RunComposeStderr is RunCompose that also returns what incus-compose wrote to
// stderr, where its log lines and warnings go.
func RunComposeStderr(ctx context.Context, t *testing.T, project, dir string, env []string, args ...string) (string, string, error) {
	t.Helper()

	full, env := composeArgs(project, dir, env, args)
	return ExecStderr(ctx, t, RepoRoot(t), env, ComposeBin(t), full...)
}

// StartCompose starts incus-compose without waiting for it to exit.
func StartCompose(ctx context.Context, t *testing.T, project, dir string, env []string, args ...string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer, error) {
	t.Helper()

	full, env := composeArgs(project, dir, env, args)
	return startExec(ctx, t, RepoRoot(t), env, ComposeBin(t), full...)
}

func composeArgs(project, dir string, env []string, args []string) ([]string, []string) {
	full := []string{}
	if len(env) > 0 {
		full = append(full, "--os-env")
	}
	if dir != "" {
		full = append(full, "--project-directory", dir)
	}
	full = append(full, Args(project, args...)...)

	// A race report leaves the exit code at 0, so a run that found one passes.
	env = append(slices.Clone(env), "GORACE=halt_on_error=1")
	if cover := os.Getenv(EnvCoverDir); cover != "" {
		env = append(env, "GOCOVERDIR="+cover)
	}
	return full, env
}
