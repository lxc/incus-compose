package project

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v4"

	"github.com/lxc/incus-compose/client"
)

// ServiceConfigHash returns the hash of what a service's instance is created from, config and secret contents included.
func ServiceConfigHash(p *types.Project, service types.ServiceConfig) (string, error) {
	if len(jobDependents(p.Services, service.Name)) > 0 {
		service = jobService(service)
	}

	secrets, err := instanceSecrets(p, service)
	if err != nil {
		return "", err
	}
	configs, err := instanceConfigs(p, service)
	if err != nil {
		return "", err
	}
	return serviceHash(service, slices.Concat(secrets, configs), p.WorkingDir)
}

// serviceHash hashes what a service's instance is created from: the service
// YAML plus the contents of its resolved config and secret files. Services
// without configs or secrets keep their exact v1 hash, so upgrading recreates
// nothing there.
func serviceHash(service types.ServiceConfig, files []client.InstanceFile, wd string) (string, error) {
	// Changing these does not change the instance itself.
	service.Build = nil
	service.PullPolicy = ""
	service.Scale = nil
	service.DependsOn = nil
	service.Profiles = nil
	service.Develop = nil

	// The pointer is shared with the project's service, so clear a copy.
	if service.Deploy != nil {
		deploy := *service.Deploy
		deploy.Replicas = nil
		deploy.UpdateConfig = nil
		deploy.RollbackConfig = nil
		service.Deploy = &deploy

		if reflect.ValueOf(deploy).IsZero() {
			service.Deploy = nil
		}
	}

	// YAML, not JSON: compose-go tags Extensions json:"-", which would drop
	// every x-incus and x-incus-compose block.
	out, err := yaml.Marshal(service)
	if err != nil {
		return "", err
	}
	out = stripWorkingDir(out, wd)

	// Each file folds in as its fixed-size content hash, so consecutive files
	// cannot blur into each other.
	h := sha256.New()
	h.Write(out)
	for _, f := range files {
		sum, err := f.Hash()
		if err != nil {
			return "", err
		}
		h.Write([]byte(sum))
	}
	if len(files) == 0 {
		// Bump the prefix only when the canonical form changes.
		return "v1:" + hex.EncodeToString(h.Sum(nil)), nil
	}
	return "v2:" + hex.EncodeToString(h.Sum(nil)), nil
}

// stripWorkingDir replaces every occurrence of the project working directory
// in b with ".", so the hash does not depend on where the project lives.
// Only occurrences at a path boundary match, so a sibling directory sharing
// the prefix is left alone.
func stripWorkingDir(b []byte, wd string) []byte {
	wd = filepath.Clean(wd)
	if wd == "." || strings.HasSuffix(wd, string(filepath.Separator)) {
		return b
	}
	re := regexp.MustCompile(regexp.QuoteMeta(wd) + `([/\\:\s"']|$)`)
	return re.ReplaceAll(b, []byte(".$1"))
}

// preStartConfigHash returns the hash of what a pre_start runner is created
// from. The hook carries the whole specification, the service's own container
// attributes included, since the loader materializes the inheritance.
func preStartConfigHash(hook types.PreStartHook, wd string) (string, error) {
	out, err := yaml.Marshal(hook)
	if err != nil {
		return "", err
	}
	out = stripWorkingDir(out, wd)

	sum := sha256.Sum256(out)

	return "v1:" + hex.EncodeToString(sum[:]), nil
}
