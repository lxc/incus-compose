package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/client"
	"github.com/lxc/incus-compose/internal/testlib"
)

func TestE2EWatch(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  db:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
  web:
    image: docker.io/library/busybox:glibc
    depends_on: [db]
    x-incus:
      oci.entrypoint: sh
    configs:
      - source: app_conf
        target: /tmp/app.conf
    secrets:
      - source: token
        target: /tmp/token
    volumes:
      - type: bind
        source: ./seed
        target: /seed
        x-incus-compose:
          seed: true
      - type: bind
        source: ./single.conf
        target: /single.conf
        x-incus-compose:
          seed: true
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
        - path: ./hook
          action: sync+exec
          target: /hook
          exec:
            command: ["sh", "-c", "cat /hook/message.txt > /tmp/hook-result"]
        - path: ./restart
          action: restart
configs:
  app_conf:
    file: ./app.conf
secrets:
  token:
    file: ./token
`,
		"www/initial.txt":     "initial\n",
		"www/change.txt":      "before\n",
		"hook/message.txt":    "hook-before\n",
		"restart/trigger.txt": "restart\n",
		"app.conf":            "config-one\n",
		"token":               "secret-one\n",
		"seed/seed.txt":       "seed-one\n",
		"single.conf":         "single-one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/initial.txt"}, "initial", time.Minute))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "change.txt"), []byte("after\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/change.txt"}, "after", 30*time.Second))

	require.NoError(t, os.Remove(filepath.Join(dir, "www", "change.txt")))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"sh", "-c", "test ! -e /www/change.txt && echo gone"}, "gone", 30*time.Second))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "hook", "message.txt"), []byte("hook-after\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/tmp/hook-result"}, "hook-after", 30*time.Second))

	before, err := watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	dbBefore, err := watchStartTime(watchCtx, t, pn, compose, "db")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "restart", "trigger.txt"), []byte("restarted\n"), 0o600))
	require.NoError(t, pollWatchRestart(watchCtx, t, pn, compose, "web", before, 30*time.Second))
	dbAfter, err := watchStartTime(watchCtx, t, pn, compose, "db")
	require.NoError(t, err)
	assert.Equal(t, dbBefore, dbAfter, "a watch restart must not stop dependent services")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("config-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/tmp/app.conf"}, "config-two", 30*time.Second))
	requireWatchHash(watchCtx, t, pn, compose)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "token"), []byte("secret-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/tmp/token"}, "secret-two", 30*time.Second))
	requireWatchHash(watchCtx, t, pn, compose)

	before, err = watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "seed", "seed.txt"), []byte("seed-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/seed/seed.txt"}, "seed-two", 30*time.Second))
	after, err := watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	assert.Equal(t, before, after, "directory seeding must not restart the consumer")

	before, err = watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "single.conf"), []byte("single-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/single.conf"}, "single-two", 30*time.Second))
	require.NoError(t, pollWatchRestart(watchCtx, t, pn, compose, "web", before, 30*time.Second))
	requireWatchHash(watchCtx, t, pn, compose)
}

func TestE2EWatchSeedVolume(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    volumes:
      - type: bind
        source: ./seed
        target: /seed
        x-incus-compose:
          sync: true
      - type: bind
        source: ./plain
        target: /plain
        x-incus-compose:
          seed: true
`,
		"seed/seed.txt":  "seed-one\n",
		"plain/kept.txt": "kept\n",
		"plain/seed.txt": "plain-one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch seed stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/seed/seed.txt"}, "seed-one", time.Minute))
	before, err := watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "seed", "seed.txt"), []byte("seed-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/seed/seed.txt"}, "seed-two", 30*time.Second))

	second := filepath.Join(dir, "seed", "posts", "second.md")
	require.NoError(t, os.MkdirAll(filepath.Dir(second), 0o755))
	require.NoError(t, os.WriteFile(second, []byte("second\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/seed/posts/second.md"}, "second", 30*time.Second))
	require.NoError(t, os.Remove(second))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"sh", "-c", "test ! -e /seed/posts/second.md && echo gone"}, "gone", 30*time.Second))

	// Without sync, seeding goes on but never deletes.
	require.NoError(t, os.Remove(filepath.Join(dir, "plain", "kept.txt")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "plain", "seed.txt"), []byte("plain-two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/plain/seed.txt"}, "plain-two", 30*time.Second))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/plain/kept.txt"}, "kept", 30*time.Second))

	after, err := watchStartTime(watchCtx, t, pn, compose, "web")
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestE2EUpWatch(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
          ignore: ["ignored/"]
`,
		"www/app.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "up", "--watch")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("up --watch stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/app.txt"}, "one", time.Minute))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "app.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/app.txt"}, "two", 30*time.Second))

	require.NoError(t, os.MkdirAll(filepath.Join(dir, "www", "nested"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "nested", "allowed.txt"), []byte("allowed\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/nested/allowed.txt"}, "allowed", 30*time.Second))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "www", "ignored"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "ignored", "secret.txt"), []byte("secret\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"sh", "-c", "test ! -e /www/ignored/secret.txt && echo ignored"}, "ignored", 30*time.Second))
}

func TestE2EWatchReplicas(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
`,
		"www/app.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--scale", "web=3")
	require.NoError(t, err)
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "incus", "stop", "web-2")
	require.NoError(t, err)
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "incus", "delete", "web-2")
	require.NoError(t, err)

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch", "--no-up")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch replicas stderr:\n%s", stderr.String())
		}
	}()

	for _, instance := range []string{"web-1", "web-3"} {
		require.NoError(t, pollWatchInstanceExec(watchCtx, t, pn, compose, instance, []string{"cat", "/www/app.txt"}, "one", time.Minute))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "app.txt"), []byte("two\n"), 0o600))
	for _, instance := range []string{"web-1", "web-3"} {
		require.NoError(t, pollWatchInstanceExec(watchCtx, t, pn, compose, instance, []string{"cat", "/www/app.txt"}, "two", 30*time.Second))
	}

	c := projectClient(watchCtx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	_, _, err = conn.GetInstance(watchCtx, c.IncusProject(), "web-2", nil)
	require.Error(t, err, "the replica gap must not be recreated")
}

