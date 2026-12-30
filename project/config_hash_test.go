package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hashTestService() types.ServiceConfig {
	a, b := "1", "2"

	return types.ServiceConfig{
		Name: "web",
		ContainerSpec: types.ContainerSpec{
			Image:       "docker.io/nginx:alpine",
			Command:     types.ShellCommand{"nginx", "-g", "daemon off;"},
			Environment: types.MappingWithEquals{"A": &a, "B": &b},
		},
		Extensions: map[string]any{"x-incus": map[string]any{"limits.cpu": "2"}},
	}
}

func mustHash(t *testing.T, s types.ServiceConfig) string {
	t.Helper()

	hash, err := ServiceConfigHash(&types.Project{}, s)
	require.NoError(t, err)

	return hash
}

func TestServiceConfigHash(t *testing.T) {
	t.Parallel()

	base := mustHash(t, hashTestService())
	assert.Regexp(t, `^v1:[0-9a-f]{64}$`, base)

	t.Run("stable", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, base, mustHash(t, hashTestService()))
	})

	// A compose-go or yaml bump that changes the canonical form would mark
	// every instance changed; this catches it before users do. Bump "v1:" in
	// ServiceConfigHash rather than just updating the literal.
	t.Run("pinned", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "v1:5d09a098a9646658760f53330ff45191e7b96570bfa513c7388a3017ba865712", base)
	})

	t.Run("changes", func(t *testing.T) {
		t.Parallel()

		tests := map[string]func(*types.ServiceConfig){
			"env value": func(s *types.ServiceConfig) { v := "x"; s.Environment["A"] = &v },
			"image":     func(s *types.ServiceConfig) { s.Image = "docker.io/nginx:latest" },
			"command":   func(s *types.ServiceConfig) { s.Command = types.ShellCommand{"sh"} },
			"x-incus": func(s *types.ServiceConfig) {
				s.Extensions = map[string]any{"x-incus": map[string]any{"limits.cpu": "4"}}
			},
			"deploy.mode": func(s *types.ServiceConfig) {
				s.Deploy = &types.DeployConfig{Mode: "global"}
			},
			"deploy.placement": func(s *types.ServiceConfig) {
				s.Deploy = &types.DeployConfig{Placement: types.Placement{Constraints: []string{"node.role == worker"}}}
			},
			"deploy.restart_policy": func(s *types.ServiceConfig) {
				s.Deploy = &types.DeployConfig{RestartPolicy: &types.RestartPolicy{Condition: "on-failure"}}
			},
		}

		for name, mutate := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s := hashTestService()
				mutate(&s)
				assert.NotEqual(t, base, mustHash(t, s))
			})
		}
	})

	t.Run("ignored", func(t *testing.T) {
		t.Parallel()

		replicas, scale := 2, 3

		tests := map[string]func(*types.ServiceConfig){
			"deploy.replicas": func(s *types.ServiceConfig) { s.Deploy = &types.DeployConfig{Replicas: &replicas} },
			"deploy.update_config": func(s *types.ServiceConfig) {
				s.Deploy = &types.DeployConfig{UpdateConfig: &types.UpdateConfig{Order: "start-first"}}
			},
			"scale": func(s *types.ServiceConfig) { s.Scale = &scale },
			"depends_on": func(s *types.ServiceConfig) {
				s.DependsOn = types.DependsOnConfig{"db": {Condition: "service_started"}}
			},
			"pull_policy": func(s *types.ServiceConfig) { s.PullPolicy = "always" },
			"build":       func(s *types.ServiceConfig) { s.Build = &types.BuildConfig{Context: "."} },
			"develop": func(s *types.ServiceConfig) {
				s.Develop = &types.DevelopConfig{Watch: []types.Trigger{{Path: ".", Action: types.WatchActionSync, Target: "/app"}}}
			},
			"profiles": func(s *types.ServiceConfig) { s.Profiles = []string{"dev"} },
		}

		for name, mutate := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				s := hashTestService()
				mutate(&s)
				assert.Equal(t, base, mustHash(t, s))
			})
		}
	})

	t.Run("does not touch the caller's deploy", func(t *testing.T) {
		t.Parallel()

		replicas := 2
		s := hashTestService()
		s.Deploy = &types.DeployConfig{Replicas: &replicas}
		mustHash(t, s)
		require.NotNil(t, s.Deploy.Replicas)
	})
}

