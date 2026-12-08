package postgres

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/pgEdge/control-plane/server/internal/ds"
)

// NormalizeParameterName returns the canonical form of the given parameter
// name. Postgres parameter names are case-insensitive, so names that differ
// only by case or surrounding whitespace refer to the same parameter.
func NormalizeParameterName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// minOutputPluginLibrariesVersions are the earliest Postgres minor version per
// major version that gates output plugins behind the output_plugin_libraries
// allowlist GUC. Any major version newer than the last entry here is assumed
// to require it as well. See SPOC-651 / PLAT-721.
var minOutputPluginLibrariesVersions = map[uint64]*ds.Version{
	16: ds.MustParseVersion("16.15"),
	17: ds.MustParseVersion("17.11"),
	18: ds.MustParseVersion("18.6"),
}

// NeedsOutputPluginLibraries reports whether the given Postgres version
// requires output_plugin_libraries to be set in order to allow spock_output
// to create replication slots.
func NeedsOutputPluginLibraries(version *ds.PgEdgeVersion) bool {
	if version == nil || version.PostgresVersion == nil || !version.HasSpock() {
		return false
	}
	pgVersion := version.PostgresVersion.MajorMinorVersion()
	major, ok := pgVersion.Major()
	if !ok {
		return false
	}
	minVersion, ok := minOutputPluginLibrariesVersions[major]
	if !ok {
		// Newer majors than we know about are assumed to need it; older
		// majors than we know about never had the gate.
		return major > 18
	}
	return pgVersion.Compare(minVersion) >= 0
}

// HybridSSLGroups offers hybrid post-quantum key exchange first, then the
// classical groups for clients that don't support it.
const HybridSSLGroups = "X25519MLKEM768:X25519:prime256v1"

// minHybridSSLGroupsOpenSSLVersion is the first OpenSSL version that supports
// X25519MLKEM768.
var minHybridSSLGroupsOpenSSLVersion = ds.MustParseVersion("3.5")

// HasSSLGroups reports whether the given version's Postgres has the
// ssl_groups parameter, which Postgres 18 added.
func HasSSLGroups(version *ds.PgEdgeVersion) bool {
	if version == nil || version.PostgresVersion == nil {
		return false
	}
	major, ok := version.PostgresVersion.Major()
	return ok && major >= 18
}

// SupportsHybridSSLGroups reports whether Postgres can use HybridSSLGroups.
// Postgres fails to start when ssl_groups names a group that its OpenSSL
// doesn't support, so this is false when the OpenSSL version is unknown.
func SupportsHybridSSLGroups(version *ds.PgEdgeVersion, openSSLVersion *ds.Version) bool {
	return HasSSLGroups(version) &&
		openSSLVersion != nil &&
		openSSLVersion.Compare(minHybridSSLGroupsOpenSSLVersion) >= 0
}

// HasMLKEMSSLGroups reports whether the given parameters set ssl_groups to
// include an ML-KEM group, such as X25519MLKEM768.
func HasMLKEMSSLGroups(conf map[string]any) bool {
	for key, value := range conf {
		if NormalizeParameterName(key) == "ssl_groups" {
			groups, _ := value.(string)
			return strings.Contains(strings.ToUpper(groups), "MLKEM")
		}
	}
	return false
}

// ValidateSSLGroups returns an error when the given parameters set ssl_groups
// to include an ML-KEM group, such as X25519MLKEM768, that Postgres can't
// use, since Postgres fails to start when ssl_groups names a group that its
// OpenSSL doesn't support. A nil openSSLVersion means that it's unknown.
func ValidateSSLGroups(conf map[string]any, version *ds.PgEdgeVersion, openSSLVersion *ds.Version) error {
	if !HasMLKEMSSLGroups(conf) || SupportsHybridSSLGroups(version, openSSLVersion) {
		return nil
	}
	var reason string
	if version == nil || version.PostgresVersion == nil {
		reason = "the Postgres version is unknown"
	} else if !HasSSLGroups(version) {
		reason = fmt.Sprintf("this instance uses Postgres %s", version.PostgresVersion)
	} else if openSSLVersion == nil {
		reason = "this instance's OpenSSL version is unknown"
	} else {
		reason = fmt.Sprintf("this instance uses OpenSSL %s", openSSLVersion)
	}
	return fmt.Errorf("ssl_groups includes an ML-KEM group, which needs Postgres 18 or later with OpenSSL 3.5 or later, but %s", reason)
}

