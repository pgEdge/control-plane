package config

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/rs/zerolog"

	"github.com/pgEdge/control-plane/server/internal/ds"
	"github.com/pgEdge/control-plane/server/internal/utils"
)

func validateRequiredID(name, value string) error {
	if value == "" {
		return fmt.Errorf("%s cannot be empty", name)
	}
	if err := utils.ValidateID(value); err != nil {
		return fmt.Errorf("%s invalid. %w", name, err)
	}
	return nil
}

func validateOptionalID(name, value string) error {
	if value == "" {
		return nil
	}
	if err := utils.ValidateID(value); err != nil {
		return fmt.Errorf("%s invalid. %w", name, err)
	}
	return nil
}

type Logging struct {
	Level           string            `koanf:"level" json:"level,omitempty"`
	Pretty          bool              `koanf:"pretty" json:"pretty,omitempty"`
	ComponentLevels map[string]string `koanf:"component_levels" json:"component_levels,omitempty"`
}

func (l Logging) validate() []error {
	var errs []error
	if _, err := zerolog.ParseLevel(l.Level); err != nil {
		errs = append(errs, fmt.Errorf("log_level: invalid log level %q: %w", l.Level, err))
	}
	return errs
}

var loggingDefault = Logging{
	Level: "info",
}

type MQTT struct {
	Enabled   bool   `koanf:"enabled" json:"enabled,omitempty"`
	BrokerURL string `koanf:"broker_url" json:"broker_url,omitempty"`
	Topic     string `koanf:"topic" json:"topic,omitempty"`
	ClientID  string `koanf:"client_id" json:"client_id,omitempty"`
	Username  string `koanf:"username" json:"username,omitempty"`
	Password  string `koanf:"password" json:"password,omitempty"`
}

func (m MQTT) validate() []error {
	if !m.Enabled {
		return nil
	}
	var errs []error
	if m.BrokerURL == "" {
		errs = append(errs, errors.New("broker_url: cannot be empty"))
	}
	if m.Topic == "" {
		errs = append(errs, errors.New("topic: cannot be empty"))
	}
	return errs
}

type DockerSwarm struct {
	ImageRepositoryHost        string `koanf:"image_repository_host" json:"image_repository_host,omitempty"`
	BridgeNetworksCIDR         string `koanf:"bridge_networks_cidr" json:"bridge_networks_cidr,omitempty"`
	BridgeNetworksSubnetBits   int    `koanf:"bridge_networks_subnet_bits" json:"bridge_networks_subnet_bits,omitempty"`
	DatabaseNetworksCIDR       string `koanf:"database_networks_cidr" json:"database_networks_cidr,omitempty"`
	DatabaseNetworksSubnetBits int    `koanf:"database_networks_subnet_bits" json:"database_networks_subnet_bits,omitempty"`
	// ManifestURL is the URL from which the version manifest is fetched.
	// Defaults to the pgEdge CDN URL if not set.
	ManifestURL string `koanf:"manifest_url" json:"manifest_url,omitempty"`
	// ManifestPath points to a local manifest file that bypasses URL fetching
	// entirely. Useful for air-gapped environments or testing.
	ManifestPath string `koanf:"manifest_path" json:"manifest_path,omitempty"`
}

func (d DockerSwarm) validate() []error {
	var errs []error

	if _, err := netip.ParsePrefix(d.BridgeNetworksCIDR); err != nil {
		errs = append(errs, fmt.Errorf("bridge_networks_cidr: %w", err))
	}
	if d.BridgeNetworksSubnetBits < 1 || d.BridgeNetworksSubnetBits > 31 {
		errs = append(errs, fmt.Errorf("bridge_networks_bits: invalid subnet bits %d", d.BridgeNetworksSubnetBits))
	}
	if _, err := netip.ParsePrefix(d.DatabaseNetworksCIDR); err != nil {
		errs = append(errs, fmt.Errorf("database_networks_cidr: %w", err))
	}
	if d.DatabaseNetworksSubnetBits < 1 || d.DatabaseNetworksSubnetBits > 31 {
		errs = append(errs, fmt.Errorf("database_networks_bits: invalid subnet bits %d", d.DatabaseNetworksSubnetBits))
	}
	return errs
}

