package project

import (
	"sync"

	"github.com/compose-spec/compose-go/v2/loader"
	"github.com/compose-spec/compose-go/v2/schema"
	"github.com/compose-spec/compose-go/v2/tree"
	"github.com/compose-spec/compose-go/v2/types"
)

// supportedAttributePaths lists every compose-spec attribute path incus-compose
// honors, as tree.Path patterns. The allowlist handed to compose-go's
// loader.WithSupportedAttributes is built by keeping only the schema-declared
// paths that match one of these patterns; anything else is reported as unused.
//
// This is fail-closed: an attribute the compose spec gains later matches no
// pattern here and is reported until deliberately added.
//
// Paths use tree.Path wildcards: "*" matches any map key (service name,
// dependency name, label key), "[]" matches any list item.
var supportedAttributePaths = []tree.Path{
	// Top-level project attributes.
	tree.NewPath("name"),

	// Top-level networks: driver, external, internal, ipam, name.
	// driver_opts, attachable, enable_ipv4, enable_ipv6, labels are not honored.
	tree.NewPath("networks", "*"),
	tree.NewPath("networks", "*", "driver"),
	tree.NewPath("networks", "*", "external"),
	tree.NewPath("networks", "*", "external", "name"),
	tree.NewPath("networks", "*", "internal"),
	tree.NewPath("networks", "*", "ipam"),
	tree.NewPath("networks", "*", "ipam", "config"),
	tree.NewPath("networks", "*", "ipam", "config", "[]", "subnet"),
	tree.NewPath("networks", "*", "ipam", "config", "[]", "ip_range"),
	tree.NewPath("networks", "*", "ipam", "config", "[]", "gateway"),
	tree.NewPath("networks", "*", "ipam", "config", "[]", "aux_addresses"),
	tree.NewPath("networks", "*", "ipam", "config", "[]", "aux_addresses", "*"),
	tree.NewPath("networks", "*", "ipam", "driver"),
	tree.NewPath("networks", "*", "ipam", "options"),
	tree.NewPath("networks", "*", "ipam", "options", "*"),
	tree.NewPath("networks", "*", "name"),

	// Top-level volumes: driver, external, name.
	// driver_opts and labels are not honored.
	tree.NewPath("volumes", "*"),
	tree.NewPath("volumes", "*", "driver"),
	tree.NewPath("volumes", "*", "external"),
	tree.NewPath("volumes", "*", "external", "name"),
	tree.NewPath("volumes", "*", "name"),

	// Top-level secrets: file, environment, name.
	// external, labels, driver, driver_opts, template_driver are not honored.
	tree.NewPath("secrets", "*"),
	tree.NewPath("secrets", "*", "file"),
	tree.NewPath("secrets", "*", "environment"),
	tree.NewPath("secrets", "*", "name"),

	// Top-level configs: file, content, environment, name.
	// external, labels, driver, driver_opts, template_driver are not honored.
	tree.NewPath("configs", "*"),
	tree.NewPath("configs", "*", "file"),
	tree.NewPath("configs", "*", "content"),
	tree.NewPath("configs", "*", "environment"),
	tree.NewPath("configs", "*", "name"),

	// Service-level scalar attributes. hostname, read_only, scale,
	// stop_grace_period, stop_signal are not honored, nor are the timed
	// values of pull_policy, see valueConditionalAttributes.
	// env_file and label_file are resolved by compose-go into environment
	// and labels before incus-compose sees the typed model.
	tree.NewPath("services", "*", "command"),
	tree.NewPath("services", "*", "container_name"),
	tree.NewPath("services", "*", "cpus"),
	tree.NewPath("services", "*", "dns"),
	tree.NewPath("services", "*", "dns_search"),
	tree.NewPath("services", "*", "domainname"),
	tree.NewPath("services", "*", "entrypoint"),
	tree.NewPath("services", "*", "env_file"),
	tree.NewPath("services", "*", "env_file", "[]", "path"),
	tree.NewPath("services", "*", "env_file", "[]", "required"),
	tree.NewPath("services", "*", "env_file", "[]", "format"),
	tree.NewPath("services", "*", "environment"),
	tree.NewPath("services", "*", "environment", "*"),
	tree.NewPath("services", "*", "group_add"),
	tree.NewPath("services", "*", "image"),
	tree.NewPath("services", "*", "labels"),
	tree.NewPath("services", "*", "labels", "*"),
	tree.NewPath("services", "*", "label_file"),
	tree.NewPath("services", "*", "mac_address"),
	tree.NewPath("services", "*", "mem_limit"),
	tree.NewPath("services", "*", "network_mode"),
	tree.NewPath("services", "*", "platform"),
	tree.NewPath("services", "*", "privileged"),
	tree.NewPath("services", "*", "profiles"),
	tree.NewPath("services", "*", "pull_policy"),
	tree.NewPath("services", "*", "restart"),
	tree.NewPath("services", "*", "shm_size"),
	tree.NewPath("services", "*", "sysctls"),
	tree.NewPath("services", "*", "sysctls", "*"),
	tree.NewPath("services", "*", "tmpfs"),
	tree.NewPath("services", "*", "user"),
	tree.NewPath("services", "*", "working_dir"),

	// build: context, dockerfile, dockerfile_inline, target, no_cache, pull,
	// args, platforms. Read by instanceImage and the client builder.
	// additional_contexts, cache_from, cache_to, entitlements, extra_hosts,
	// isolation, labels, network, no_cache_filter, privileged, provenance,
	// sbom, secrets, shm_size, ssh, tags, ulimits are not honored.
	tree.NewPath("services", "*", "build"),
	tree.NewPath("services", "*", "build", "context"),
	tree.NewPath("services", "*", "build", "dockerfile"),
	tree.NewPath("services", "*", "build", "dockerfile_inline"),
	tree.NewPath("services", "*", "build", "target"),
	tree.NewPath("services", "*", "build", "no_cache"),
	tree.NewPath("services", "*", "build", "pull"),
	tree.NewPath("services", "*", "build", "args"),
	tree.NewPath("services", "*", "build", "args", "*"),
	tree.NewPath("services", "*", "build", "platforms"),

	// depends_on: ordering and service_healthy condition.
	// required defaults to true (a no-op matching incus-compose behavior);
	// restart is not honored.
	tree.NewPath("services", "*", "depends_on"),
	tree.NewPath("services", "*", "depends_on", "*"),
	tree.NewPath("services", "*", "depends_on", "*", "condition"),
	tree.NewPath("services", "*", "depends_on", "*", "required"),

	// develop.watch: all trigger fields and service hook options are honored by
	// the watch command.
	tree.NewPath("services", "*", "develop"),
	tree.NewPath("services", "*", "develop", "watch"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "path"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "action"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "target"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "include"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "ignore"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "initial_sync"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "command"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "user"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "privileged"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "working_dir"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "environment"),
	tree.NewPath("services", "*", "develop", "watch", "[]", "exec", "environment", "*"),

	// deploy: mode, replicas, placement, resources.limits (cpus, memory),
	// restart_policy.condition, update_config (parallelism, delay,
	// failure_action, order).
	// labels, endpoint_mode, rollback_config, resources.reservations,
	// resources.limits.pids, update_config.monitor, update_config.max_failure_ratio,
	// restart_policy.delay, restart_policy.max_attempts, restart_policy.window
	// are not honored.
	tree.NewPath("services", "*", "deploy"),
	tree.NewPath("services", "*", "deploy", "mode"),
	tree.NewPath("services", "*", "deploy", "replicas"),
	tree.NewPath("services", "*", "deploy", "placement"),
	tree.NewPath("services", "*", "deploy", "placement", "constraints"),
	tree.NewPath("services", "*", "deploy", "placement", "max_replicas_per_node"),
	tree.NewPath("services", "*", "deploy", "placement", "preferences"),
	tree.NewPath("services", "*", "deploy", "placement", "preferences", "[]", "spread"),
	tree.NewPath("services", "*", "deploy", "resources"),
	tree.NewPath("services", "*", "deploy", "resources", "limits"),
	tree.NewPath("services", "*", "deploy", "resources", "limits", "cpus"),
	tree.NewPath("services", "*", "deploy", "resources", "limits", "memory"),
	tree.NewPath("services", "*", "deploy", "restart_policy"),
	tree.NewPath("services", "*", "deploy", "restart_policy", "condition"),
	tree.NewPath("services", "*", "deploy", "update_config"),
	tree.NewPath("services", "*", "deploy", "update_config", "parallelism"),
	tree.NewPath("services", "*", "deploy", "update_config", "delay"),
	tree.NewPath("services", "*", "deploy", "update_config", "failure_action"),
	tree.NewPath("services", "*", "deploy", "update_config", "order"),

	// healthcheck: all fields are honored.
	tree.NewPath("services", "*", "healthcheck"),
	tree.NewPath("services", "*", "healthcheck", "test"),
	tree.NewPath("services", "*", "healthcheck", "timeout"),
	tree.NewPath("services", "*", "healthcheck", "interval"),
	tree.NewPath("services", "*", "healthcheck", "retries"),
	tree.NewPath("services", "*", "healthcheck", "start_period"),
	tree.NewPath("services", "*", "healthcheck", "start_interval"),
	tree.NewPath("services", "*", "healthcheck", "disable"),

	// ports: target, published, protocol, host_ip.
	// mode defaults to "ingress" (a no-op outside Swarm); name, app_protocol
	// are not honored.
	tree.NewPath("services", "*", "ports"),
	tree.NewPath("services", "*", "ports", "[]", "target"),
	tree.NewPath("services", "*", "ports", "[]", "published"),
	tree.NewPath("services", "*", "ports", "[]", "protocol"),
	tree.NewPath("services", "*", "ports", "[]", "host_ip"),
	tree.NewPath("services", "*", "ports", "[]", "mode"),

	// Service networks: aliases, ipv4_address, ipv6_address, mac_address,
	// priority, interface_name, gw_priority, link_local_ips,
	// use_service_name_alias.
	// driver_opts is not honored.
	tree.NewPath("services", "*", "networks"),
	tree.NewPath("services", "*", "networks", "*"),
	tree.NewPath("services", "*", "networks", "*", "aliases"),
	tree.NewPath("services", "*", "networks", "*", "ipv4_address"),
	tree.NewPath("services", "*", "networks", "*", "ipv6_address"),
	tree.NewPath("services", "*", "networks", "*", "mac_address"),
	tree.NewPath("services", "*", "networks", "*", "priority"),
	tree.NewPath("services", "*", "networks", "*", "interface_name"),
	tree.NewPath("services", "*", "networks", "*", "gw_priority"),
	tree.NewPath("services", "*", "networks", "*", "link_local_ips"),
	tree.NewPath("services", "*", "networks", "*", "use_service_name_alias"),

	// volumes: type, source, target, read_only, bind, tmpfs (size), volume.
	// bind.create_host_path defaults to true (a no-op matching incus-compose
	// behavior); consistency, bind.propagation, bind.recursive, bind.selinux,
	// volume.labels, volume.nocopy, volume.subpath, tmpfs.mode,
	// image, image.subpath are not honored.
	tree.NewPath("services", "*", "volumes"),
	tree.NewPath("services", "*", "volumes", "[]", "type"),
	tree.NewPath("services", "*", "volumes", "[]", "source"),
	tree.NewPath("services", "*", "volumes", "[]", "target"),
	tree.NewPath("services", "*", "volumes", "[]", "read_only"),
	tree.NewPath("services", "*", "volumes", "[]", "bind"),
	tree.NewPath("services", "*", "volumes", "[]", "bind", "create_host_path"),
	tree.NewPath("services", "*", "volumes", "[]", "tmpfs"),
	tree.NewPath("services", "*", "volumes", "[]", "tmpfs", "size"),
	tree.NewPath("services", "*", "volumes", "[]", "volume"),

	// secrets: source, target, uid, gid, mode.
	tree.NewPath("services", "*", "secrets"),
	tree.NewPath("services", "*", "secrets", "[]", "source"),
	tree.NewPath("services", "*", "secrets", "[]", "target"),
	tree.NewPath("services", "*", "secrets", "[]", "uid"),
	tree.NewPath("services", "*", "secrets", "[]", "gid"),
	tree.NewPath("services", "*", "secrets", "[]", "mode"),

	// configs: source, target, uid, gid, mode.
	tree.NewPath("services", "*", "configs"),
	tree.NewPath("services", "*", "configs", "[]", "source"),
	tree.NewPath("services", "*", "configs", "[]", "target"),
	tree.NewPath("services", "*", "configs", "[]", "uid"),
	tree.NewPath("services", "*", "configs", "[]", "gid"),
	tree.NewPath("services", "*", "configs", "[]", "mode"),

	// pre_start hooks: command, entrypoint, environment, image, per_replica,
	// privileged, user, working_dir. The full ContainerSpec is embedded in the
	// schema but only these fields are read.
	tree.NewPath("services", "*", "pre_start"),
	tree.NewPath("services", "*", "pre_start", "[]", "command"),
	tree.NewPath("services", "*", "pre_start", "[]", "entrypoint"),
	tree.NewPath("services", "*", "pre_start", "[]", "environment"),
	tree.NewPath("services", "*", "pre_start", "[]", "environment", "*"),
	tree.NewPath("services", "*", "pre_start", "[]", "image"),
	tree.NewPath("services", "*", "pre_start", "[]", "per_replica"),
	tree.NewPath("services", "*", "pre_start", "[]", "privileged"),
	tree.NewPath("services", "*", "pre_start", "[]", "user"),
	tree.NewPath("services", "*", "pre_start", "[]", "working_dir"),

	// post_start hooks: command, environment, privileged, user, working_dir.
	tree.NewPath("services", "*", "post_start"),
	tree.NewPath("services", "*", "post_start", "[]", "command"),
	tree.NewPath("services", "*", "post_start", "[]", "environment"),
	tree.NewPath("services", "*", "post_start", "[]", "environment", "*"),
	tree.NewPath("services", "*", "post_start", "[]", "privileged"),
	tree.NewPath("services", "*", "post_start", "[]", "user"),
	tree.NewPath("services", "*", "post_start", "[]", "working_dir"),

	// pre_stop hooks: command, environment, privileged, user, working_dir.
	tree.NewPath("services", "*", "pre_stop"),
	tree.NewPath("services", "*", "pre_stop", "[]", "command"),
	tree.NewPath("services", "*", "pre_stop", "[]", "environment"),
	tree.NewPath("services", "*", "pre_stop", "[]", "environment", "*"),
	tree.NewPath("services", "*", "pre_stop", "[]", "privileged"),
	tree.NewPath("services", "*", "pre_stop", "[]", "user"),
	tree.NewPath("services", "*", "pre_stop", "[]", "working_dir"),
}

