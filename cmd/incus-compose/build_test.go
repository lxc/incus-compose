package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
)

func skipIfNoBuilder(t *testing.T) {
	t.Helper()
	if override := os.Getenv("INCUS_COMPOSE_BUILD_BUILDER"); override != "" {
		if _, err := exec.LookPath(override); err != nil {
			t.Skipf("Skipping: INCUS_COMPOSE_BUILD_BUILDER=%q not found", override)
		}
		return
	}
	if _, err := exec.LookPath("podman"); err == nil {
		return
	}
	if _, err := exec.LookPath("docker"); err == nil {
		return
	}
	t.Skip("Skipping: podman or docker not found")
}

func TestBuildCommandWithBuildFixture(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	fixture := testlib.Fixture(t, "with-build", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", fixture, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", fixture, "build")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)

	r, err := c.Resource(client.KindImage, "localhost/app:latest", &client.ImageConfig{})
	require.NoError(t, err)
	require.NoError(t, client.RunAction(ctx, r, client.ActionEnsure))

	r, err = c.Resource(client.KindImage, "localhost/app2:latest", &client.ImageConfig{})
	require.NoError(t, err)
	require.NoError(t, client.RunAction(ctx, r, client.ActionEnsure))
}

func TestBuildCommandWithContainerfile(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Containerfile": "FROM docker.io/alpine:latest\n",
		"compose.yaml": `services:
  app:
    build:
      context: .
      no_cache: true
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "build")
	require.NoError(t, err)
}

func TestBuildCommandWithServiceFilter(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": `FROM docker.io/alpine:latest AS runtime
RUN echo "built by incus-compose"
`,
		"compose.yaml": `services:
  app:
    build:
      no_cache: true
      context: .
      target: runtime
  app2:
    build:
      no_cache: true
      context: .
      dockerfile_inline: |
        FROM docker.io/alpine:latest
        RUN echo "built inline by incus-compose"
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "build", "app")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	r, err := c.Resource(client.KindImage, "localhost/app:latest", &client.ImageConfig{})
	require.NoError(t, err)
	require.NoError(t, client.RunAction(ctx, r, client.ActionEnsure))

	r, err = c.Resource(client.KindImage, "localhost/app2:latest", &client.ImageConfig{})
	require.NoError(t, err)
	require.Error(t, client.RunAction(ctx, r, client.ActionEnsure))
}

// TestE2EDetailedBuildImageEnvironment pins that environment variables from a built image
// reach the running container.
func TestE2EDetailedBuildImageEnvironment(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": `FROM docker.io/alpine:latest
ENV GREETING=hello
ENV PATH=/opt/bin:/usr/bin
`,
		"compose.yaml": `services:
  app:
    build:
      no_cache: true
      context: .
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	stdout, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "app", "env")
	require.NoError(t, err)

	assert.Contains(t, stdout, "GREETING=hello")
	assert.Contains(t, stdout, "PATH=/opt/bin:/usr/bin")
	assert.Contains(t, stdout, "HOME=/root")
}