// DefaultManifestURL is the pgEdge CDN URL used when no manifest_url is configured.
const DefaultManifestURL = "https://downloads.pgedge.com/manifests/release/control-plane/version-manifest.json"

var defaultDockerSwarm = DockerSwarm{
	ImageRepositoryHost: "ghcr.io/pgedge",
	// This combination gives us 256 subnets with 16 addresses each.
	BridgeNetworksCIDR:       "172.128.128.0/20",
	BridgeNetworksSubnetBits: 28,
	// This combination gives us 256 subnets with 64 addresses each.
	DatabaseNetworksCIDR:       "10.128.128.0/18",
	DatabaseNetworksSubnetBits: 26,
	ManifestURL:                DefaultManifestURL,
}

type OSFamily string

func (f OSFamily) String() string {
	return string(f)
}

const (
	OSFamilyUnknown OSFamily = "unknown"
	OSFamilyRedHat  OSFamily = "redhat"
	OSFamilyDebian  OSFamily = "debian"
	OSFamilySUSE    OSFamily = "suse"
)

var knownOSFamilies = ds.NewSet(OSFamilyRedHat, OSFamilyDebian, OSFamilySUSE)

type SystemD struct {
	OSFamily        OSFamily          `koanf:"os_family" json:"os_family,omitempty"`
	InstanceDataDir string            `koanf:"instance_data_dir" json:"instance_data_dir,omitempty"`
	PgBackRestPath  string            `koanf:"pgbackrest_path" json:"pgbackrest_path,omitempty"`
	PatroniPath     string            `koanf:"patroni_path" json:"patroni_path,omitempty"`
	PgBinDirs       map[string]string `koanf:"pg_bin_dirs" json:"pg_bin_dirs,omitzero"`
	PostgRESTPath   string            `koanf:"postgrest_path" json:"postgrest_path,omitempty"`
	MCPPath         string            `koanf:"mcp_path" json:"mcp_path,omitempty"`
	RAGPath         string            `koanf:"rag_path" json:"rag_path,omitempty"`
}

func (s SystemD) validate() []error {
	var errs []error
	if s.PgBackRestPath == "" {
		errs = append(errs, errors.New("pgbackrest_path cannot be empty"))
	}
	if s.PatroniPath == "" {
		errs = append(errs, errors.New("patroni_path cannot be empty"))
	}
	if s.PostgRESTPath != "" && !filepath.IsAbs(s.PostgRESTPath) {
		errs = append(errs, fmt.Errorf("postgrest_path must be an absolute path, got '%s'", s.PostgRESTPath))
	}
	if s.MCPPath != "" && !filepath.IsAbs(s.MCPPath) {
		errs = append(errs, fmt.Errorf("mcp_path must be an absolute path, got '%s'", s.MCPPath))
	}
	if s.RAGPath != "" && !filepath.IsAbs(s.RAGPath) {
		errs = append(errs, fmt.Errorf("rag_path must be an absolute path, got '%s'", s.RAGPath))
	}
	if !knownOSFamilies.Has(s.OSFamily) {
		var families strings.Builder
		for _, family := range knownOSFamilies.ToSortedSlice(cmp.Compare) {
			if families.Len() > 0 {
				families.WriteString(", ")
			}
			families.WriteString(family.String())
		}
		errs = append(errs, fmt.Errorf("os_family cannot be '%s', must be one of: %s", s.OSFamily, &families))
	}
	for _, pgMajor := range slices.Sorted(maps.Keys(s.PgBinDirs)) {
		if _, err := strconv.ParseUint(pgMajor, 10, 64); err != nil {
			errs = append(errs, fmt.Errorf("pg_bin_dirs: key '%s' must be a postgres major version, e.g. '17'", pgMajor))
		}
		if dir := s.PgBinDirs[pgMajor]; !filepath.IsAbs(dir) {
			errs = append(errs, fmt.Errorf("pg_bin_dirs.%s: must be an absolute path, got '%s'", pgMajor, dir))
		}
	}

	return errs
}