func TestServiceConfigHashContents(t *testing.T) {
	t.Parallel()

	t.Run("config file edit", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "app.conf")
		require.NoError(t, os.WriteFile(path, []byte("one"), 0o644))
		p := &types.Project{Configs: types.Configs{"app": {File: path}}}
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Configs: []types.ServiceConfigObjConfig{{Source: "app", Target: "/etc/app.conf"}},
		}}

		before, err := ServiceConfigHash(p, service)
		require.NoError(t, err)
		assert.Regexp(t, `^v2:[0-9a-f]{64}$`, before)

		require.NoError(t, os.WriteFile(path, []byte("two"), 0o644))
		after, err := ServiceConfigHash(p, service)
		require.NoError(t, err)
		assert.NotEqual(t, before, after)
	})

	t.Run("content config edit", func(t *testing.T) {
		t.Parallel()
		p := &types.Project{Configs: types.Configs{"app": {Content: "one"}}}
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Configs: []types.ServiceConfigObjConfig{{Source: "app", Target: "/etc/app.conf"}},
		}}

		before, err := ServiceConfigHash(p, service)
		require.NoError(t, err)

		p.Configs["app"] = types.ConfigObjConfig{Content: "two"}
		after, err := ServiceConfigHash(p, service)
		require.NoError(t, err)
		assert.NotEqual(t, before, after)
	})

	t.Run("secret file edit", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "db_pw")
		require.NoError(t, os.WriteFile(path, []byte("one"), 0o600))
		p := &types.Project{Secrets: types.Secrets{"db_pw": {File: path}}}
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Secrets: []types.ServiceSecretConfig{{Source: "db_pw", Target: "db_pw"}},
		}}

		before, err := ServiceConfigHash(p, service)
		require.NoError(t, err)

		require.NoError(t, os.WriteFile(path, []byte("two"), 0o600))
		after, err := ServiceConfigHash(p, service)
		require.NoError(t, err)
		assert.NotEqual(t, before, after)
	})

	t.Run("environment secret value", func(t *testing.T) {
		t.Parallel()
		p := &types.Project{
			Secrets:     types.Secrets{"db_pw": {Environment: "DB_PW"}},
			Environment: map[string]string{"DB_PW": "one"},
		}
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Secrets: []types.ServiceSecretConfig{{Source: "db_pw", Target: "db_pw"}},
		}}

		before, err := ServiceConfigHash(p, service)
		require.NoError(t, err)

		p.Environment["DB_PW"] = "two"
		after, err := ServiceConfigHash(p, service)
		require.NoError(t, err)
		assert.NotEqual(t, before, after)
	})

	t.Run("bind file edit leaves the hash unchanged", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "index.html")
		require.NoError(t, os.WriteFile(path, []byte("one"), 0o644))
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: path, Target: "/www"}},
		}}

		before, err := ServiceConfigHash(&types.Project{}, service)
		require.NoError(t, err)
		assert.Regexp(t, `^v1:[0-9a-f]{64}$`, before)

		require.NoError(t, os.WriteFile(path, []byte("two"), 0o644))
		after, err := ServiceConfigHash(&types.Project{}, service)
		require.NoError(t, err)
		assert.Equal(t, before, after)
	})

	t.Run("missing source errors", func(t *testing.T) {
		t.Parallel()
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Configs: []types.ServiceConfigObjConfig{{Source: "missing"}},
		}}
		_, err := ServiceConfigHash(&types.Project{}, service)
		require.Error(t, err)
	})

	t.Run("unreadable secret file errors", func(t *testing.T) {
		t.Parallel()
		p := &types.Project{Secrets: types.Secrets{"db_pw": {File: filepath.Join(t.TempDir(), "nope")}}}
		service := types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Secrets: []types.ServiceSecretConfig{{Source: "db_pw"}},
		}}
		_, err := ServiceConfigHash(p, service)
		require.Error(t, err)
	})
}