// TestE2EWatchRestartKeepsReplicas covers the restart, which passes --scale to
// stop and start: on their own, both delete the replicas beyond it.
func TestE2EWatchRestartKeepsReplicas(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	testlib.SkipLocalStorageCluster(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/alpine:edge
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: restart
`,
		"www/app.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd", "--no-dns", "--scale", "web=3")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)

	names := []string{"web-1", "web-2", "web-3"}
	before := map[string]time.Time{}
	for _, name := range names {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), name, nil)
		require.NoError(t, err)
		before[name] = inst.LastUsedAt
	}

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch", "--no-up", "--scale", "web=1")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch restart stderr:\n%s", stderr.String())
		}
	}()

	restarted := func(name string) (used, running bool) {
		inst, _, err := conn.GetInstance(ctx, c.IncusProject(), name, nil)
		if err != nil {
			return false, false
		}
		return inst.LastUsedAt.After(before[name]), inst.Status == "Running"
	}

	// The watcher needs a moment to come up, so the file changes until it reacts.
	// Not waiting for web-1 to run here: another write would restart it again.
	require.Eventually(t, func() bool {
		used, _ := restarted("web-1")
		if !used {
			_ = os.WriteFile(filepath.Join(dir, "www", "app.txt"), []byte(time.Now().String()), 0o600)
		}
		return used
	}, time.Minute, 5*time.Second)

	for _, name := range names {
		assert.Eventually(t, func() bool {
			used, running := restarted(name)
			return used && running
		}, 30*time.Second, time.Second, "%s must be restarted, not deleted", name)
	}
}

func TestE2EWatchContinuesAfterError(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    configs:
      - source: app_conf
        target: /tmp/app.conf
    develop:
      watch:
        - path: ./hook
          action: sync+exec
          target: /hook
          initial_sync: true
          exec:
            command: ["sh", "-c", "cat /hook/message.txt > /tmp/result; touch /tmp/attempted; test $$(cat /hook/message.txt) = good"]
configs:
  app_conf:
    file: ./app.conf
`,
		"hook/message.txt": "bad\n",
		"app.conf":         "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch error stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/hook/message.txt"}, "bad", time.Minute))
	requireWatchHash(watchCtx, t, pn, compose)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("two\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hook", "message.txt"), []byte("bad\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"sh", "-c", "test -e /tmp/attempted && echo attempted"}, "attempted", time.Minute))
	requireWatchHashDrift(watchCtx, t, pn, compose)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hook", "message.txt"), []byte("good\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/tmp/result"}, "good", 30*time.Second))
	requireWatchHash(watchCtx, t, pn, compose)
}