func (s SystemD) PgBinDir(pgMajor string) string {
	if dir := s.PgBinDirs[pgMajor]; dir != "" {
		return dir
	}
	switch s.OSFamily {
	case OSFamilyRedHat:
		return fmt.Sprintf("/usr/pgsql-%s/bin", pgMajor)
	case OSFamilySUSE:
		// pgEdge's SUSE packages use the RHEL layout.
		return fmt.Sprintf("/usr/pgsql-%s/bin", pgMajor)
	case OSFamilyDebian:
		return filepath.Join("/usr/lib/postgresql", pgMajor, "bin")
	default:
		// Not reachable as long as validate() is called
		return ""
	}
}

func (s SystemD) InstanceDataBaseDir(pgMajor string) string {
	if s.InstanceDataDir != "" {
		return filepath.Join(s.InstanceDataDir, pgMajor)
	}
	switch s.OSFamily {
	case OSFamilyRedHat:
		return filepath.Join("/var/lib/pgsql", pgMajor)
	case OSFamilySUSE:
		// pgEdge's SUSE packages use the RHEL layout.
		return filepath.Join("/var/lib/pgsql", pgMajor)
	case OSFamilyDebian:
		return filepath.Join("/var/lib/postgresql", pgMajor)
	default:
		// Not reachable as long as validate() is called
		return ""
	}
}

func defaultSystemD() SystemD {
	return SystemD{
		OSFamily:       getOSFamily(),
		PgBackRestPath: "/usr/bin/pgbackrest",
		PatroniPath:    "/usr/bin/patroni",
		PostgRESTPath:  "/usr/bin/postgrest",
		MCPPath:        "/usr/bin/pgedge-postgres-mcp",
		// The pgedge-rag-server2 package installs the 2.x server here, so
		// that it can be installed alongside 1.x, which owns
		// /usr/bin/pgedge-rag-server.
		RAGPath: "/usr/pgedge/rag-server2/bin/pgedge-rag-server",
	}
}

type HTTP struct {
	Enabled    bool   `koanf:"enabled" json:"enabled,omitempty"`
	BindAddr   string `koanf:"bind_addr" json:"bind_addr,omitempty"`
	Port       int    `koanf:"port" json:"port,omitempty"`
	CACert     string `koanf:"ca_cert" json:"ca_cert,omitempty"`
	ServerCert string `koanf:"server_cert" json:"server_cert,omitempty"`
	ServerKey  string `koanf:"server_key" json:"server_key,omitempty"`
	ClientCert string `koanf:"client_cert" json:"client_cert,omitempty"`
	ClientKey  string `koanf:"client_key" json:"client_key,omitempty"`
}

func (h HTTP) validate() []error {
	if !h.Enabled {
		return nil
	}
	var errs []error
	if h.Port == 0 {
		errs = append(errs, errors.New("port cannot be empty"))
	}
	return errs
}

var httpDefault = HTTP{
	Enabled: true,
	Port:    3000,
}

type EtcdServer struct {
	LogLevel        string `koanf:"log_level" json:"log_level,omitempty"`
	PeerPort        int    `koanf:"peer_port" json:"peer_port,omitempty"`
	ClientPort      int    `koanf:"client_port" json:"client_port,omitempty"`
	ForceNewCluster bool   `koanf:"force_new_cluster" json:"force_new_cluster,omitempty"`
}

func (e EtcdServer) validate() []error {
	var errs []error
	if _, err := zerolog.ParseLevel(e.LogLevel); err != nil {
		errs = append(errs, fmt.Errorf("server_log_level: invalid log level %q: %w", e.LogLevel, err))
	}
	return errs
}

var etcdServerDefault = EtcdServer{
	LogLevel:   "fatal",
	PeerPort:   2380,
	ClientPort: 2379,
}

// Persistable returns a copy of s containing only the fields that should be
// written to the generated config. LogLevel is intentionally excluded: it
// must always be resolved fresh from defaults/user config/env, never pinned
// by whatever was in effect when the config was last persisted.
func (s EtcdServer) Persistable() EtcdServer {
	return EtcdServer{
		PeerPort:   s.PeerPort,
		ClientPort: s.ClientPort,
	}
}