func TestServiceConfigHashWorkingDir(t *testing.T) {
	t.Parallel()

	serviceAt := func(source string) types.ServiceConfig {
		return types.ServiceConfig{Name: "web", ContainerSpec: types.ContainerSpec{
			Image:   "docker.io/nginx:alpine",
			Volumes: []types.ServiceVolumeConfig{{Type: "bind", Source: source, Target: "/www"}},
		}}
	}
	hashAt := func(t *testing.T, wd, source string) string {
		t.Helper()
		hash, err := ServiceConfigHash(&types.Project{WorkingDir: wd}, serviceAt(source))
		require.NoError(t, err)
		return hash
	}

	t.Run("moving the project directory keeps the hash", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, hashAt(t, "/a/proj", "/a/proj/html"), hashAt(t, "/b/proj", "/b/proj/html"))
	})

	t.Run("a different relative layout differs", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, hashAt(t, "/a/proj", "/a/proj/html"), hashAt(t, "/a/proj", "/a/proj/other"))
	})

	t.Run("a sibling directory sharing the prefix is not stripped", func(t *testing.T) {
		t.Parallel()
		// Under wd /a/proj the source /a/proj2/html lies outside the project
		// and stays absolute; under wd /a/proj2 it is ./html.
		assert.NotEqual(t, hashAt(t, "/a/proj", "/a/proj2/html"), hashAt(t, "/a/proj2", "/a/proj2/html"))
	})

	t.Run("paths outside the project directory still count", func(t *testing.T) {
		t.Parallel()
		assert.NotEqual(t, hashAt(t, "/a/proj", "/etc/one"), hashAt(t, "/a/proj", "/etc/two"))
	})
}

func hashTestHook() types.PreStartHook {
	value := "init"

	return types.PreStartHook{
		ContainerSpec: types.ContainerSpec{
			Image:      "docker.io/alpine:edge",
			Command:    types.ShellCommand{"sh", "-c", "id"},
			User:       "root:wheel",
			WorkingDir: "/app",
			Environment: types.MappingWithEquals{
				"FOO": &value,
			},
		},
	}
}

func TestPreStartConfigHash(t *testing.T) {
	t.Parallel()

	base, err := preStartConfigHash(hashTestHook(), "")
	require.NoError(t, err)
	assert.Regexp(t, `^v1:[0-9a-f]{64}$`, base)

	t.Run("stable", func(t *testing.T) {
		t.Parallel()

		again, err := preStartConfigHash(hashTestHook(), "")
		require.NoError(t, err)
		assert.Equal(t, base, again)
	})

	t.Run("changes", func(t *testing.T) {
		t.Parallel()

		tests := map[string]func(*types.PreStartHook){
			"user":       func(h *types.PreStartHook) { h.User = "0" },
			"command":    func(h *types.PreStartHook) { h.Command = types.ShellCommand{"sh", "-c", "true"} },
			"image":      func(h *types.PreStartHook) { h.Image = "docker.io/busybox:latest" },
			"privileged": func(h *types.PreStartHook) { h.Privileged = true },
			"working_dir": func(h *types.PreStartHook) {
				h.WorkingDir = "/srv"
			},
			"per_replica": func(h *types.PreStartHook) { h.PerReplica = true },
			"environment": func(h *types.PreStartHook) {
				other := "x"
				h.Environment["FOO"] = &other
			},
		}

		for name, mutate := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()

				hook := hashTestHook()
				mutate(&hook)

				hash, err := preStartConfigHash(hook, "")
				require.NoError(t, err)
				assert.NotEqual(t, base, hash)
			})
		}
	})

	t.Run("working directory", func(t *testing.T) {
		t.Parallel()
		hook := hashTestHook()
		hook.Volumes = []types.ServiceVolumeConfig{{Type: "bind", Source: "/a/proj/html", Target: "/www"}}

		a, err := preStartConfigHash(hook, "/a/proj")
		require.NoError(t, err)

		hook.Volumes[0].Source = "/b/proj/html"
		b, err := preStartConfigHash(hook, "/b/proj")
		require.NoError(t, err)
		assert.Equal(t, a, b)
	})
}