// valueConditionalAttributes lists checks that need a value predicate, not
// mere presence. These are attributes where some values are supported and
// others are not; presence alone would fire on supported values too.
var valueConditionalAttributes = []loader.UnsupportedAttributePattern{
	// depends_on condition: anything but the three of the compose spec.
	{
		Path: tree.NewPath("services", "*", "depends_on", "*", "condition"),
		Detect: func(value any) bool {
			s, _ := value.(string)
			return s != "" && s != "service_started" && s != "service_healthy" && s != "service_completed_successfully"
		},
	},
	// pull_policy: anything but the timed ones, daily, weekly and every_*.
	{
		Path: tree.NewPath("services", "*", "pull_policy"),
		Detect: func(value any) bool {
			s, _ := value.(string)
			switch s {
			case "", types.PullPolicyAlways, types.PullPolicyNever, types.PullPolicyMissing,
				types.PullPolicyIfNotPresent, types.PullPolicyRefresh, types.PullPolicyBuild:
				return false
			}

			return true
		},
	},
}

// unusedAttributesAllowlist returns the subset of schema.AttributePaths that
// incus-compose honors: every schema-declared path matching one of
// supportedAttributePaths. Computed lazily since schema.AttributePaths parses
// the embedded JSON schema on first call.
var unusedAttributesAllowlist = sync.OnceValue(buildUnusedAttributesAllowlist)

func buildUnusedAttributesAllowlist() []tree.Path {
	all := schema.AttributePaths()
	supported := make([]tree.Path, 0, len(all))
	for _, path := range all {
		for _, pattern := range supportedAttributePaths {
			if path.Matches(pattern) {
				supported = append(supported, path)
				break
			}
		}
	}
	return supported
}

// unusedAttributesLoadOption returns a cli.ProjectOptionsFn that registers
// unused-attribute detection with the compose-go loader. The report callback
// is invoked once after loading with every finding.
func unusedAttributesLoadOption(report func([]loader.UnsupportedAttribute)) func(*loader.Options) {
	return func(opts *loader.Options) {
		loader.WithUnsupportedAttributesCheck(valueConditionalAttributes, report)(opts)
		loader.WithSupportedAttributes(unusedAttributesAllowlist(), nil)(opts)
	}
}
