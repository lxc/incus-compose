package project

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"slices"

	"github.com/compose-spec/compose-go/v2/types"
	"go.yaml.in/yaml/v4"

	"github.com/lxc/incus-compose/client"
)

// ServiceConfigHash returns the hash of what a service's instance is created from, config and secret contents included.
func ServiceConfigHash(p *types.Project, service types.ServiceConfig) (string, error) {
	secrets, err := instanceSecrets(p, service)
	if err != nil {
		return "", err
	}
	configs, err := instanceConfigs(p, service)
	if err != nil {
		return "", err
	}
	return serviceHash(service, slices.Concat(secrets, configs))
}

// serviceHash hashes what a service's instance is created from: the service
// YAML plus the contents of its resolved config and secret files. Services
// without configs or secrets keep their exact v1 hash, so upgrading recreates
// nothing there.
func serviceHash(service types.ServiceConfig, files []client.InstanceFile) (string, error) {
	// Changing these does not change the instance itself.
	service.Build = nil
	service.PullPolicy = ""
	service.Scale = nil
	service.DependsOn = nil
	service.Profiles = nil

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

// preStartConfigHash returns the hash of what a pre_start runner is created
// from. The hook carries the whole specification, the service's own container
// attributes included, since the loader materializes the inheritance.
func preStartConfigHash(hook types.PreStartHook) (string, error) {
	out, err := yaml.Marshal(hook)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256(out)

	return "v1:" + hex.EncodeToString(sum[:]), nil
}