func TestE2EUpWatchInterrupt(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	if runtime.GOOS == "windows" {
		t.Skip("sending os.Interrupt is not supported on Windows")
	}

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
`,
		"www/app.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "up", "--watch")
	require.NoError(t, err)
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = cmd.Process.Kill()
			<-waitCh
		}
		if t.Failed() {
			t.Logf("up --watch interrupt stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/www/app.txt"}, "one", time.Minute))
	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	select {
	case err := <-waitCh:
		waited = true
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		t.Fatal("up --watch did not stop after interrupt")
	}

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "web", "--", "true")
	require.Error(t, err, "attached up --watch must stop services on interrupt")
}

func TestE2EWatchRequiresRules(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
`,
	})
	compose := filepath.Join(dir, "compose.yaml")
	for _, args := range [][]string{{"watch"}, {"up", "--watch"}} {
		t.Run(args[0], func(t *testing.T) {
			pn := t.Name() + "/" + args[0]
			testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
			_, err := testlib.RunCompose(ctx, t, pn, "", nil, append([]string{"-f", compose}, args...)...)
			require.ErrorContains(t, err, "none of the selected services is configured for watch")

			out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--all", "--format", "json")
			require.NoError(t, err)
			assert.Contains(t, out, `"status": "Unknown"`, "it must fail before creating instances")
		})
	}
}

func TestE2EUpWatchNoBuild(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-no-build:latest
    build:
      context: .
      dockerfile: Dockerfile
    develop:
      watch:
        - path: ./version.txt
          action: rebuild
`,
		"Dockerfile":  "FROM docker.io/library/busybox:glibc\n",
		"version.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--watch", "--no-build")
	require.ErrorContains(t, err, "--no-build is incompatible with --watch")
	gc, err := client.NewTestClient(ctx)
	require.NoError(t, err)
	config, err := gc.ProjectConfig(testlib.ProjectName(pn))
	require.NoError(t, err)
	assert.Empty(t, config, "the flag conflict must fail before creating the project")
}

func TestE2EWatchRebuild(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)
	skipIfNoBuilder(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-rebuild:latest
    build:
      context: .
      dockerfile: Dockerfile
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./version.txt
          action: rebuild
`,
		"Dockerfile":  "FROM docker.io/library/busybox:glibc\nCOPY version.txt /version.txt\n",
		"version.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch rebuild stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "one", 90*time.Second))
	c := projectClient(watchCtx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	before, _, err := conn.GetInstance(watchCtx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "version.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "two", 90*time.Second))
	after, _, err := conn.GetInstance(watchCtx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.NotEqual(t, before.Config["volatile.uuid"], after.Config["volatile.uuid"])
}

func TestE2EDetailedUpWatchRebuildNoHealthd(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	skipIfNoBuilder(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-rebuild-no-healthd:latest
    build:
      context: .
      no_cache: true
    x-incus:
      oci.entrypoint: sh
    healthcheck:
      test: ["CMD", "true"]
    develop:
      watch:
        - path: ./version.txt
          action: rebuild
`,
		"Dockerfile":  "FROM docker.io/library/busybox:glibc\nCOPY version.txt /version.txt\n",
		"version.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil,
		"-f", compose, "up", "--watch", "--no-healthd")
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("up watch no-healthd stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "one", 90*time.Second))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "version.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "two", 30*time.Second))
}

func TestE2EDetailedWatchRebuildUpdateConfigNoUp(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	skipIfNoBuilder(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-rebuild-update:latest
    build:
      context: .
      no_cache: true
    x-incus:
      oci.entrypoint: sh
    deploy:
      update_config:
        parallelism: 1
        order: start-first
    develop:
      watch:
        - path: ./version.txt
          action: rebuild
`,
		"Dockerfile":  "FROM docker.io/library/busybox:glibc\nCOPY version.txt /version.txt\n",
		"version.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach", "--no-healthd")
	require.NoError(t, err)

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil, "-f", compose, "watch", "--no-up")
	require.NoError(t, err)
	waited := false
	defer func() {
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Logf("watch update_config stderr:\n%s", stderr.String())
		}
	}()

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "one", 30*time.Second))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "version.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "two", 30*time.Second))
	cancel()
	_ = cmd.Wait()
	waited = true
	assert.NotContains(t, stderr.String(), "rebuilding services")
}