func DefaultGUCs(version *ds.PgEdgeVersion, peerInstanceIDs []string) map[string]any {
	gucs := map[string]any{
		"archive_command":              "/bin/true",
		"archive_mode":                 "on",
		"checkpoint_completion_target": "0.9",
		"checkpoint_timeout":           "15min",
		"dynamic_shared_memory_type":   "posix",
		"hot_standby_feedback":         "on",
		"log_destination":              "stderr",
		"log_directory":                "log",
		"log_filename":                 "postgresql-%a.log",
		"log_line_prefix":              "%m [%p] ",
		"log_rotation_age":             "1d",
		"log_rotation_size":            "0",
		"log_truncate_on_rotation":     "on",
		"logging_collector":            "on",
		"password_encryption":          "scram-sha-256",
		"track_commit_timestamp":       "on",
		"track_io_timing":              "on",
		"unix_socket_permissions":      "0700",
		"wal_level":                    "logical",
		"wal_log_hints":                "on",
		"wal_sender_timeout":           "5s",
	}
	if NeedsNativeFailoverSlotsForVersion(version) {
		gucs["sync_replication_slots"] = "on"
		if slots := synchronizedStandbySlots(peerInstanceIDs); slots != "" {
			gucs["synchronized_standby_slots"] = slots
		}
	}
	return gucs
}