type EtcdClient struct {
	LogLevel  string   `koanf:"log_level" json:"log_level,omitempty"`
	Endpoints []string `koanf:"endpoints" json:"endpoints,omitempty"`
}

func (r EtcdClient) validate() []error {
	var errs []error
	if _, err := zerolog.ParseLevel(r.LogLevel); err != nil {
		errs = append(errs, fmt.Errorf("log_level: invalid log level %q: %w", r.LogLevel, err))
	}
	return errs
}

var etcdClientDefault = EtcdClient{
	LogLevel: "fatal",
}

// Persistable returns a copy of c containing only the fields that should be
// written to the generated config (see EtcdServer.Persistable).
func (c EtcdClient) Persistable() EtcdClient {
	return EtcdClient{
		Endpoints: c.Endpoints,
	}
}

type Orchestrator string

const (
	OrchestratorSwarm   Orchestrator = "swarm"
	OrchestratorSystemD Orchestrator = "systemd"
)

type EtcdMode string

const (
	EtcdModeServer EtcdMode = "server"
	EtcdModeClient EtcdMode = "client"
)

type RandomPorts struct {
	Min int `koanf:"min" json:"min,omitempty"`
	Max int `koanf:"max" json:"max,omitempty"`
}

func (r RandomPorts) validate() []error {
	var errs []error
	if r.Min < 1 {
		errs = append(errs, errors.New("min: cannot be less than 1"))
	}
	if r.Max > 65535 {
		errs = append(errs, errors.New("max: cannot be greater than 65535"))
	}
	if r.Max <= r.Min {
		errs = append(errs, errors.New("max: must be greater than min"))
	}
	return errs
}

// We're intentionally using a range that's well below the ephemeral port range
// to reduce the risk of interference from the OS.
var defaultRandomPorts = RandomPorts{
	Min: 5432,
	Max: 15432,
}

type Config struct {
	TenantID                        string       `koanf:"tenant_id" json:"tenant_id,omitempty"`
	HostID                          string       `koanf:"host_id" json:"host_id,omitempty"`
	Orchestrator                    Orchestrator `koanf:"orchestrator" json:"orchestrator,omitempty"`
	DataDir                         string       `koanf:"data_dir" json:"data_dir,omitempty"`
	PeerAddresses                   []string     `koanf:"peer_addresses" json:"peer_addresses,omitempty"`
	ClientAddresses                 []string     `koanf:"client_addresses" json:"client_addresses,omitempty"`
	StopGracePeriodSeconds          int64        `koanf:"stop_grace_period_seconds" json:"stop_grace_period_seconds,omitempty"`
	MQTT                            MQTT         `koanf:"mqtt" json:"mqtt,omitzero"`
	HTTP                            HTTP         `koanf:"http" json:"http,omitzero"`
	Logging                         Logging      `koanf:"logging" json:"logging,omitzero"`
	EtcdMode                        EtcdMode     `koanf:"etcd_mode" json:"etcd_mode,omitempty"`
	EtcdUsername                    string       `koanf:"etcd_username" json:"etcd_username,omitempty"`
	EtcdPassword                    string       `koanf:"etcd_password" json:"etcd_password,omitempty"`
	EtcdKeyRoot                     string       `koanf:"etcd_key_root" json:"etcd_key_root,omitempty"`
	EtcdServer                      EtcdServer   `koanf:"etcd_server" json:"etcd_server,omitzero"`
	EtcdClient                      EtcdClient   `koanf:"etcd_client" json:"etcd_client,omitzero"`
	TraefikEnabled                  bool         `koanf:"traefik_enabled" json:"traefik_enabled,omitempty"`
	VectorEnabled                   bool         `koanf:"vector_enabled" json:"vector_enabled,omitempty"`
	DockerSwarm                     DockerSwarm  `koanf:"docker_swarm" json:"docker_swarm,omitzero"`
	SystemD                         SystemD      `koanf:"systemd" json:"systemd,omitzero"`
	DatabaseOwnerUID                int          `koanf:"database_owner_uid" json:"database_owner_uid,omitempty"`
	DatabaseOwnerGID                int          `koanf:"database_owner_gid" json:"database_owner_gid,omitempty"`
	ProfilingEnabled                bool         `koanf:"profiling_enabled" json:"profiling_enabled,omitempty"`
	RandomPorts                     RandomPorts  `koanf:"random_ports" json:"random_ports,omitzero"`
	DatabasesMonitorIntervalSeconds uint64       `koanf:"databases_monitor_interval_seconds" json:"databases_monitor_interval_seconds,omitempty"`
}

