package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/internal/testlib"
)

// TestE2EUnsupported pins that what is not supported warns and exits 0.
func TestE2EUnsupported(t *testing.T) {
	t.Parallel()
	testlib.SkipE2E(t)

	dir := testlib.WriteTempFiles(t, map[string]string{"compose.yaml": `services:
  web:
    image: docker.io/library/busybox:glibc
    command: ["sleep", "${SECONDS_VAR:-1}"]
`})
	compose := filepath.Join(dir, "compose.yaml")

	for _, tt := range []struct {
		args   []string
		stdout string
		stderr string
	}{
		{args: []string{"wait", "--down-project", "web"}, stderr: `Warning: "wait" is not supported; nothing was done`},
		{args: []string{"build", "--check"}, stderr: "Warning: --check is not supported; nothing was done"},
		{args: []string{"config", "--services", "--lock-image-digests"}, stdout: "web\n", stderr: "Warning: --lock-image-digests is not supported and will be ignored"},
		{args: []string{"--compatibility", "config", "--services"}, stdout: "web\n", stderr: "Warning: --compatibility is not supported and will be ignored"},
	} {
		stdout, stderr, err := testlib.RunComposeStderr(t.Context(), t, t.Name(), "", nil, append([]string{"-f", compose}, tt.args...)...)
		require.NoError(t, err, tt.args)
		assert.Contains(t, stdout, tt.stdout, tt.args)
		assert.Contains(t, stderr, tt.stderr, tt.args)
	}
}
