package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/schema"
	"github.com/compose-spec/compose-go/v2/tree"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// writeCompose writes a compose file to a temporary directory and returns its
// path.
func writeCompose(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "compose.yaml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

// loadWithWarnings loads a compose file and collects unused-attribute findings.
func loadWithWarnings(t *testing.T, composePath string) []loader.UnsupportedAttribute {
	t.Helper()
	var findings []loader.UnsupportedAttribute
	_, err := New().Load(
		t.Context(),
		LoadFiles([]string{composePath}),
		LoadWarningFunc(func(f []loader.UnsupportedAttribute) {
			findings = f
		}),
	)
	require.NoError(t, err)
	return findings
}

func findingPaths(findings []loader.UnsupportedAttribute) []string {
	paths := make([]string, len(findings))
	for i, f := range findings {
		paths[i] = string(f.Path)
	}
	return paths
}

func TestUnusedAttributes_KnownUnused(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    dns_opt:
      - ndots:2
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	assert.Contains(t, paths, "services.web.dns_opt")
}

func TestUnusedAttributes_FullySupportedSilent(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    command: ["nginx"]
    environment:
      FOO: bar
    ports:
      - target: 80
        published: "8080"
    deploy:
      replicas: 2
      resources:
        limits:
          cpus: "1"
          memory: 512M
`)
	findings := loadWithWarnings(t, path)
	assert.Empty(t, findings, "fully supported file should produce no findings")
}

func TestUnusedAttributes_DevelopWatchSupported(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    develop:
      watch:
        - path: .
          action: sync+exec
          target: /app
          include: ["*.go"]
          ignore: ["vendor/"]
          initial_sync: true
          exec:
            command: ["app", "reload"]
            user: "1000"
            privileged: true
            working_dir: /app
            environment:
              RELOAD: "1"
`)
	findings := loadWithWarnings(t, path)
	assert.Empty(t, findings)
}

func TestUnusedAttributes_RemovedParentReportedOnce(t *testing.T) {
	t.Parallel()

	// blkio_config has many children in the schema; the parent should be
	// reported once, not once per child.
	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    blkio_config:
      weight: 500
      device_read_bps:
        - path: /dev/sda
          rate: 1mb
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	count := 0
	for _, p := range paths {
		if p == "services.web.blkio_config" || len(p) > len("services.web.blkio_config") && p[:len("services.web.blkio_config")] == "services.web.blkio_config" {
			count++
		}
	}
	assert.Equal(t, 1, count, "blkio_config should be reported exactly once, got %v", paths)
	assert.Contains(t, paths, "services.web.blkio_config")
}

func TestUnusedAttributes_ValuePredicate(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    depends_on:
      db:
        condition: service_completed_successfully
      cache:
        condition: service_healthy
  db:
    image: docker.io/postgres:alpine
  cache:
    image: docker.io/redis:alpine
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	assert.NotContains(t, paths, "services.web.depends_on.db.condition")
	assert.NotContains(t, paths, "services.web.depends_on.cache.condition")
}

func TestUnusedAttributes_PullPolicy(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  built:
    build: .
    pull_policy: build
  always:
    image: docker.io/nginx:alpine
    pull_policy: always
  never:
    image: docker.io/nginx:alpine
    pull_policy: never
  missing:
    image: docker.io/nginx:alpine
    pull_policy: missing
  if_not_present:
    image: docker.io/nginx:alpine
    pull_policy: if_not_present
  refresh:
    image: docker.io/nginx:alpine
    pull_policy: refresh
  daily:
    image: docker.io/nginx:alpine
    pull_policy: daily
  every:
    image: docker.io/nginx:alpine
    pull_policy: every_12h
`)
	assert.ElementsMatch(t, []string{"services.daily.pull_policy", "services.every.pull_policy"},
		findingPaths(loadWithWarnings(t, path)))
}

func TestUnusedAttributes_XExtensionsSilent(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    x-incus:
      limits.cpu: "2"
    x-custom-extension:
      foo: bar
`)
	findings := loadWithWarnings(t, path)
	assert.Empty(t, findings, "x-* extensions should never be reported")
}

func TestUnusedAttributes_NoWarningFuncSilent(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    dns_opt:
      - ndots:2
`)
	// Without LoadWarningFunc, detection is disabled and Load succeeds.
	_, err := New().Load(t.Context(), LoadFiles([]string{path}))
	require.NoError(t, err)
}

func TestUnusedAttributes_SupportedPathsExistInSchema(t *testing.T) {
	t.Parallel()

	all := schema.AttributePaths()
	allSet := make(map[tree.Path]bool, len(all))
	for _, p := range all {
		allSet[p] = true
	}

	for _, pattern := range supportedAttributePaths {
		// A pattern is valid if at least one schema path matches it.
		found := false
		for _, p := range all {
			if p.Matches(pattern) {
				found = true
				break
			}
		}
		assert.True(t, found, "supported pattern %s matches no schema path", pattern)
	}
}

func TestUnusedAttributes_AllowlistSubsetOfSchema(t *testing.T) {
	t.Parallel()

	all := schema.AttributePaths()
	allSet := make(map[tree.Path]bool, len(all))
	for _, p := range all {
		allSet[p] = true
	}

	allowlist := unusedAttributesAllowlist()
	for _, p := range allowlist {
		assert.True(t, allSet[p], "allowlist path %s not in schema.AttributePaths()", p)
	}
}

func TestUnusedAttributes_DeployRollbackConfig(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    deploy:
      rollback_config:
        parallelism: 1
        delay: 5s
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	assert.Contains(t, paths, "services.web.deploy.rollback_config")
	// Children should not be separately reported.
	assert.NotContains(t, paths, "services.web.deploy.rollback_config.parallelism")
	assert.NotContains(t, paths, "services.web.deploy.rollback_config.delay")
}

func TestUnusedAttributes_DeployReservations(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
    deploy:
      resources:
        reservations:
          cpus: "0.5"
          memory: 256M
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	assert.Contains(t, paths, "services.web.deploy.resources.reservations")
}

func TestUnusedAttributes_TopLevelUnsupported(t *testing.T) {
	t.Parallel()

	path := writeCompose(t, `
services:
  web:
    image: docker.io/nginx:alpine
networks:
  frontend:
    driver: bridge
    driver_opts:
      foo: bar
    attachable: true
volumes:
  data:
    driver: local
    driver_opts:
      type: nfs
    labels:
      foo: bar
secrets:
  mysecret:
    file: ./secret.txt
    labels:
      foo: bar
    template_driver: golang
configs:
  myconfig:
    file: ./config.txt
    labels:
      foo: bar
    template_driver: golang
`)
	findings := loadWithWarnings(t, path)
	paths := findingPaths(findings)
	assert.Contains(t, paths, "networks.frontend.driver_opts")
	assert.Contains(t, paths, "networks.frontend.attachable")
	assert.Contains(t, paths, "volumes.data.driver_opts")
	assert.Contains(t, paths, "volumes.data.labels")
	assert.Contains(t, paths, "secrets.mysecret.labels")
	assert.Contains(t, paths, "secrets.mysecret.template_driver")
	assert.Contains(t, paths, "configs.myconfig.labels")
	assert.Contains(t, paths, "configs.myconfig.template_driver")
	// Supported top-level fields should not be reported.
	assert.NotContains(t, paths, "networks.frontend.driver")
	assert.NotContains(t, paths, "volumes.data.driver")
	assert.NotContains(t, paths, "secrets.mysecret.file")
	assert.NotContains(t, paths, "configs.myconfig.file")
}