// TestE2EUpBuildRecreatesOnUpload pins that --build leaves instances alone
// when nothing is uploaded and recreates only services whose image was uploaded.
func TestE2EUpBuildRecreatesOnUpload(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	testlib.SkipNoSourceDateEpoch(t, "")
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": `FROM docker.io/alpine:latest
RUN echo "built by incus-compose"
`,
		"compose.yaml": `services:
  app:
    build:
      no_cache: true
      context: .
  plain:
    image: images:alpine/edge
`,
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	uuid := func(name string) string {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), name, nil)
		require.NoError(t, err)

		return inst.Config["volatile.uuid"]
	}
	fingerprint := func() string {
		alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), "local/app:latest", nil)
		require.NoError(t, err)

		return alias.Target
	}

	app, plain := uuid("app-1"), uuid("plain-1")
	image := fingerprint()
	require.NotEmpty(t, app)
	require.NotEmpty(t, plain)
	require.NotEmpty(t, image)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--build")
	require.NoError(t, err)

	require.Equal(t, app, uuid("app-1"), "an unchanged build must not recreate the service")
	require.Equal(t, plain, uuid("plain-1"), "--build must leave an unrelated service alone")
	require.Equal(t, image, fingerprint(), "an unchanged build must not replace the image")

	dockerfile := filepath.Join(dir, "Dockerfile")
	err = os.WriteFile(dockerfile, []byte(`FROM docker.io/alpine:latest
RUN echo "built by incus-compose"
RUN echo "changed by incus-compose" > /changed
`), 0o644)
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--build")
	require.NoError(t, err)

	require.NotEqual(t, app, uuid("app-1"), "--build must recreate the service whose image changed")
	require.Equal(t, plain, uuid("plain-1"), "--build must leave an unrelated service alone")
	require.NotEqual(t, image, fingerprint(), "a changed build must replace the image")
}

func TestE2EDetailedUpPullPolicyBuild(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	suffix := time.Now().UnixNano()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": "FROM docker.io/library/busybox:glibc\nRUN echo one > /version\n",
		"compose.yaml": fmt.Sprintf(`services:
  fresh:
    image: localhost/policy-fresh-%[1]d:latest
    pull_policy: build
    build:
      context: .
      no_cache: true
  missing:
    image: localhost/policy-missing-%[1]d:latest
    build:
      context: .
      no_cache: true
  unbuilt:
    image: docker.io/library/busybox:glibc
    pull_policy: build
`, suffix),
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	run := func(args ...string) string {
		stdout, stderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil, append([]string{"-f", compose}, args...)...)
		require.NoError(t, err, stdout+stderr)

		return stdout + stderr
	}
	up := []string{"up", "--detach", "--no-start", "--no-healthd", "--no-dns"}

	require.Contains(t, run(up...), "pull_policy: build needs a build section")

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	fingerprint := func(service string) string {
		alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), fmt.Sprintf("local/policy-%s-%d:latest", service, suffix), nil)
		require.NoError(t, err)

		return alias.Target
	}

	fresh, missing := fingerprint("fresh"), fingerprint("missing")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"),
		[]byte("FROM docker.io/library/busybox:glibc\nRUN echo two > /version\n"), 0o600))

	run(append(up, "--no-build")...)
	require.Equal(t, fresh, fingerprint("fresh"), "--no-build must win over the policy")

	run("scale", "--no-healthd", "--no-dns", "fresh=1")
	require.Equal(t, fresh, fingerprint("fresh"), "scale must not build")

	run(up...)
	require.NotEqual(t, fresh, fingerprint("fresh"), "the policy must build again")
	require.Equal(t, missing, fingerprint("missing"), "a service without the policy must keep its image")

	fresh = fingerprint("fresh")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Dockerfile"),
		[]byte("FROM docker.io/library/busybox:glibc\nRUN echo three > /version\n"), 0o600))
	run("create", "--no-healthd", "--no-dns")
	require.NotEqual(t, fresh, fingerprint("fresh"), "create must follow the policy")
}

func TestE2EDetailedUpQuietBuildWithoutBuildFlag(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	skipIfNoBuilder(t)

	for _, test := range []struct {
		name       string
		quiet      bool
		wantMarker bool
	}{
		{name: "loud", wantMarker: true},
		{name: "quiet", quiet: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := t.Context()
			pn := t.Name()
			marker := "INCUS_COMPOSE_QUIET_BUILD_MARKER"
			image := fmt.Sprintf("localhost/up-quiet-build-%s-%d:latest", test.name, time.Now().UnixNano())
			dir := testlib.WriteTempFiles(t, map[string]string{
				"Dockerfile": "FROM docker.io/library/busybox:glibc\nRUN echo " + marker + "\n",
				"compose.yaml": fmt.Sprintf(`services:
  web:
    image: %s
    build:
      context: .
      no_cache: true
`, image),
			})
			compose := filepath.Join(dir, "compose.yaml")
			testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

			args := []string{"-f", compose, "up", "--detach", "--no-start", "--no-healthd"}
			if test.quiet {
				args = append(args, "--quiet-build")
			}
			stdout, stderr, err := testlib.RunComposeStderr(ctx, t, pn, "", nil, args...)
			require.NoError(t, err, stdout+stderr)
			output := stdout + stderr
			if test.wantMarker {
				assert.Contains(t, output, marker)
			} else {
				assert.NotContains(t, output, marker)
			}
		})
	}
}

func TestE2EDetailedUpBuildCopyChmodRecreates(t *testing.T) {
	testlib.SkipE2EDetailed(t)
	testlib.SkipLocal(t)
	testlib.SkipNoSourceDateEpoch(t, "podman")
	t.Parallel()

	ctx := t.Context()
	pn := fmt.Sprintf("%s-%x", strings.ToLower(t.Name()), time.Now().UnixNano())
	imageName := "localhost/" + pn + ":latest"
	incusName := "local/" + pn + ":latest"
	dir := testlib.WriteTempFiles(t, map[string]string{
		"Dockerfile": "FROM docker.io/alpine:latest\nCOPY --chmod=0755 start.py /start.py\n",
		"start.py":   "print(\"one\")\n",
		"compose.yaml": fmt.Sprintf(`services:
  app:
    image: %s
    build:
      context: .
`, imageName),
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--builder", "podman")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	uuid := func() string {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "app-1", nil)
		require.NoError(t, err)

		return inst.Config["volatile.uuid"]
	}
	fingerprint := func() string {
		alias, _, err := conn.GetImageAlias(ctx, c.IncusProject(), incusName, nil)
		require.NoError(t, err)

		return alias.Target
	}

	app, image := uuid(), fingerprint()
	require.NotEmpty(t, app)
	require.NotEmpty(t, image)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--builder", "podman", "--build")
	require.NoError(t, err)
	require.Equal(t, app, uuid(), "an unchanged COPY --chmod build must not recreate the instance")
	require.Equal(t, image, fingerprint(), "an unchanged COPY --chmod build must keep the OCI digest")

	err = os.WriteFile(filepath.Join(dir, "start.py"), []byte("print(\"two\")\n"), 0o644)
	require.NoError(t, err)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--builder", "podman", "--build")
	require.NoError(t, err)
	require.NotEqual(t, app, uuid(), "changed input must recreate the instance")
	require.NotEqual(t, image, fingerprint(), "changed input must change the OCI digest")
}

func TestBuildCommandWithNoBuildServices(t *testing.T) {
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	fixture := testlib.Fixture(t, "simple", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", fixture, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", fixture, "build")
	require.NoError(t, err)
}

func TestBuildCommandWithNoMatchingBuildServices(t *testing.T) {
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	fixture := testlib.Fixture(t, "with-build", "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", fixture, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", fixture, "build", "missing")
	require.Error(t, err)
}

func TestBuildCommandWithNonBuildServiceFilter(t *testing.T) {
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    build:
      no_cache: true
      context: .
  sidecar:
    image: docker.io/nginx:alpine
`,
		"Dockerfile": "FROM docker.io/alpine:latest\n",
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "build", "sidecar")
	require.Error(t, err)
}

