package shared

// StoragePoolDetect is the --storage-pool flag value meaning auto-detect the
// pool from the server's default profile or first available pool.
const StoragePoolDetect = "detect"

// Those define extensions that came with a specific release.
const (
	Incus72Extension = "oci_network_config"
	Incus73Extension = "instance_port_forward"
	Incus75Extension = "gpu_physical_clique"
	Incus76Extension = "certificate_ca_trust"
)