// ClientAddress is a convenience function to return the first client address.
func (c Config) ClientAddress() string {
	if len(c.ClientAddresses) > 0 {
		return c.ClientAddresses[0]
	}
	return ""
}

// PeerAddress is a convenience function to return the first peer address.
func (c Config) PeerAddress() string {
	if len(c.PeerAddresses) > 0 {
		return c.PeerAddresses[0]
	}
	return ""
}

// Addresses returns a sorted, combined list of peer and client addresses.
func (c Config) Addresses() []string {
	combined := ds.NewSet(c.PeerAddresses...)
	combined.Add(c.ClientAddresses...)

	return combined.ToSortedSlice(strings.Compare)
}

var labelRegex = regexp.MustCompile("^[a-zA-Z0-9]+(-[a-zA-Z0-9]+)*$")

func isValidHostname(hostname string) error {
	hostname = strings.TrimSpace(hostname)
	if len(hostname) == 0 {
		return errors.New("cannot be empty")
	}
	if len(hostname) > 253 {
		return errors.New("cannot be longer than 253 characters")
	}
	if strings.HasPrefix(hostname, "-") || strings.HasSuffix(hostname, "-") {
		return errors.New("cannot start or end with a hyphen")
	}
	labels := strings.SplitSeq(hostname, ".")
	for label := range labels {
		if len(label) == 0 {
			return errors.New("hostnames cannot have empty labels")
		}
		if len(label) > 63 {
			return errors.New("hostnames cannot have labels longer than 63 characters")
		}
		// Check for valid characters within a label
		isValidLabel := labelRegex.MatchString(label)
		if !isValidLabel {
			return errors.New("hostname has invalid characters")
		}
	}
	return nil
}

func validateAddresses(name string, addresses []string) []error {
	if len(addresses) == 0 {
		return []error{fmt.Errorf("%s: cannot be empty", name)}
	}
	var errs []error
	for i, addr := range addresses {
		ip := net.ParseIP(addr)
		if ip.To4() != nil || ip.To16() != nil {
			continue
		}
		if err := isValidHostname(addr); err != nil {
			errs = append(errs, fmt.Errorf("%s[%d]: %w", name, i, err))
		}

	}
	return errs
}

func (c Config) Validate() error {
	var errs []error
	if err := validateRequiredID("host_id", c.HostID); err != nil {
		errs = append(errs, err)
	}
	if err := validateOptionalID("tenant_id", c.TenantID); err != nil {
		errs = append(errs, err)
	}
	if c.DataDir == "" {
		errs = append(errs, errors.New("data_dir cannot be empty"))
	}
	for _, err := range c.HTTP.validate() {
		errs = append(errs, fmt.Errorf("http.%w", err))
	}
	for _, err := range c.MQTT.validate() {
		errs = append(errs, fmt.Errorf("mqtt.%w", err))
	}
	for _, err := range c.Logging.validate() {
		errs = append(errs, fmt.Errorf("logging.%w", err))
	}
	for _, err := range c.RandomPorts.validate() {
		errs = append(errs, fmt.Errorf("random_ports.%w", err))
	}
	switch c.Orchestrator {
	case OrchestratorSwarm:
		for _, err := range c.DockerSwarm.validate() {
			errs = append(errs, fmt.Errorf("docker_swarm.%w", err))
		}
	case OrchestratorSystemD:
		for _, err := range c.SystemD.validate() {
			errs = append(errs, fmt.Errorf("systemd.%w", err))
		}
	default:
		errs = append(errs, fmt.Errorf("orchestrator: unsupported orchestrator %q", c.Orchestrator))
	}
	switch c.EtcdMode {
	case EtcdModeServer:
		for _, err := range c.EtcdServer.validate() {
			errs = append(errs, fmt.Errorf("etcd_server.%w", err))
		}
	case EtcdModeClient:
		for _, err := range c.EtcdClient.validate() {
			errs = append(errs, fmt.Errorf("etcd_client.%w", err))
		}
	default:
		errs = append(errs, fmt.Errorf("storage_type: unsupported storage type %q", c.EtcdMode))
	}
	errs = append(errs, validateAddresses("peer_addresses", c.PeerAddresses)...)
	errs = append(errs, validateAddresses("client_addresses", c.ClientAddresses)...)
	return errors.Join(errs...)
}