func TestE2EDetailedWatchRebuildScope(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	skipIfNoBuilder(t)

	builder, err := exec.LookPath("podman")
	if err != nil {
		builder, err = exec.LookPath("docker")
	}
	require.NoError(t, err)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-rebuild-scope-web:latest
    build:
      context: ./web
      no_cache: true
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./web/version.txt
          action: rebuild
  synced:
    image: localhost/watch-rebuild-scope-synced:latest
    build:
      context: ./synced
      no_cache: true
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./synced/www
          action: sync
          target: /www
  plain:
    image: localhost/watch-rebuild-scope-plain:latest
    build:
      context: ./plain
      no_cache: true
    x-incus:
      oci.entrypoint: sh
`,
		"web/Dockerfile":    "FROM docker.io/library/busybox:glibc\nCOPY version.txt /version.txt\n",
		"web/version.txt":   "one\n",
		"synced/Dockerfile": "FROM docker.io/library/busybox:glibc\n",
		"synced/www/a":      "one\n",
		"plain/Dockerfile":  "FROM docker.io/library/busybox:glibc\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	logPath := filepath.Join(dir, "builder.log")
	wrapper := filepath.Join(dir, "builder.sh")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\nexec %q \"$@\"\n", logPath, builder)
	require.NoError(t, os.WriteFile(wrapper, []byte(script), 0o755))
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err = testlib.RunCompose(ctx, t, pn, "", nil,
		"-f", compose, "up", "--detach", "--no-start", "--no-healthd", "--builder", wrapper)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(logPath, nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "version.txt"), []byte("startup\n"), 0o600))

	watchCtx, cancel := context.WithCancel(ctx)
	cmd, _, stderr, err := testlib.StartCompose(watchCtx, t, pn, "", nil,
		"-f", compose, "watch", "--builder", wrapper)
	require.NoError(t, err)
	defer func() {
		cancel()
		_ = cmd.Wait()
		if t.Failed() {
			t.Logf("watch rebuild scope stderr:\n%s", stderr.String())
		}
	}()
	readLog := func() string {
		t.Helper()
		content, err := os.ReadFile(logPath)
		require.NoError(t, err)
		return string(content)
	}

	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "startup", 90*time.Second))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "plain", []string{"echo", "plain"}, "plain", 30*time.Second))
	log := readLog()
	assert.Equal(t, 1, strings.Count(log, "/web/Dockerfile"), "startup must build the changed image exactly once")
	assert.Equal(t, 1, strings.Count(log, "/synced/Dockerfile"), "startup must build every service with a develop section")
	assert.NotContains(t, log, "/plain", "watch startup must not force-build services without a develop section")

	require.NoError(t, os.WriteFile(logPath, nil, 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "web", "version.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(watchCtx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "two", 90*time.Second))
	log = readLog()
	assert.Equal(t, 1, strings.Count(log, "/web/Dockerfile"), "rebuild must not build the image twice")
	assert.NotContains(t, log, "/plain")
	assert.NotContains(t, log, "/synced")

	cancel()
	_ = cmd.Wait()
	require.NoError(t, os.WriteFile(logPath, nil, 0o600))
	startWatchProcess(t, pn, compose, "up", "--watch", "--builder", wrapper)
	touchWatchUntilSynced(ctx, t, pn, compose, "synced", filepath.Join(dir, "synced", "www", "a"), "/www/a")
	assert.Empty(t, readLog(), "up --watch must not build an image that exists")
}

func TestE2EWatchRootRecreated(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    volumes:
      - data:/www/data
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
          initial_sync: true
volumes:
  data:
`,
		"www/app.txt":       "one\n",
		"www/data/seed.txt": "seed\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	www := filepath.Join(dir, "www")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	startWatchProcess(t, pn, compose, "watch")

	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/www/data/seed.txt"}, "seed", time.Minute))
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "web", "--",
		"sh", "-c", "echo keep > /www/image.txt; echo keep > /www/data/keep.txt")
	require.NoError(t, err)

	require.NoError(t, os.RemoveAll(www))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"sh", "-c", "test ! -e /www/app.txt && echo gone"}, "gone", 30*time.Second))
	require.NoError(t, os.Mkdir(www, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(www, "app.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/www/app.txt"}, "two", 30*time.Second))

	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", "web", "--",
		"cat", "/www/image.txt", "/www/data/keep.txt")
	require.NoError(t, err, "files the watcher did not copy must survive")
	assert.Equal(t, 2, strings.Count(out, "keep"))
}