func TestBuildCommandRejectsMultiplePlatforms(t *testing.T) {
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    build:
      context: .
      no_cache: true
      platforms:
        - linux/amd64
        - linux/arm64
`,
		"Dockerfile": "FROM docker.io/alpine:latest\n",
	})
	compose := filepath.Join(dir, "compose.yaml")

	// down reads the same rejected compose file, so take the project directly.
	deleteProjectOnCleanup(t, pn)

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "build")
	require.Error(t, err)
	require.Contains(t, err.Error(), "build.platforms with multiple platforms is not supported")
}

func TestBuildCommandRejectsUnsupportedPlatform(t *testing.T) {
	testlib.SkipLocal(t)
	t.Parallel()

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    build:
      context: .
      no_cache: true
      platforms:
        - linux/unsupported
`,
		"Dockerfile": "FROM docker.io/alpine:latest\n",
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "build")
	require.Error(t, err)
	require.Contains(t, err.Error(), "unsupported build platform linux/unsupported")
}

func TestBuildCommandReportsMissingBuilder(t *testing.T) {
	t.Parallel()
	testlib.SkipLocal(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  app:
    build:
      context: .
      no_cache: true
`,
		"Dockerfile": "FROM docker.io/alpine:latest\n",
	})
	compose := filepath.Join(dir, "compose.yaml")

	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil,
		"-f", compose, "build", "--builder", "ic-unknown-builder")
	require.Error(t, err)
	require.Contains(t, err.Error(), "no container builder")
}

func TestBuildCommandInterrupt(t *testing.T) {
	testlib.SkipE2E(t)
	testlib.SkipLocal(t)
	if runtime.GOOS == "windows" {
		t.Skip("Skipping: os.Interrupt cannot be sent on Windows")
	}
	t.Parallel()

	for name, tc := range map[string]struct {
		rm         string
		interrupts int
	}{
		// The first interrupt cancels the build, and the cleanup runs.
		"cleans up": {rm: ":", interrupts: 1},
		// A cleanup stuck on its daemon does not trap the user: the second
		// interrupt kills the process long before buildCleanupTimeout.
		"second interrupt exits": {rm: "exec sleep 20", interrupts: 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			pn := t.Name()
			dir := testlib.WriteTempFiles(t, map[string]string{
				"compose.yaml": `services:
  app:
    build:
      context: .
      no_cache: true
`,
				"Dockerfile": "FROM docker.io/alpine:latest\n",
			})
			compose := filepath.Join(dir, "compose.yaml")
			logPath := filepath.Join(dir, "calls.log")

			// A remote podman whose export hangs, so the interrupt lands while
			// both the export container and the build image exist.
			podman := filepath.Join(dir, "podman")
			script := fmt.Sprintf(`#!/bin/sh
echo "$*" >> %q
case "$1" in
info) echo true ;;
create) echo cid ;;
export) exec sleep 60 ;;
rm) %s ;;
esac
`, logPath, tc.rm)
			err := os.WriteFile(podman, []byte(script), 0o755)
			require.NoError(t, err)

			testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

			cmd := exec.CommandContext(ctx, testlib.ComposeBin(t), testlib.Args(pn, "-f", compose, "build", "--builder", podman)...)
			err = cmd.Start()
			require.NoError(t, err)

			waitForCall := func(call string) {
				require.Eventually(t, func() bool {
					data, _ := os.ReadFile(logPath)
					return strings.Contains(string(data), call)
				}, time.Minute, 50*time.Millisecond)
			}

			waitForCall("export ")
			err = cmd.Process.Signal(os.Interrupt)
			require.NoError(t, err)
			waitForCall("rm cid")

			start := time.Now()
			if tc.interrupts > 1 {
				err = cmd.Process.Signal(os.Interrupt)
				require.NoError(t, err)
			}
			require.Error(t, cmd.Wait())

			data, err := os.ReadFile(logPath)
			require.NoError(t, err)
			if tc.interrupts > 1 {
				assert.Less(t, time.Since(start), 10*time.Second)
				assert.False(t, cmd.ProcessState.Exited(), "killed by the signal")
				return
			}
			assert.Contains(t, string(data), "rmi ic-compose-build-")
		})
	}
}