func DefaultConfig() (Config, error) {
	addresses, err := defaultAddresses()
	if err != nil {
		return Config{}, err
	}
	hostID, err := getShortHostname()
	if err != nil {
		return Config{}, err
	}

	return Config{
		HostID:                          hostID,
		Orchestrator:                    OrchestratorSwarm,
		EtcdMode:                        EtcdModeServer,
		PeerAddresses:                   addresses,
		ClientAddresses:                 addresses,
		Logging:                         loggingDefault,
		HTTP:                            httpDefault,
		StopGracePeriodSeconds:          30,
		EtcdServer:                      etcdServerDefault,
		EtcdClient:                      etcdClientDefault,
		DockerSwarm:                     defaultDockerSwarm,
		SystemD:                         defaultSystemD(),
		RandomPorts:                     defaultRandomPorts,
		DatabasesMonitorIntervalSeconds: 30,
	}, nil
}

func defaultAddresses() ([]string, error) {
	ip, err := getFirstIP()
	if err != nil {
		return nil, err
	}

	return []string{ip.String()}, nil
}

// getFirstIP gets the first non-loopback IP address, preferring IPv4.
func getFirstIP() (net.IP, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return net.IPv4zero, fmt.Errorf("failed to list interfaces: %w", err)
	}
	var ipv6 net.IP
	for _, iface := range interfaces {
		// Skip loopback and down interfaces
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}

			// Check if it is a valid, routable address
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}

			// To4() returns nil if the IP is not an IPv4 address
			if v4 := ip.To4(); v4 != nil {
				return v4, nil
			}
			// Store first IPv6 address found, keep searching for IPv4
			if ipv6 == nil {
				ipv6 = ip.To16()
			}
		}
	}
	if ipv6 != nil {
		return ipv6, nil
	}

	return net.IPv4zero, fmt.Errorf("could not find a valid network interface")
}

func getShortHostname() (string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("failed to get system hostname: %w", err)
	}
	// Only return up to the first separator
	short, _, _ := strings.Cut(hostname, ".")

	return short, nil
}

func getOSFamily() OSFamily {
	file, err := os.Open("/etc/os-release")
	if err != nil {
		return OSFamilyUnknown
	}
	defer file.Close()

	return osFamilyFromOSRelease(file)
}

// osFamilyFromOSRelease reads the ID and ID_LIKE lines of an os-release file.
func osFamilyFromOSRelease(r io.Reader) OSFamily {
	osFamily := OSFamilyUnknown
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "ID=") || strings.HasPrefix(line, "ID_LIKE=") {
			if strings.Contains(line, "debian") {
				osFamily = OSFamilyDebian
				break
			}
			if strings.Contains(line, "rhel") || strings.Contains(line, "fedora") {
				osFamily = OSFamilyRedHat
				break
			}
			// SLES: ID="sles", ID_LIKE="suse"; openSUSE: ID_LIKE="suse opensuse".
			if strings.Contains(line, "suse") || strings.Contains(line, "sles") {
				osFamily = OSFamilySUSE
				break
			}
		}
	}
	// We intentionally ignore scanner errors.
	_ = scanner.Err()
	return osFamily
}