func TestE2EWatchRetriesFailedRestart(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    configs:
      - source: app_conf
        target: /tmp/app.conf
    post_start:
      - command: ["sh", "-c", "test ! -e /www/block && cat /tmp/app.conf > /result"]
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
configs:
  app_conf:
    file: ./app.conf
`,
		"www/ready.txt": "zero\n",
		"app.conf":      "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	stderr := startWatchProcess(t, pn, compose, "watch", "--no-up")
	touchWatchUntilSynced(ctx, t, pn, compose, "web", filepath.Join(dir, "www", "ready.txt"), "/www/ready.txt")

	block := filepath.Join(dir, "www", "block")
	require.NoError(t, os.WriteFile(block, nil, 0o600))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"sh", "-c", "test -e /www/block && echo blocked"}, "blocked", 30*time.Second))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("two\n"), 0o600))
	require.Eventually(t, func() bool {
		return strings.Contains(stderr(), "restarting service web")
	}, time.Minute, 200*time.Millisecond)
	requireWatchHashDrift(ctx, t, pn, compose)

	require.NoError(t, os.Remove(block))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/result"}, "two", time.Minute))
	pollWatchHash(ctx, t, pn, compose)
}

func TestE2EWatchKeepsComposeDrift(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	content := `services:
  web:
    image: docker.io/library/busybox:glibc
    environment:
      FOO: old
    x-incus:
      oci.entrypoint: sh
    configs:
      - source: app_conf
        target: /tmp/app.conf
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
configs:
  app_conf:
    file: ./app.conf
`
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml":  content,
		"www/ready.txt": "zero\n",
		"app.conf":      "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(compose, []byte(strings.Replace(content, "FOO: old", "FOO: new", 1)), 0o600))

	startWatchProcess(t, pn, compose, "watch", "--no-up")
	ready := filepath.Join(dir, "www", "ready.txt")
	touchWatchUntilSynced(ctx, t, pn, compose, "web", ready, "/www/ready.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/tmp/app.conf"}, "two", time.Minute))
	// A second synced batch proves the first one, stamp included, is over.
	touchWatchUntilSynced(ctx, t, pn, compose, "web", ready, "/www/ready.txt")
	requireWatchHashDrift(ctx, t, pn, compose)

	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"sh", "-c", "echo $FOO"}, "new", 30*time.Second))
}

func TestE2EDetailedWatchRebuildNoUpKeepsDNS(t *testing.T) {
	t.Parallel()
	testlib.SkipE2EDetailed(t)
	skipIfNoBuilder(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: localhost/watch-rebuild-dns:latest
    build:
      context: .
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
        - path: ./version.txt
          action: rebuild
`,
		"Dockerfile":    "FROM docker.io/library/busybox:glibc\nCOPY version.txt /version.txt\n",
		"version.txt":   "one\n",
		"www/ready.txt": "zero\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	before, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.NotEmpty(t, before.Config["oci.dns.nameservers"])

	startWatchProcess(t, pn, compose, "watch", "--no-up")
	touchWatchUntilSynced(ctx, t, pn, compose, "web", filepath.Join(dir, "www", "ready.txt"), "/www/ready.txt")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "version.txt"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/version.txt"}, "two", 90*time.Second))
	after, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	assert.Equal(t, before.Config["oci.dns.nameservers"], after.Config["oci.dns.nameservers"])
	assert.Equal(t, before.Config["oci.dns.search"], after.Config["oci.dns.search"])
}