// synchronizedStandbySlots computes this instance's synchronized_standby_slots
// value from its peer instances' IDs, sorted for a stable result.
func synchronizedStandbySlots(peerInstanceIDs []string) string {
	if len(peerInstanceIDs) == 0 {
		return ""
	}
	names := make([]string, len(peerInstanceIDs))
	for i, id := range peerInstanceIDs {
		names[i] = patroniSlotNameFromInstanceID(id)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// patroniSlotNameFromInstanceID must exactly reproduce Patroni's own
// slot_name_from_member_name (patroni/dcs/__init__.py), since that's what
// actually names each peer's physical replication slot: lowercase, "-"/"."
// become "_", anything else invalid becomes "uNNNN" (its zero-padded
// ordinal), truncated to 63 bytes.
func patroniSlotNameFromInstanceID(instanceID string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(instanceID) {
		switch {
		case r == '-' || r == '.':
			b.WriteByte('_')
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "u%04d", r)
		}
	}
	s := b.String()
	if len(s) > 63 {
		s = s[:63]
	}
	return s
}

// NeedsNativeFailoverSlots reports whether the given Spock and Postgres
// major versions require PG17+'s native logical-slot-failover mechanism
// (see DefaultGUCs). Gated on Spock major >= 6 only: 5.x had this behind an
// opt-in GUC at times, but Control Plane never manages that GUC, so no 5.x
// minor should trigger this.
func NeedsNativeFailoverSlots(spockMajor, pgMajor uint64) bool {
	return spockMajor >= 6 && pgMajor >= 17
}

// NeedsNativeFailoverSlotsForVersion is NeedsNativeFailoverSlots for a
// declared *ds.PgEdgeVersion; false if either major is unresolvable.
func NeedsNativeFailoverSlotsForVersion(version *ds.PgEdgeVersion) bool {
	spockMajor, pgMajor, ok := nativeFailoverSlotMajors(version)
	return ok && NeedsNativeFailoverSlots(spockMajor, pgMajor)
}

func nativeFailoverSlotMajors(version *ds.PgEdgeVersion) (spockMajor, pgMajor uint64, ok bool) {
	if version == nil || version.SpockVersion == nil || version.PostgresVersion == nil {
		return 0, 0, false
	}
	spockMajor, ok = version.SpockVersion.Major()
	if !ok {
		return 0, 0, false
	}
	pgMajor, ok = version.PostgresVersion.MajorMinorVersion().Major()
	if !ok {
		return 0, 0, false
	}
	return spockMajor, pgMajor, true
}

// failoverSlotsDatabaseConstraint matches the Spock versions that have the
// spock.failover_slots_database setting.
var failoverSlotsDatabaseConstraint = ds.VersionConstraint{
	Min: ds.MustParseVersion("5.0.14"),
}

// failoverSlotsDatabaseMinPostgres maps each Postgres major version to its
// first minor version that ships with Spock 5.0.14.
var failoverSlotsDatabaseMinPostgres = map[uint64]*ds.Version{
	16: ds.MustParseVersion("16.16"),
	17: ds.MustParseVersion("17.12"),
	18: ds.MustParseVersion("18.7"),
}

// supportsFailoverSlotsDatabase reports whether the given version's Spock has
// the spock.failover_slots_database setting. Database specs only declare the
// Spock major version, so when that's all we have for Spock 5, we use the
// Postgres version to tell whether it ships with Spock 5.0.14 or later.
func supportsFailoverSlotsDatabase(version *ds.PgEdgeVersion) bool {
	if version == nil || version.SpockVersion == nil || version.PostgresVersion == nil {
		return false
	}
	spockMajor, ok := version.SpockVersion.Major()
	if !ok {
		return false
	}
	if spockMajor != 5 || len(version.SpockVersion.Components) > 1 {
		return failoverSlotsDatabaseConstraint.IsSatisfied(version.SpockVersion)
	}
	pgVersion := version.PostgresVersion.MajorMinorVersion()
	pgMajor, ok := pgVersion.Major()
	if !ok {
		return false
	}
	minPostgres, ok := failoverSlotsDatabaseMinPostgres[pgMajor]
	if !ok {
		// Postgres majors newer than the ones above ship with Spock 5.0.14 or
		// later.
		return pgMajor > 18
	}
	return pgVersion.Compare(minPostgres) >= 0
}

func SpockDefaultGUCs(dbName string, version *ds.PgEdgeVersion) map[string]any {
	gucs := map[string]any{
		"spock.enable_ddl_replication":   "on",
		"spock.include_ddl_repset":       "on",
		"spock.allow_ddl_from_functions": "on",
		"spock.conflict_resolution":      "last_update_wins",
		"spock.save_resolutions":         "on",
		"spock.conflict_log_level":       "DEBUG",
	}
	// The setting is only read by Spock's own failover-slots worker, which
	// doesn't run when native slot sync is used (Spock 6 on Postgres 17+).
	// Leaving it unset there also avoids the worker's connection to the
	// database blocking DROP DATABASE on Postgres 17.
	if dbName != "" && supportsFailoverSlotsDatabase(version) && !NeedsNativeFailoverSlotsForVersion(version) {
		gucs["spock.failover_slots_database"] = dbName
	}
	return gucs
}

func SnowflakeLolorGUCs(nodeOrdinal int) map[string]any {
	return map[string]any{
		"snowflake.node": nodeOrdinal,
		"lolor.node":     nodeOrdinal,
	}
}

func DefaultTunableGUCs(memBytes uint64, cpus float64, clusterSize int) map[string]any {
	// Do our calculations in float64 to avoid integer division
	memBytesF := float64(memBytes)
	clusterSizeF := float64(clusterSize)

	// Most of these are based on RDS defaults with some tweaks to incorporate
	// defaults from the pgedge CLI and recommendations from the spock readme.
	return map[string]any{
		"autovacuum_max_workers":       int(max(memBytesF/64371566592, 3)),
		"autovacuum_vacuum_cost_limit": int(max(math.Log2(memBytesF/21474836480)*600, 200)),
		"autovacuum_work_mem":          int64(max(memBytesF/32768, 65536)),         // Units are KB
		"effective_cache_size":         int64(memBytesF / 16384),                   // Units are BLKSZ (default 8KB)
		"maintenance_work_mem":         int64(max(memBytesF*1024/63963136, 65536)), // Units are KB
		"max_connections":              int(min(memBytesF/9531392, 5000)),
		"max_worker_processes":         int(max(cpus*2, clusterSizeF, 12)),
		"max_parallel_workers":         int(max(cpus/2, 8)),
		"shared_buffers":               int64(memBytesF / 32768),    // Units are KB
		"max_wal_senders":              int(max(clusterSize+2, 16)), // +2 to leave room for read replicas
		"max_replication_slots":        int(max(clusterSize+2, 16)),
	}
}