func TestE2EWatchChangeDuringUp(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    configs:
      - source: app_conf
        target: /tmp/app.conf
    post_start:
      - command: ["sh", "-c", "test -e /starting || { touch /starting; sleep 10; touch /started; }"]
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
configs:
  app_conf:
    file: ./app.conf
`,
		"www/app.txt": "one\n",
		"app.conf":    "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	startWatchProcess(t, pn, compose, "watch")

	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"sh", "-c", "test -e /starting && ! test -e /started && echo starting"}, "starting", time.Minute))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "www", "app.txt"), []byte("two\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.conf"), []byte("two\n"), 0o600))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/www/app.txt"}, "two", time.Minute))
	require.NoError(t, pollWatchExec(ctx, t, pn, compose, "web", []string{"cat", "/tmp/app.conf"}, "two", time.Minute))
	pollWatchHash(ctx, t, pn, compose)
}

func TestE2EWatchIsolatesFailedService(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	ctx := t.Context()
	pn := t.Name()
	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": `services:
  broken:
    image: docker.io/library/busybox:glibc
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
  web:
    image: docker.io/library/busybox:glibc
    depends_on: [broken]
    x-incus:
      oci.entrypoint: sh
    develop:
      watch:
        - path: ./www
          action: sync
          target: /www
`,
		"www/app.txt": "one\n",
	})
	compose := filepath.Join(dir, "compose.yaml")
	testlib.CleanupCompose(t, pn, "-f", compose, "down", "--project")
	_, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "up", "--detach")
	require.NoError(t, err)
	_, err = testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "incus", "delete", "--force", "broken-1")
	require.NoError(t, err)

	// broken is watched too, being a dependency.
	stderr := startWatchProcess(t, pn, compose, "watch", "--no-up", "web")
	touchWatchUntilSynced(ctx, t, pn, compose, "web", filepath.Join(dir, "www", "app.txt"), "/www/app.txt")
	require.Eventually(t, func() bool {
		return strings.Contains(stderr(), "syncing service broken")
	}, 30*time.Second, 200*time.Millisecond)
}

func TestE2EUpWatchDetach(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{
		"compose.yaml": "services:\n  web:\n    image: docker.io/library/busybox:glibc\n",
	})
	_, err := testlib.RunCompose(t.Context(), t, t.Name(), "", nil, "-f", filepath.Join(dir, "compose.yaml"), "up", "--watch", "--detach")
	require.ErrorContains(t, err, "--detach is incompatible with --watch")
}

// startWatchProcess runs a watch for the rest of the test and returns its stderr so far.
func startWatchProcess(t *testing.T, pn, compose string, args ...string) func() string {
	t.Helper()

	logPath := filepath.Join(t.TempDir(), "stderr.log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	stderr := func() string {
		content, err := os.ReadFile(logPath)
		require.NoError(t, err)
		return string(content)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, testlib.ComposeBin(t), append([]string{"-f", compose}, testlib.Args(pn, args...)...)...)
	cmd.Dir = testlib.RepoRoot(t)
	cmd.Stderr = logFile
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
		_ = logFile.Close()
		if t.Failed() {
			t.Logf("watch stderr:\n%s", stderr())
		}
	})
	return stderr
}

// touchWatchUntilSynced rewrites a synced file until the watcher picks it up.
func touchWatchUntilSynced(ctx context.Context, t *testing.T, pn, compose, service, source, target string) {
	t.Helper()

	want := strconv.FormatInt(time.Now().UnixNano(), 10)
	var err error
	for range 10 {
		require.NoError(t, os.WriteFile(source, []byte(want+"\n"), 0o600))
		err = pollWatchExec(ctx, t, pn, compose, service, []string{"cat", target}, want, 5*time.Second)
		if err == nil {
			return
		}
	}
	require.NoError(t, err)
}

func pollWatchHash(ctx context.Context, t *testing.T, pn, compose string) {
	t.Helper()

	require.Eventually(t, func() bool {
		out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--format", "json")
		return err == nil && strings.Contains(out, "web-1") && !strings.Contains(out, `"config_changed": true`)
	}, 30*time.Second, 500*time.Millisecond)
	requireWatchHash(ctx, t, pn, compose)
}

func pollWatchExec(ctx context.Context, t *testing.T, pn, compose, service string, cmd []string, want string, timeout time.Duration) error {
	t.Helper()

	args := append([]string{"-f", compose, "exec", "--no-tty", service, "--"}, cmd...)
	return pollWatchCommand(ctx, t, pn, args, want, timeout)
}

func pollWatchInstanceExec(ctx context.Context, t *testing.T, pn, compose, instance string, cmd []string, want string, timeout time.Duration) error {
	t.Helper()

	args := append([]string{"-f", compose, "incus", "exec", instance, "--"}, cmd...)
	return pollWatchCommand(ctx, t, pn, args, want, timeout)
}

func pollWatchCommand(ctx context.Context, t *testing.T, pn string, args []string, want string, timeout time.Duration) error {
	t.Helper()

	deadline := time.Now().Add(timeout)
	var lastOut string
	var lastErr error
	for {
		out, err := testlib.RunCompose(ctx, t, pn, "", nil, args...)
		if err == nil && strings.Contains(out, want) {
			return nil
		}
		lastOut = out
		lastErr = err
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s waiting for %q: last output=%q: %w", timeout, want, lastOut, lastErr)
}

func watchStartTime(ctx context.Context, t *testing.T, pn, compose, service string) (float64, error) {
	t.Helper()

	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "exec", "--no-tty", service, "--", "cat", "/proc/1/stat")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(out)
	if len(fields) < 22 {
		return 0, fmt.Errorf("short stat output %q", out)
	}
	return strconv.ParseFloat(fields[21], 64)
}

func pollWatchRestart(ctx context.Context, t *testing.T, pn, compose, service string, previous float64, timeout time.Duration) error {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		current, err := watchStartTime(ctx, t, pn, compose, service)
		if err == nil && current > previous {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for init process start time to exceed %f", timeout, previous)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func requireWatchHash(ctx context.Context, t *testing.T, pn, compose string) {
	t.Helper()

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	hashes, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "config", "--hash", "web")
	require.NoError(t, err)
	assert.Equal(t, "web "+inst.Config[client.ConfigHashKey]+"\n", hashes)

	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--format", "json")
	require.NoError(t, err)
	assert.NotContains(t, out, `"config_changed": true`)
}

func requireWatchHashDrift(ctx context.Context, t *testing.T, pn, compose string) {
	t.Helper()

	c := projectClient(ctx, t, pn)
	conn, err := c.Connection()
	require.NoError(t, err)
	inst, _, err := conn.GetInstance(ctx, c.IncusProject(), "web-1", nil)
	require.NoError(t, err)
	require.NotEmpty(t, inst.Config[client.ConfigHashKey])
	hashes, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "config", "--hash", "web")
	require.NoError(t, err)
	assert.NotEqual(t, "web "+inst.Config[client.ConfigHashKey]+"\n", hashes)

	out, err := testlib.RunCompose(ctx, t, pn, "", nil, "-f", compose, "ps", "--format", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"config_changed": true`)
}
