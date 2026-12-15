package apiv1

import (
	"errors"
	"testing"
	"time"

	api "github.com/pgEdge/control-plane/api/apiv1/gen/control_plane"
	"github.com/pgEdge/control-plane/server/internal/config"
	"github.com/pgEdge/control-plane/server/internal/database"
	"github.com/pgEdge/control-plane/server/internal/ds"
	"github.com/pgEdge/control-plane/server/internal/host"
	"github.com/pgEdge/control-plane/server/internal/utils"
	"github.com/stretchr/testify/assert"
)

func TestValidateCPUs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cpus     *string
		expected string
	}{
		{
			name: "nil",
			cpus: nil,
		},
		{
			name: "empty",
			cpus: utils.PointerTo(""),
		},
		{
			name:     "invalid",
			cpus:     utils.PointerTo("%&*^"),
			expected: "failed to parse CPUs",
		},
		{
			name:     "too small",
			cpus:     utils.PointerTo("0.00001"),
			expected: "cannot be less than 1 millicpu",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateCPUs(tc.cpus, nil)...)
			if tc.expected == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.expected)
			}
		})
	}
}

func TestValidateMemory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		memory   *string
		expected string
	}{
		{
			name:   "nil",
			memory: nil,
		},
		{
			name:   "empty",
			memory: utils.PointerTo(""),
		},
		{
			name:     "invalid",
			memory:   utils.PointerTo("%&*^"),
			expected: "failed to parse bytes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateMemory(tc.memory, nil)...)
			if tc.expected == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.expected)
			}
		})
	}
}

func TestValidateUniquePorts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		spec     *api.DatabaseSpec
		expected []string
	}{
		{
			name: "no ports",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
		},
		{
			name: "patroni and postgres port conflict",
			spec: &api.DatabaseSpec{
				Port:        utils.PointerTo(5432),
				PatroniPort: utils.PointerTo(5432),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].patroni_port, nodes[0].port`,
			},
		},
		{
			name: "patroni and postgres port conflict with override",
			spec: &api.DatabaseSpec{
				Port:        utils.PointerTo(8888),
				PatroniPort: utils.PointerTo(8888),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:        "n1",
						Port:        utils.PointerTo(5432),
						PatroniPort: utils.PointerTo(5432),
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].patroni_port, nodes[0].port`,
			},
		},
		{
			name: "service port conflict",
			spec: &api.DatabaseSpec{
				Port: utils.PointerTo(5432),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp",
						ServiceType: "mcp",
						Port:        utils.PointerTo(5432),
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].port, services[0].port`,
			},
		},
		{
			name: "two nodes on same host",
			spec: &api.DatabaseSpec{
				Port:        utils.PointerTo(5432),
				PatroniPort: utils.PointerTo(8888),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
					{
						Name: "n2",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].port, nodes[1].port`,
				`duplicate ports allocated on host 'host-1': '8888' duplicated in: nodes[0].patroni_port, nodes[1].patroni_port`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateUniquePorts(tc.spec)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateRepoProperties(t *testing.T) {
	for _, tc := range []struct {
		name     string
		props    repoProperties
		expected []string
	}{
		{
			name: "azure valid",
			props: repoProperties{
				id:             utils.PointerTo(api.Identifier("ed5913d1-f603-4dd6-8c7c-0a28cd2b27d2")),
				repoType:       "azure",
				azureAccount:   utils.PointerTo("my-account"),
				azureContainer: utils.PointerTo("my-container"),
				azureKey:       utils.PointerTo("my-key"),
				customOptions: map[string]string{
					"some-option": "yes",
				},
			},
		},
		{
			name: "azure invalid",
			props: repoProperties{
				id:       utils.PointerTo(api.Identifier("/invalid")),
				repoType: "azure",
				customOptions: map[string]string{
					"/bad": "yes",
				},
			},
			expected: []string{
				"id: valid IDs must",
				"azure_account: azure_account is required for azure repositories",
				"azure_container: azure_container is required for azure repositories",
				"azure_key: azure_key is required for azure repositories",
				"custom_options[/bad]: invalid option name",
			},
		},
		{
			name: "cifs valid",
			props: repoProperties{
				repoType: "cifs",
				basePath: utils.PointerTo("/backups"),
			},
		},
		{
			name: "cifs invalid missing",
			props: repoProperties{
				repoType: "cifs",
			},
			expected: []string{
				"base_path: base_path is required for cifs repositories",
			},
		},
		{
			name: "cifs invalid relative",
			props: repoProperties{
				repoType: "cifs",
				basePath: utils.PointerTo("./backups"),
			},
			expected: []string{
				"base_path: base_path must be absolute for cifs repositories",
			},
		},
		{
			name: "posix valid",
			props: repoProperties{
				repoType: "posix",
				basePath: utils.PointerTo("/backups"),
			},
		},
		{
			name: "posix invalid missing",
			props: repoProperties{
				repoType: "posix",
			},
			expected: []string{
				"base_path: base_path is required for posix repositories",
			},
		},
		{
			name: "posix invalid relative",
			props: repoProperties{
				repoType: "posix",
				basePath: utils.PointerTo("./backups"),
			},
			expected: []string{
				"base_path: base_path must be absolute for posix repositories",
			},
		},
		{
			name: "gcs valid",
			props: repoProperties{
				repoType:  "gcs",
				gcsBucket: utils.PointerTo("my-backups"),
			},
		},
		{
			name: "gcs invalid",
			props: repoProperties{
				repoType: "gcs",
			},
			expected: []string{
				"gcs_bucket: gcs_bucket is required for gcs repositories",
			},
		},
		{
			name: "s3 valid",
			props: repoProperties{
				repoType: "s3",
				s3Bucket: utils.PointerTo("my-backups"),
			},
		},
		{
			name: "s3 invalid",
			props: repoProperties{
				repoType: "s3",
			},
			expected: []string{
				"s3_bucket: s3_bucket is required for s3 repositories",
			},
		},
		{
			name: "unsupported type",
			props: repoProperties{
				repoType: "other",
			},
			expected: []string{
				"type: unsupported repo type 'other'",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateRepoProperties(tc.props, nil)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateRestoreConfig(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      *api.RestoreConfigSpec
		expected []string
	}{
		{
			name: "valid minimal",
			cfg: &api.RestoreConfigSpec{
				SourceDatabaseID: "cd1ca642-4ad7-11f0-9d4d-f76d20f5a13d",
				Repository: &api.RestoreRepositorySpec{
					Type:     "posix",
					BasePath: utils.PointerTo("/backups"),
				},
			},
		},
		{
			name: "valid all",
			cfg: &api.RestoreConfigSpec{
				SourceDatabaseID: "cd1ca642-4ad7-11f0-9d4d-f76d20f5a13d",
				Repository: &api.RestoreRepositorySpec{
					Type:     "posix",
					BasePath: utils.PointerTo("/backups"),
				},
				RestoreOptions: map[string]string{
					"type":   "time",
					"target": "2025-01-01T01:30:00Z",
				},
			},
		},
		{
			name: "invalid",
			cfg: &api.RestoreConfigSpec{
				Repository: &api.RestoreRepositorySpec{
					Type:     "posix",
					BasePath: utils.PointerTo("./backups"),
				},
				RestoreOptions: map[string]string{
					"/foo": "bar",
				},
			},
			expected: []string{
				"source_database_id: valid IDs must",
				"repository.base_path: base_path must be absolute for posix repositories",
				"restore_options[/foo]: invalid option name",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateRestoreConfig(tc.cfg, nil)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateBackupConfig(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      *api.BackupConfigSpec
		expected []string
	}{
		{
			name: "valid",
			cfg: &api.BackupConfigSpec{
				Repositories: []*api.BackupRepositorySpec{
					{
						Type:     "posix",
						BasePath: utils.PointerTo("/backups"),
					},
				},
			},
		},
		{
			name: "invalid",
			cfg: &api.BackupConfigSpec{
				Repositories: []*api.BackupRepositorySpec{
					{
						Type:     "posix",
						BasePath: utils.PointerTo("./backups"),
					},
				},
			},
			expected: []string{
				"repositories[0].base_path: base_path must be absolute for posix repositories",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateBackupConfig(tc.cfg, nil)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateDatabaseUpdate_LibraryConf(t *testing.T) {
	for _, tc := range []struct {
		name     string
		old      *database.Spec
		new      *api.DatabaseSpec
		expected []string
	}{
		{
			name: "absent valid",
			old:  &database.Spec{},
			new:  &api.DatabaseSpec{},
		},
		{
			name: "invalid spec-level conf type",
			old:  &database.Spec{},
			new: &api.DatabaseSpec{
				PostgresqlConf: map[string]any{"shared_preload_libraries": 1},
			},
			expected: []string{`"shared_preload_libraries" must be a string`},
		},
		{
			name: "invalid node-level conf type",
			old:  &database.Spec{},
			new: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{PostgresqlConf: map[string]any{"shared_preload_libraries": 1}},
				},
			},
			expected: []string{`"shared_preload_libraries" must be a string`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDatabaseUpdate(tc.old, tc.new)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidatePostgreSQLConf(t *testing.T) {
	for _, tc := range []struct {
		name     string
		conf     map[string]any
		expected []string
	}{
		{
			name: "absent valid",
		},
		{
			name: "valid spock conf",
			conf: map[string]any{"shared_preload_libraries": "snowflake, spock"},
		},
		{
			name: "valid uppercase param name",
			conf: map[string]any{"SHARED_PRELOAD_LIBRARIES": "snowflake, spock"},
		},
		{
			name: "valid conf spock and custom",
			conf: map[string]any{"shared_preload_libraries": "snowflake, spock, custom_lib"},
		},
		{
			// Whether spock is required depends on the database version, so
			// it's validated in the database service instead.
			name: "valid conf without spock",
			conf: map[string]any{"shared_preload_libraries": "snowflake"},
		},
		{
			name: "valid quoted names",
			conf: map[string]any{"shared_preload_libraries": `"spock", "/opt/pg/my,module.so"`},
		},
		{
			name: "invalid duplicate spellings",
			conf: map[string]any{
				"shared_preload_libraries":   "spock",
				"SHARED_PRELOAD_LIBRARIES":   "spock",
				" Shared_Preload_Libraries ": "spock",
			},
			expected: []string{
				`shared_preload_libraries is set more than once: " Shared_Preload_Libraries ", "SHARED_PRELOAD_LIBRARIES", "shared_preload_libraries"`,
			},
		},
		{
			name: "valid distinct params",
			conf: map[string]any{
				"Work_Mem":        "4MB",
				"max_connections": 100,
			},
		},
		{
			name: "invalid duplicate spellings of other params",
			conf: map[string]any{
				"work_mem":        "4MB",
				"WORK_MEM":        "8MB",
				"max_connections": 100,
				"Max_Connections": 200,
			},
			expected: []string{
				`max_connections is set more than once: "Max_Connections", "max_connections"`,
				`work_mem is set more than once: "WORK_MEM", "work_mem"`,
			},
		},
		{
			name: "invalid list syntax",
			conf: map[string]any{"shared_preload_libraries": "snowflake,,spock"},
			expected: []string{
				`"shared_preload_libraries" has invalid list syntax: empty name`,
			},
		},
		{
			name: "invalid unterminated quote",
			conf: map[string]any{"shared_preload_libraries": `"spock`},
			expected: []string{
				`"shared_preload_libraries" has invalid list syntax: unterminated quoted name`,
			},
		},
		{
			name: "invalid conf type",
			conf: map[string]any{"shared_preload_libraries": []string{"spock"}},
			expected: []string{
				`"shared_preload_libraries" must be a string`,
			},
		},
		{
			name: "valid TLS 1.3 max protocol version",
			conf: map[string]any{"ssl_max_protocol_version": "TLSv1.3"},
		},
		{
			name: "valid empty max protocol version",
			conf: map[string]any{"ssl_max_protocol_version": ""},
		},
		{
			name: "invalid TLS 1.2 max protocol version",
			conf: map[string]any{"ssl_max_protocol_version": "TLSv1.2"},
			expected: []string{
				`"ssl_max_protocol_version" must be TLSv1.3 or empty, since the Control Plane requires TLS 1.3 to connect to Postgres`,
			},
		},
		{
			name: "invalid lower max protocol version in another case",
			conf: map[string]any{"SSL_Max_Protocol_Version": " tlsv1 "},
			expected: []string{
				`"SSL_Max_Protocol_Version" must be TLSv1.3 or empty`,
			},
		},
		{
			name: "invalid max protocol version with other errors",
			conf: map[string]any{
				"ssl_max_protocol_version": "TLSv1.1",
				"shared_preload_libraries": "snowflake,,spock",
			},
			expected: []string{
				`"ssl_max_protocol_version" must be TLSv1.3 or empty`,
				`"shared_preload_libraries" has invalid list syntax: empty name`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validatePostgreSQLConf(tc.conf, nil)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateNode(t *testing.T) {
	for _, tc := range []struct {
		name         string
		orchestrator config.Orchestrator
		db           *api.DatabaseSpec
		node         *api.DatabaseNodeSpec
		expected     []string
	}{
		{
			name:         "valid minimal",
			orchestrator: config.OrchestratorSwarm,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
				},
			},
		},
		{
			name:         "valid all",
			orchestrator: config.OrchestratorSwarm,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				Cpus:   utils.PointerTo("16"),
				Memory: utils.PointerTo("64GiB"),
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
					api.Identifier("host-2"),
					api.Identifier("host-3"),
				},
				BackupConfig: &api.BackupConfigSpec{
					Repositories: []*api.BackupRepositorySpec{
						{
							Type:     "posix",
							BasePath: utils.PointerTo("/backups"),
						},
					},
				},
				RestoreConfig: &api.RestoreConfigSpec{
					SourceDatabaseID: "cd1ca642-4ad7-11f0-9d4d-f76d20f5a13d",
					Repository: &api.RestoreRepositorySpec{
						Type:     "posix",
						BasePath: utils.PointerTo("/backups"),
					},
				},
			},
		},
		{
			name:         "valid minimal systemd",
			orchestrator: config.OrchestratorSystemD,
			db: &api.DatabaseSpec{
				Port:        utils.PointerTo(5432),
				PatroniPort: utils.PointerTo(8888),
			},
			node: &api.DatabaseNodeSpec{
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
				},
			},
		},
		{
			name:         "valid minimal systemd with per-node",
			orchestrator: config.OrchestratorSystemD,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				Port:        utils.PointerTo(5432),
				PatroniPort: utils.PointerTo(8888),
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
				},
			},
		},
		{
			name:         "invalid systemd",
			orchestrator: config.OrchestratorSystemD,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
				},
			},
			expected: []string{
				"port: port must be defined",
				"patroni_port: patroni_port must be defined",
			},
		},
		{
			name:         "invalid",
			orchestrator: config.OrchestratorSwarm,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				Cpus:   utils.PointerTo("0.00001"),
				Memory: utils.PointerTo("%^&*"),
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
					api.Identifier("host-2"),
					api.Identifier("host.3"),
					api.Identifier("host-1"),
				},
				BackupConfig: &api.BackupConfigSpec{
					Repositories: []*api.BackupRepositorySpec{
						{
							Type:     "posix",
							BasePath: utils.PointerTo("./backups"),
						},
					},
				},
				RestoreConfig: &api.RestoreConfigSpec{
					Repository: &api.RestoreRepositorySpec{
						Type:     "posix",
						BasePath: utils.PointerTo("./backups"),
					},
				},
			},
			expected: []string{
				"cpus: cannot be less than 1 millicpu",
				"memory: failed to parse bytes",
				"host_ids[2]: valid IDs must",
				"host_ids[3]: host IDs must be unique within a node",
				"backup_config.repositories[0].base_path: base_path must be absolute for posix repositories",
				"restore_config.repository.base_path: base_path must be absolute for posix repositories",
			},
		},
		{
			name:         "invalid lib conf",
			orchestrator: config.OrchestratorSwarm,
			db:           &api.DatabaseSpec{},
			node: &api.DatabaseNodeSpec{
				HostIds: []api.Identifier{
					api.Identifier("host-1"),
				},
				PostgresqlConf: map[string]any{"shared_preload_libraries": 1},
			},
			expected: []string{
				`"shared_preload_libraries" must be a string`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateNode(tc.orchestrator, tc.db, tc.node, nil)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateDatabaseSpec(t *testing.T) {
	for _, tc := range []struct {
		name               string
		spec               *api.DatabaseSpec
		existingServiceIDs ds.Set[string]
		expected           []string
	}{
		{
			name: "valid minimal",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
		},
		{
			name: "valid all",
			spec: &api.DatabaseSpec{
				Cpus:   utils.PointerTo("16"),
				Memory: utils.PointerTo("64GiB"),
				DatabaseUsers: []*api.DatabaseUserSpec{
					{
						Username:   "admin",
						Password:   utils.PointerTo("password"),
						DbOwner:    utils.PointerTo(true),
						Attributes: []string{"LOGIN", "SUPERUSER"},
					},
					{
						Username:   "app",
						Password:   utils.PointerTo("password"),
						Attributes: []string{"LOGIN"},
						Roles:      []string{"pgedge_application"},
					},
				},
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
					{
						Name: "n2",
						HostIds: []api.Identifier{
							api.Identifier("host-2"),
						},
					},
					{
						Name: "n3",
						HostIds: []api.Identifier{
							api.Identifier("host-3"),
						},
					},
				},
				BackupConfig: &api.BackupConfigSpec{
					Repositories: []*api.BackupRepositorySpec{
						{
							Type:     "posix",
							BasePath: utils.PointerTo("/backups"),
						},
					},
				},
				RestoreConfig: &api.RestoreConfigSpec{
					SourceDatabaseID: "cd1ca642-4ad7-11f0-9d4d-f76d20f5a13d",
					Repository: &api.RestoreRepositorySpec{
						Type:     "posix",
						BasePath: utils.PointerTo("/backups"),
					},
				},
			},
		},
		{
			name: "valid with services",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
		},
		{
			name: "invalid with duplicate service IDs",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-2"},
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
			expected: []string{
				"services[1]: service IDs must be unique within a database",
			},
		},
		{
			name: "invalid with service port conflict on same host",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(8080),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
					{
						ServiceID:   "postgrest-server",
						ServiceType: "postgrest",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(8080),
						Config:      map[string]any{"db_anon_role": "web_anon"},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '8080' duplicated in: services[0].port, services[1].port`,
			},
		},
		{
			name: "valid services with same port on different hosts",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(8080),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
					{
						ServiceID:   "postgrest-server",
						ServiceType: "postgrest",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-2"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(8080),
						Config:      map[string]any{"db_anon_role": "web_anon"},
					},
				},
			},
		},
		{
			name: "valid single service on multiple hosts with same port",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1", "host-2"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1", "host-2"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(8080),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
		},
		{
			name: "valid services with nil port do not conflict",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
					{
						ServiceID:   "postgrest-server",
						ServiceType: "postgrest",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Config:      map[string]any{"db_anon_role": "web_anon"},
					},
				},
			},
		},
		{
			name: "valid services with port 0 do not conflict",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(0),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
					{
						ServiceID:   "postgrest-server",
						ServiceType: "postgrest",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(0),
						Config:      map[string]any{"db_anon_role": "web_anon"},
					},
				},
			},
		},
		{
			name: "invalid service port conflicts with postgres port",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Port:            utils.PointerTo(5432),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(5432),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].port, services[0].port`,
			},
		},
		{
			name: "invalid service port conflicts with node-level postgres port override",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
						Port:    utils.PointerTo(5433),
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(5433),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
			expected: []string{
				`duplicate ports allocated on host 'host-1': '5433' duplicated in: nodes[0].port, services[0].port`,
			},
		},
		{
			name: "valid service port on different host than postgres",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Port:            utils.PointerTo(5432),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{"host-1"},
					},
				},
				DatabaseUsers: []*api.DatabaseUserSpec{
					{Username: "app", DbOwner: utils.PointerTo(true)},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-2"},
						ConnectAs:   "app",
						Port:        utils.PointerTo(5432),
						Config: map[string]any{
							"llm_enabled":       true,
							"llm_provider":      "anthropic",
							"llm_model":         "claude-sonnet-5-5",
							"anthropic_api_key": "sk-ant-...",
						},
					},
				},
			},
		},
		{
			name: "invalid with service validation errors",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "unknown",
						Version:     "v1.0",
						HostIds:     []api.Identifier{"host-1"},
						Config: map[string]any{
							"llm_enabled":  true,
							"llm_provider": "unknown",
						},
					},
				},
			},
			expected: []string{
				`services[0].service_type: unsupported service type "unknown"`,
				"services[0].version: version must be in semver format (e.g., '1.0.0') or 'latest'",
			},
		},
		{
			name: "invalid with MCP config errors",
			spec: &api.DatabaseSpec{
				DatabaseName:    "testdb",
				PostgresVersion: utils.PointerTo("17.6"),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Services: []*api.ServiceSpec{
					{
						ServiceID:   "mcp-server",
						ServiceType: "mcp",
						Version:     "1.0.0",
						HostIds:     []api.Identifier{"host-1"},
						Config: map[string]any{
							"llm_enabled":  true,
							"llm_provider": "unknown",
						},
					},
				},
			},
			expected: []string{
				"services[0].config: llm_model is required",
				"services[0].config: llm_provider must be one of: anthropic, openai, gemini, ollama",
			},
		},
		{
			name: "invalid",
			spec: &api.DatabaseSpec{
				Cpus:        utils.PointerTo("0.00001"),
				Memory:      utils.PointerTo("%^&*"),
				Port:        utils.PointerTo(5432),
				PatroniPort: utils.PointerTo(5432),
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
							api.Identifier("host-1"),
						},
					},
					{
						Name:        "n2",
						Port:        utils.PointerTo(8888),
						PatroniPort: utils.PointerTo(8888),
						HostIds: []api.Identifier{
							api.Identifier("host-2"),
						},
					},
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-3"),
						},
					},
				},
				BackupConfig: &api.BackupConfigSpec{
					Repositories: []*api.BackupRepositorySpec{
						{
							Type:     "posix",
							BasePath: utils.PointerTo("./backups"),
						},
					},
				},
				RestoreConfig: &api.RestoreConfigSpec{
					Repository: &api.RestoreRepositorySpec{
						Type:     "posix",
						BasePath: utils.PointerTo("./backups"),
					},
				},
			},
			expected: []string{
				"cpus: cannot be less than 1 millicpu",
				"memory: failed to parse bytes",
				"nodes[0].host_ids[1]: host IDs must be unique within a node",
				"nodes[2]: node names must be unique within a database",
				"backup_config.repositories[0].base_path: base_path must be absolute for posix repositories",
				"restore_config.repository.base_path: base_path must be absolute for posix repositories",
				`duplicate ports allocated on host 'host-1': '5432' duplicated in: nodes[0].patroni_port, nodes[0].port`,
				`duplicate ports allocated on host 'host-2': '8888' duplicated in: nodes[1].patroni_port, nodes[1].port`,
				`duplicate ports allocated on host 'host-3': '5432' duplicated in: nodes[2].patroni_port, nodes[2].port`,
			},
		},
		{
			name: "invalid users",
			spec: &api.DatabaseSpec{
				DatabaseUsers: []*api.DatabaseUserSpec{
					{
						Username: "duplicate_user",
					},
					{
						Username: "duplicate_user",
					},
					{
						Username: "duplicate_owner_1",
						DbOwner:  utils.PointerTo(true),
					},
					{
						Username: "duplicate_owner_2",
						DbOwner:  utils.PointerTo(true),
					},
				},
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
			},
			expected: []string{
				"database_users[1]: usernames must be unique within a database",
				"database_users[3]: cannot have multiple users with db_owner = true",
			},
		},
		{
			name: "valid scripts",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Scripts: &api.DatabaseScripts{
					PostInit: api.SQLScript{
						"CREATE ROLE pgedge_superuser NOLOGIN",
					},
					PostDatabaseCreate: api.SQLScript{
						"ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT USAGE ON SCHEMAS TO app",
						"ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT ALL PRIVILEGES ON TABLES TO app",
						"ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT ALL PRIVILEGES ON SEQUENCES TO app;",
					},
				},
			},
		},
		{
			name: "invalid scripts",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
					},
				},
				Scripts: &api.DatabaseScripts{
					PostInit: api.SQLScript{
						"CREATE ROLE",
					},
					PostDatabaseCreate: api.SQLScript{
						"ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT USAGE ON SCHEMAS TO app",
						// This line has a typo in the word 'PRIVILEGES'
						"ALTER DEFAULT PRIVILEGS FOR ROLE admin GRANT ALL PRIVILEGES ON TABLES TO app",
						"ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT ALL PRIVILEGES ON SEQUENCES TO app",
						// This line contains multiple statements
						"ALTER DEFAULT PRIVILEGES FOR ROLE app GRANT USAGE ON SCHEMAS TO app_read_only; ALTER DEFAULT PRIVILEGES FOR ROLE app GRANT USAGE ON TYPES TO app_read_only;",
					},
				},
			},
			expected: []string{
				"scripts.post_init[0]: failed to parse SQL statement",
				"scripts.post_database_create[1]: failed to parse SQL statement",
				"scripts.post_database_create[3]: failed to parse SQL statement",
			},
		},
		{
			name: "valid pg_hba_conf and pg_ident_conf at database and node level",
			spec: &api.DatabaseSpec{
				PgHbaConf: []string{
					"hostssl all myapp_user 203.0.113.0/24 scram-sha-256",
					"hostssl all alice 0.0.0.0/0 cert clientcert=verify-full map=ssl_users",
					"# a comment is allowed",
					"",
				},
				PgIdentConf: []string{"ssl_users CN=alice,O=example alice"},
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:      "n1",
						HostIds:   []api.Identifier{api.Identifier("host-1")},
						PgHbaConf: []string{"host example myapp_user 10.0.0.0/8 scram-sha-256"},
					},
				},
			},
		},
		{
			name: "unparseable pg_hba_conf/pg_ident_conf lines are rejected with the offending line",
			spec: &api.DatabaseSpec{
				PgHbaConf:   []string{"tcp all all 0.0.0.0/0 md5"},
				PgIdentConf: []string{"ssl_users alice"},
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:      "n1",
						HostIds:   []api.Identifier{api.Identifier("host-1")},
						PgHbaConf: []string{"nonsense line"},
					},
				},
			},
			expected: []string{
				`pg_hba_conf[0]: invalid pg_hba entry "tcp all all 0.0.0.0/0 md5": unknown connection type "tcp"`,
				`pg_ident_conf[0]: invalid pg_ident entry "ssl_users alice": pg_ident entry requires map-name`,
				`nodes[0].pg_hba_conf[0]: invalid pg_hba entry "nonsense line": unknown connection type "nonsense"`,
			},
		},
		{
			name: "invalid lib conf",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name: "n1",
						HostIds: []api.Identifier{
							api.Identifier("host-1"),
						},
						PostgresqlConf: map[string]any{"shared_preload_libraries": 1},
					},
				},
			},
			expected: []string{
				`"shared_preload_libraries" must be a string`,
			},
		},
		{
			name: "null service entry is rejected, not dereferenced",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{
						Name:    "n1",
						HostIds: []api.Identifier{api.Identifier("host-1")},
					},
				},
				Services: []*api.ServiceSpec{nil},
			},
			expected: []string{
				`services[0]: service must not be null`,
			},
		},
		{
			// PLAT-706: these used to fail later, in the spec validation
			// workflow, with a server error.
			name: "unparseable node names",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{Name: "n1", HostIds: []api.Identifier{"host-1"}},
					{Name: "n1-east", HostIds: []api.Identifier{"host-2"}},
					{Name: "n99999999999999999999", HostIds: []api.Identifier{"host-3"}},
				},
			},
			expected: []string{
				`nodes[1].name: invalid node name "n1-east": node names must be "n" followed by a number, such as "n1"`,
				`nodes[2].name: invalid node name "n99999999999999999999": node names must be "n" followed by a number, such as "n1"`,
			},
		},
		{
			name: "valid multi-digit node names",
			spec: &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{Name: "n10", HostIds: []api.Identifier{"host-1"}},
					{Name: "n02", HostIds: []api.Identifier{"host-2"}},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.NotPanics(t, func() {
				err := validateDatabaseSpec(config.OrchestratorSwarm, "test-db", tc.spec, tc.existingServiceIDs)
				if len(tc.expected) < 1 {
					assert.NoError(t, err)
				} else {
					for _, expected := range tc.expected {
						assert.ErrorContains(t, err, expected)
					}
				}
			})
		})
	}
}

func TestValidateDatabaseSpecSystemDServices(t *testing.T) {
	spec := func(serviceType string, config map[string]any) *api.DatabaseSpec {
		return &api.DatabaseSpec{
			DatabaseName: "testdb",
			Port:         utils.PointerTo(5432),
			PatroniPort:  utils.PointerTo(8888),
			Nodes: []*api.DatabaseNodeSpec{
				{
					Name:    "n1",
					HostIds: []api.Identifier{"host-1"},
				},
			},
			DatabaseUsers: []*api.DatabaseUserSpec{
				{Username: "app", DbOwner: utils.PointerTo(true)},
			},
			Services: []*api.ServiceSpec{
				{
					ServiceID:   "svc",
					ServiceType: serviceType,
					Version:     "latest",
					HostIds:     []api.Identifier{"host-1"},
					ConnectAs:   "app",
					Port:        utils.PointerTo(0),
					Config:      config,
				},
			},
		}
	}

	t.Run("postgrest is supported", func(t *testing.T) {
		err := validateDatabaseSpec(config.OrchestratorSystemD, "test-db", spec("postgrest", map[string]any{"db_anon_role": "web_anon"}), nil)
		assert.NoError(t, err)
	})
	t.Run("mcp is supported", func(t *testing.T) {
		err := validateDatabaseSpec(config.OrchestratorSystemD, "test-db", spec("mcp", map[string]any{
			"llm_enabled":       true,
			"llm_provider":      "anthropic",
			"llm_model":         "claude-sonnet-5-5",
			"anthropic_api_key": "sk-ant-test",
		}), nil)
		assert.NoError(t, err)
	})
	t.Run("rag is supported", func(t *testing.T) {
		err := validateDatabaseSpec(config.OrchestratorSystemD, "test-db", spec("rag", map[string]any{
			"pipelines": []any{
				map[string]any{
					"name": "default",
					"tables": []any{
						map[string]any{"table": "docs", "text_column": "content", "vector_column": "embedding"},
					},
					"embedding_llm": map[string]any{"provider": "openai", "model": "text-embedding-3-small", "api_key": "sk-test"},
					"rag_llm":       map[string]any{"provider": "anthropic", "model": "claude-sonnet-5-5", "api_key": "sk-ant-test"},
				},
			},
		}), nil)
		assert.NoError(t, err)
	})
	t.Run("other service types are not supported", func(t *testing.T) {
		err := validateDatabaseSpec(config.OrchestratorSystemD, "test-db", spec("unknown", map[string]any{}), nil)
		assert.ErrorContains(t, err, "services[0].service_type: service type 'unknown' is not yet supported for systemd clusters")
	})
	t.Run("service specs are still validated", func(t *testing.T) {
		err := validateDatabaseSpec(config.OrchestratorSystemD, "test-db", spec("postgrest", map[string]any{}), nil)
		assert.ErrorContains(t, err, "db_anon_role")
	})
}

func TestValidateLocale(t *testing.T) {
	for _, tc := range []struct {
		name     string
		locale   *api.DatabaseLocale
		expected []string
	}{
		{
			name: "no locale",
		},
		{
			name: "icu with icu_locale",
			locale: &api.DatabaseLocale{
				Provider:  utils.PointerTo("icu"),
				Encoding:  utils.PointerTo("UTF8"),
				IcuLocale: utils.PointerTo("de-DE"),
			},
		},
		{
			name: "icu with libc lc_collate and lc_ctype",
			locale: &api.DatabaseLocale{
				Provider:  utils.PointerTo("icu"),
				IcuLocale: utils.PointerTo("de-DE"),
				Encoding:  utils.PointerTo("UTF8"),
				LcCollate: utils.PointerTo("C"),
				LcCtype:   utils.PointerTo("C.UTF-8"),
			},
		},
		{
			name: "icu without icu_locale",
			locale: &api.DatabaseLocale{
				Provider: utils.PointerTo("icu"),
				Locale:   utils.PointerTo("C.UTF-8"),
			},
			expected: []string{"locale.icu_locale: icu_locale is required when provider is 'icu'"},
		},
		{
			name: "libc without provider",
			locale: &api.DatabaseLocale{
				LcCollate: utils.PointerTo("C"),
				LcCtype:   utils.PointerTo("C.UTF-8"),
			},
		},
		{
			name: "icu_locale without icu provider",
			locale: &api.DatabaseLocale{
				Provider:  utils.PointerTo("libc"),
				IcuLocale: utils.PointerTo("de-DE"),
			},
			expected: []string{"locale.icu_locale: icu_locale can only be set when provider is 'icu'"},
		},
		{
			name: "icu_locale with unset provider",
			locale: &api.DatabaseLocale{
				IcuLocale: utils.PointerTo("de-DE"),
			},
			expected: []string{"locale.icu_locale: icu_locale can only be set when provider is 'icu'"},
		},
		{
			name: "builtin with locale",
			locale: &api.DatabaseLocale{
				Provider: utils.PointerTo("builtin"),
				Locale:   utils.PointerTo("C.UTF-8"),
			},
		},
		{
			name: "builtin without locale",
			locale: &api.DatabaseLocale{
				Provider: utils.PointerTo("builtin"),
			},
			expected: []string{"locale.locale: locale is required when provider is 'builtin'"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := &api.DatabaseSpec{
				Nodes: []*api.DatabaseNodeSpec{
					{Name: "n1", HostIds: []api.Identifier{api.Identifier("host-1")}},
				},
				Locale: tc.locale,
			}
			err := validateDatabaseSpec(config.OrchestratorSwarm, "test-db", spec, nil)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateDatabaseCreate(t *testing.T) {
	restoreConfig := &api.RestoreConfigSpec{
		SourceDatabaseID:   "source-db",
		SourceNodeName:     "n1",
		SourceDatabaseName: "app",
		Repository: &api.RestoreRepositorySpec{
			Type: "posix",
		},
	}
	locale := &api.DatabaseLocale{
		Provider:  utils.PointerTo("icu"),
		IcuLocale: utils.PointerTo("de-DE"),
	}

	for _, tc := range []struct {
		name     string
		spec     *api.DatabaseSpec
		expected string
	}{
		{
			name: "locale without restore",
			spec: &api.DatabaseSpec{
				Locale: locale,
				Nodes:  []*api.DatabaseNodeSpec{{Name: "n1"}},
			},
		},
		{
			name: "restore without locale",
			spec: &api.DatabaseSpec{
				RestoreConfig: restoreConfig,
				Nodes:         []*api.DatabaseNodeSpec{{Name: "n1"}},
			},
		},
		{
			name: "locale with spec-level restore",
			spec: &api.DatabaseSpec{
				Locale:        locale,
				RestoreConfig: restoreConfig,
				Nodes:         []*api.DatabaseNodeSpec{{Name: "n1"}},
			},
			expected: "locale: locale cannot be combined with restore_config",
		},
		{
			name: "locale with node-level restore",
			spec: &api.DatabaseSpec{
				Locale: locale,
				Nodes: []*api.DatabaseNodeSpec{
					{Name: "n1"},
					{Name: "n2", RestoreConfig: restoreConfig},
				},
			},
			expected: "locale: locale cannot be combined with restore_config",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDatabaseCreate(tc.spec)
			if tc.expected == "" {
				assert.NoError(t, err)
			} else {
				assert.ErrorContains(t, err, tc.expected)
			}
		})
	}
}

func TestValidateServiceSpec(t *testing.T) {
	for _, tc := range []struct {
		name               string
		svc                *api.ServiceSpec
		expected           []string
		noDefaultConnectAs bool // skip auto-filling ConnectAs so missing-connect_as cases work
	}{
		{
			name: "valid MCP service with Anthropic",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1", "host-2"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
		},
		{
			name: "valid MCP service with OpenAI",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "2.1.3",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":    true,
					"llm_provider":   "openai",
					"llm_model":      "gpt-4",
					"openai_api_key": "sk-...",
				},
			},
		},
		{
			name: "valid MCP service with Ollama",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.5.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "ollama",
					"llm_model":    "llama2",
					"ollama_url":   "http://localhost:11434",
				},
			},
		},
		{
			name: "valid PostgREST service with two-part version",
			svc: &api.ServiceSpec{
				ServiceID:   "postgrest",
				ServiceType: "postgrest",
				Version:     "14.5",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{"db_anon_role": "web_anon"},
			},
		},
		{
			name: "valid MCP service with 'latest' version",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
		},
		{
			name: "valid MCP service with CPUs and Memory",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
				Cpus:   utils.PointerTo("2"),
				Memory: utils.PointerTo("1GiB"),
			},
		},
		{
			name: "invalid service_id",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
			expected: []string{
				"service_id:",
			},
		},
		{
			name: "unsupported service_type",
			svc: &api.ServiceSpec{
				ServiceID:   "my-service",
				ServiceType: "unknown",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{},
			},
			expected: []string{
				`service_type: unsupported service type "unknown"`,
			},
		},
		{
			name: "valid MCP service with nil config",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
			},
		},
		{
			name: "postgrest with nil config fails — db_anon_role required",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
			},
			expected: []string{"db_anon_role is required"},
		},
		{
			name: "RAG service with nil config requires pipelines",
			svc: &api.ServiceSpec{
				ServiceID:   "my-rag",
				ServiceType: "rag",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
			},
			expected: []string{
				"pipelines is required",
			},
		},
		{
			name: "postgrest with empty config fails — db_anon_role required",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{},
			},
			expected: []string{"db_anon_role is required"},
		},
		{
			name: "valid postgrest with all config fields",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"db_schemas":   "api",
					"db_anon_role": "web_anon",
					"db_pool":      float64(5),
					"max_rows":     float64(500),
				},
			},
			expected: []string{},
		},
		{
			name: "postgrest invalid db_pool range",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"db_anon_role": "anon",
					"db_pool":      float64(99),
				},
			},
			expected: []string{
				"config: db_pool must be between 1 and 30",
			},
		},
		{
			name: "postgrest unknown config key",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"db_anon_role": "anon",
					"invalid_key":  "value",
				},
			},
			expected: []string{
				`config: unknown config key "invalid_key"`,
			},
		},
		{
			name: "postgrest jwt_secret too short",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"db_anon_role": "anon",
					"jwt_secret":   "tooshort",
				},
			},
			expected: []string{
				"config: jwt_secret must be at least 32 characters",
			},
		},
		{
			name: "postgrest missing connect_as",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				// ConnectAs intentionally left empty
			},
			noDefaultConnectAs: true,
			expected: []string{
				"connect_as: connect_as is required",
			},
		},
		{
			name: "postgrest connect_as references unknown user",
			svc: &api.ServiceSpec{
				ServiceID:   "my-postgrest",
				ServiceType: "postgrest",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				ConnectAs:   "nonexistent",
			},
			noDefaultConnectAs: true,
			expected: []string{
				`connect_as: connect_as "nonexistent" does not match any database_users entry`,
			},
		},
		{
			name: "invalid version format",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "v1.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
			expected: []string{
				"version: version must be in semver format (e.g., '1.0.0') or 'latest'",
			},
		},
		{
			name: "duplicate host_ids",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1", "host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
			expected: []string{
				"host_ids[1]: host IDs must be unique within a service",
			},
		},
		{
			name: "invalid host_id",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host 1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
			},
			expected: []string{
				"host_ids[0]:",
			},
		},
		{
			name: "missing llm_provider",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled": true,
					"llm_model":   "claude-sonnet-5-5",
				},
			},
			expected: []string{
				"config: llm_provider is required",
			},
		},
		{
			name: "missing llm_model",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "anthropic",
				},
			},
			expected: []string{
				"config: llm_model is required",
			},
		},
		{
			name: "unsupported llm_provider",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "unknown",
					"llm_model":    "some-model",
				},
			},
			expected: []string{
				"config: llm_provider must be one of: anthropic, openai, gemini, ollama",
			},
		},
		{
			name: "missing anthropic_api_key",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "anthropic",
					"llm_model":    "claude-sonnet-5-5",
				},
			},
			expected: []string{
				"config: anthropic_api_key is required when llm_provider is \"anthropic\"",
			},
		},
		{
			name: "missing openai_api_key",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "openai",
					"llm_model":    "gpt-4",
				},
			},
			expected: []string{
				"config: openai_api_key is required when llm_provider is \"openai\"",
			},
		},
		{
			name: "missing ollama_url",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":  true,
					"llm_provider": "ollama",
					"llm_model":    "llama2",
				},
			},
			expected: []string{
				"config: ollama_url is required when llm_provider is \"ollama\"",
			},
		},
		{
			name: "invalid cpus",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
				Cpus: utils.PointerTo("invalid"),
			},
			expected: []string{
				"cpus: failed to parse CPUs",
			},
		},
		{
			name: "invalid memory",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
				Memory: utils.PointerTo("invalid"),
			},
			expected: []string{
				"memory: failed to parse bytes",
			},
		},
		{
			name: "valid service with extra labels",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
				OrchestratorOpts: &api.OrchestratorOpts{
					Swarm: &api.SwarmOpts{
						ExtraLabels: map[string]string{
							"traefik.enable": "true",
							"custom.label":   "value",
						},
					},
				},
			},
		},
		{
			name: "reserved pgedge label in extra_labels",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "1.0.0",
				HostIds:     []api.Identifier{"host-1"},
				Config: map[string]any{
					"llm_enabled":       true,
					"llm_provider":      "anthropic",
					"llm_model":         "claude-sonnet-5-5",
					"anthropic_api_key": "sk-ant-...",
				},
				OrchestratorOpts: &api.OrchestratorOpts{
					Swarm: &api.SwarmOpts{
						ExtraLabels: map[string]string{
							"traefik.enable":   "true",
							"pgedge.component": "hacked",
						},
					},
				},
			},
			expected: []string{
				`orchestrator_opts.swarm.extra_labels[pgedge.component]: labels starting with "pgedge." are reserved`,
			},
		},
		{
			name: "multiple validation errors",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp server",
				ServiceType: "unknown",
				Version:     "v1.0",
				HostIds:     []api.Identifier{"host-1", "host-1"},
				Config:      map[string]any{},
				Cpus:        utils.PointerTo("invalid"),
			},
			expected: []string{
				"service_id:",
				"service_type: unsupported service type",
				"version: version must be in semver format (e.g., '1.0.0') or 'latest'",
				"host_ids[1]: host IDs must be unique",
				"cpus: failed to parse CPUs",
			},
		},
		{
			name: "extra_volumes rejected for services",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{},
				OrchestratorOpts: &api.OrchestratorOpts{
					Swarm: &api.SwarmOpts{
						ExtraVolumes: []*api.ExtraVolumesSpec{
							{HostPath: "/data", DestinationPath: "/mnt/data"},
						},
					},
				},
			},
			expected: []string{
				"orchestrator_opts.swarm.extra_volumes: extra_volumes is not supported for services",
			},
		},
		{
			name: "driver_opts rejected for service extra_networks",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{},
				OrchestratorOpts: &api.OrchestratorOpts{
					Swarm: &api.SwarmOpts{
						ExtraNetworks: []*api.ExtraNetworkSpec{
							{ID: "traefik", DriverOpts: map[string]string{"com.docker.network.driver.mtu": "1500"}},
						},
					},
				},
			},
			expected: []string{
				"orchestrator_opts.swarm.extra_networks[0].driver_opts: driver_opts is not supported for services",
			},
		},
		{
			name: "valid service with extra_networks and no driver_opts",
			svc: &api.ServiceSpec{
				ServiceID:   "mcp-server",
				ServiceType: "mcp",
				Version:     "latest",
				HostIds:     []api.Identifier{"host-1"},
				Config:      map[string]any{},
				OrchestratorOpts: &api.OrchestratorOpts{
					Swarm: &api.SwarmOpts{
						ExtraNetworks: []*api.ExtraNetworkSpec{
							{ID: "traefik"},
						},
					},
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Default connect_as to "app" for tests that don't set it,
			// unless noDefaultConnectAs is true (used to test missing connect_as).
			if tc.svc.ConnectAs == "" && !tc.noDefaultConnectAs {
				tc.svc.ConnectAs = "app"
			}
			testDBUsers := []*api.DatabaseUserSpec{
				{Username: "app", DbOwner: utils.PointerTo(true)},
			}
			err := errors.Join(validateServiceSpec(tc.svc, nil, false, "test-db", testDBUsers)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateServiceSpec_RAGUpdateOmitsAPIKey(t *testing.T) {
	// PLAT-715: GET strips api_key from a RAG service's config, so a
	// read-edit-write cycle resubmits the pipeline without it. On create
	// (isUpdate=false) that must still fail — there's no stored value to fall
	// back to. On an existing service (isUpdate=true), the omission must be
	// allowed here: Spec.DefaultOptionalFieldsFrom restores the real value
	// afterward, and the final, merged config is re-validated strictly
	// (isUpdate=false) at deploy time.
	testDBUsers := []*api.DatabaseUserSpec{
		{Username: "app", DbOwner: utils.PointerTo(true)},
	}
	svc := &api.ServiceSpec{
		ServiceID:   "rag",
		ServiceType: "rag",
		Version:     "latest",
		HostIds:     []api.Identifier{"host-1"},
		ConnectAs:   "app",
		Config: map[string]any{
			"pipelines": []any{
				map[string]any{
					"name": "docs",
					"tables": []any{
						map[string]any{"table": "docs", "text_column": "content", "vector_column": "embedding"},
					},
					"embedding_llm": map[string]any{"provider": "voyage", "model": "voyage-3"},
					"rag_llm":       map[string]any{"provider": "anthropic", "model": "claude-sonnet-5-5"},
				},
			},
		},
	}

	t.Run("create requires api_key", func(t *testing.T) {
		err := errors.Join(validateServiceSpec(svc, nil, false, "test-db", testDBUsers)...)
		assert.ErrorContains(t, err, "embedding_llm.api_key is required")
		assert.ErrorContains(t, err, "rag_llm.api_key is required")
	})

	t.Run("update on an existing service allows the omission", func(t *testing.T) {
		err := errors.Join(validateServiceSpec(svc, nil, true, "test-db", testDBUsers)...)
		assert.NoError(t, err)
	})
}

func TestValidateServiceSpec_NameBudget(t *testing.T) {
	testDBUsers := []*api.DatabaseUserSpec{
		{Username: "app", DbOwner: utils.PointerTo(true)},
	}
	baseSvc := func(serviceID string) *api.ServiceSpec {
		return &api.ServiceSpec{
			ServiceID:   api.Identifier(serviceID),
			ServiceType: "mcp",
			Version:     "latest",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   "app",
			Config:      map[string]any{},
		}
	}

	// 26-char DB ID + 27-char service ID = 53 (at the limit, valid)
	dbID26 := "abcdefghijklmnopqrstuvwxyz"   // 26 chars
	svcID27 := "svc-aaaaaaaaaaaaaaaaaaaaaaa" // 27 chars
	err := errors.Join(validateServiceSpec(baseSvc(svcID27), nil, false, dbID26, testDBUsers)...)
	assert.NoError(t, err, "combined length of 53 should be valid")

	// 27-char DB ID + 27-char service ID = 54 (one over the limit, invalid)
	dbID27 := "abcdefghijklmnopqrstuvwxyz1" // 27 chars
	err = errors.Join(validateServiceSpec(baseSvc(svcID27), nil, false, dbID27, testDBUsers)...)
	assert.ErrorContains(t, err, "database ID and service ID combined must not exceed 53 characters (got 54)")

	// Short IDs well within budget
	err = errors.Join(validateServiceSpec(baseSvc("my-svc"), nil, false, "my-db", testDBUsers)...)
	assert.NoError(t, err, "short IDs should always be valid")
}

func TestValidateDatabaseConnection(t *testing.T) {
	nodeNames := ds.Set[string]{"n1": true, "n2": true, "n3": true}

	for _, tc := range []struct {
		name      string
		dc        *api.DatabaseConnection
		nodeNames ds.Set[string]
		expected  []string
	}{
		{
			name:      "valid target_nodes subset",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1", "n2"}},
			nodeNames: nodeNames,
		},
		{
			name:      "valid target_session_attrs",
			dc:        &api.DatabaseConnection{TargetSessionAttrs: utils.PointerTo("primary")},
			nodeNames: nodeNames,
		},
		{
			name:      "valid both fields",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1"}, TargetSessionAttrs: utils.PointerTo("prefer-standby")},
			nodeNames: nodeNames,
		},
		{
			name:      "empty target_nodes is valid",
			dc:        &api.DatabaseConnection{},
			nodeNames: nodeNames,
		},
		{
			name:      "nil node names skips existence check",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"unknown"}},
			nodeNames: nil,
		},
		{
			name:      "duplicate target_nodes",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1", "n2", "n1"}},
			nodeNames: nodeNames,
			expected:  []string{`target_nodes[2]: duplicate node name "n1"`},
		},
		{
			name:      "empty node name",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1", ""}},
			nodeNames: nodeNames,
			expected:  []string{"target_nodes[1]: node name must not be empty"},
		},
		{
			name:      "nonexistent target_node",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1", "n99"}},
			nodeNames: nodeNames,
			expected:  []string{`target_nodes[1]: node "n99" does not exist in the database spec`},
		},
		{
			name:      "multiple nonexistent target_nodes",
			dc:        &api.DatabaseConnection{TargetNodes: []string{"n1", "n99", "n100"}},
			nodeNames: nodeNames,
			expected: []string{
				`target_nodes[1]: node "n99" does not exist in the database spec`,
				`target_nodes[2]: node "n100" does not exist in the database spec`,
			},
		},
		{
			name:      "invalid target_session_attrs",
			dc:        &api.DatabaseConnection{TargetSessionAttrs: utils.PointerTo("invalid")},
			nodeNames: nodeNames,
			expected:  []string{`target_session_attrs: invalid target_session_attrs "invalid"`},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateDatabaseConnection(tc.dc, nil, tc.nodeNames)...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateServiceSpec_DatabaseConnectionCrossValidation(t *testing.T) {
	nodeNames := ds.Set[string]{"n1": true, "n2": true}
	testDBUsers := []*api.DatabaseUserSpec{
		{Username: "app", DbOwner: utils.PointerTo(true)},
	}

	t.Run("allow_writes with unsafe target_session_attrs", func(t *testing.T) {
		svc := &api.ServiceSpec{
			ServiceID:   "mcp-server",
			ServiceType: "mcp",
			Version:     "1.0.0",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   "app",
			Config: map[string]any{
				"llm_enabled":       true,
				"llm_provider":      "anthropic",
				"llm_model":         "claude-sonnet-5-5",
				"anthropic_api_key": "sk-ant-...",
				"allow_writes":      true,
			},
			DatabaseConnection: &api.DatabaseConnection{
				TargetSessionAttrs: utils.PointerTo("prefer-standby"),
			},
		}
		err := errors.Join(validateServiceSpec(svc, nil, false, "test-db", testDBUsers, nodeNames)...)
		assert.ErrorContains(t, err, "allow_writes requires target_session_attrs 'primary' or 'read-write'")
	})

	t.Run("allow_writes with safe target_session_attrs", func(t *testing.T) {
		svc := &api.ServiceSpec{
			ServiceID:   "mcp-server",
			ServiceType: "mcp",
			Version:     "1.0.0",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   "app",
			Config: map[string]any{
				"llm_enabled":       true,
				"llm_provider":      "anthropic",
				"llm_model":         "claude-sonnet-5-5",
				"anthropic_api_key": "sk-ant-...",
				"allow_writes":      true,
			},
			DatabaseConnection: &api.DatabaseConnection{
				TargetSessionAttrs: utils.PointerTo("primary"),
			},
		}
		err := errors.Join(validateServiceSpec(svc, nil, false, "test-db", testDBUsers, nodeNames)...)
		assert.NoError(t, err)
	})

	t.Run("nonexistent target_node via service spec", func(t *testing.T) {
		svc := &api.ServiceSpec{
			ServiceID:   "mcp-server",
			ServiceType: "mcp",
			Version:     "1.0.0",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   "app",
			Config: map[string]any{
				"llm_enabled":       true,
				"llm_provider":      "anthropic",
				"llm_model":         "claude-sonnet-5-5",
				"anthropic_api_key": "sk-ant-...",
			},
			DatabaseConnection: &api.DatabaseConnection{
				TargetNodes: []string{"n1", "nonexistent"},
			},
		}
		err := errors.Join(validateServiceSpec(svc, nil, false, "test-db", testDBUsers, nodeNames)...)
		assert.ErrorContains(t, err, `node "nonexistent" does not exist in the database spec`)
	})
}

func TestValidateConnectAs(t *testing.T) {
	dbUsers := []*api.DatabaseUserSpec{
		{Username: "app", DbOwner: utils.PointerTo(true)},
		{Username: "app_read_only"},
		{Username: "admin"},
	}

	baseSvc := func(connectAs string, allowWrites bool) *api.ServiceSpec {
		return &api.ServiceSpec{
			ServiceID:   "mcp-server",
			ServiceType: "mcp",
			Version:     "1.0.0",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   connectAs,
			Config: map[string]any{
				"allow_writes": allowWrites,
			},
		}
	}

	t.Run("valid owner with writes", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("app", true), dbUsers, nil)
		assert.Empty(t, errs)
	})

	t.Run("valid read-only user without writes", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("app_read_only", false), dbUsers, nil)
		assert.Empty(t, errs)
	})

	t.Run("valid owner without writes", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("app", false), dbUsers, nil)
		assert.Empty(t, errs)
	})

	t.Run("non-owner with allow_writes", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("app_read_only", true), dbUsers, nil)
		assert.Empty(t, errs)
	})

	t.Run("empty connect_as", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("", false), dbUsers, nil)
		assert.Len(t, errs, 1)
		assert.ErrorContains(t, errs[0], "connect_as is required")
	})

	t.Run("nonexistent user", func(t *testing.T) {
		errs := validateConnectAs(baseSvc("ghost", false), dbUsers, nil)
		assert.Len(t, errs, 1)
		assert.ErrorContains(t, errs[0], `connect_as "ghost" does not match any database_users entry`)
	})
}

func TestValidateOrchestratorOpts(t *testing.T) {
	for _, tc := range []struct {
		name     string
		opts     *api.OrchestratorOpts
		expected []string
	}{
		{
			name: "nil opts",
			opts: nil,
		},
		{
			name: "nil swarm",
			opts: &api.OrchestratorOpts{Swarm: nil},
		},
		{
			name: "empty extra_labels",
			opts: &api.OrchestratorOpts{
				Swarm: &api.SwarmOpts{
					ExtraLabels: map[string]string{},
				},
			},
		},
		{
			name: "valid labels",
			opts: &api.OrchestratorOpts{
				Swarm: &api.SwarmOpts{
					ExtraLabels: map[string]string{
						"traefik.enable":                "true",
						"traefik.http.routers.mcp.rule": "Host(`mcp.example.com`)",
						"custom.label":                  "value",
					},
				},
			},
		},
		{
			name: "single reserved label",
			opts: &api.OrchestratorOpts{
				Swarm: &api.SwarmOpts{
					ExtraLabels: map[string]string{
						"pgedge.component": "hacked",
					},
				},
			},
			expected: []string{
				`extra_labels[pgedge.component]: labels starting with "pgedge." are reserved`,
			},
		},
		{
			name: "multiple reserved labels",
			opts: &api.OrchestratorOpts{
				Swarm: &api.SwarmOpts{
					ExtraLabels: map[string]string{
						"traefik.enable":     "true",
						"pgedge.component":   "hacked",
						"pgedge.database.id": "wrong",
					},
				},
			},
			expected: []string{
				`extra_labels[pgedge.component]: labels starting with "pgedge." are reserved`,
				`extra_labels[pgedge.database.id]: labels starting with "pgedge." are reserved`,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := errors.Join(validateOrchestratorOpts(tc.opts, []string{"orchestrator_opts"})...)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateDatabaseUpdate_ServiceBootstrapFields(t *testing.T) {
	// A minimal valid MCP config shared across test cases.
	validMCPConfig := map[string]any{
		"llm_enabled":       true,
		"llm_provider":      "anthropic",
		"llm_model":         "claude-sonnet-5-5",
		"anthropic_api_key": "sk-ant-...",
	}

	mcpWithBootstrap := func() map[string]any {
		cfg := make(map[string]any, len(validMCPConfig)+2)
		for k, v := range validMCPConfig {
			cfg[k] = v
		}
		cfg["init_token"] = "my-token"
		cfg["init_users"] = []any{map[string]any{"username": "alice", "password": "pw"}}
		return cfg
	}

	testDBUsers := []*api.DatabaseUserSpec{
		{Username: "app", DbOwner: utils.PointerTo(true)},
	}

	newMCPService := func(id string, config map[string]any) *api.ServiceSpec {
		return &api.ServiceSpec{
			ServiceID:   api.Identifier(id),
			ServiceType: "mcp",
			Version:     "latest",
			HostIds:     []api.Identifier{"host-1"},
			ConnectAs:   "app",
			Config:      config,
		}
	}

	oldSpecWithMCP := &database.Spec{
		Services: []*database.ServiceSpec{
			{ServiceID: "appmcp"},
		},
	}

	for _, tc := range []struct {
		name     string
		old      *database.Spec
		new      *api.DatabaseSpec
		expected []string // empty means no error expected
	}{
		{
			name: "new service added via update-database - bootstrap fields allowed",
			old:  &database.Spec{},
			new: &api.DatabaseSpec{
				DatabaseUsers: testDBUsers,
				Services: []*api.ServiceSpec{
					newMCPService("appmcp", mcpWithBootstrap()),
				},
			},
		},
		{
			name: "no existing services - bootstrap fields allowed",
			old:  &database.Spec{Services: nil},
			new: &api.DatabaseSpec{
				DatabaseUsers: testDBUsers,
				Services: []*api.ServiceSpec{
					newMCPService("appmcp", mcpWithBootstrap()),
				},
			},
		},
		{
			name: "existing service updated - bootstrap fields rejected",
			old:  oldSpecWithMCP,
			new: &api.DatabaseSpec{
				DatabaseUsers: testDBUsers,
				Services: []*api.ServiceSpec{
					newMCPService("appmcp", mcpWithBootstrap()),
				},
			},
			expected: []string{
				"init_token can only be set during initial provisioning",
				"init_users can only be set during initial provisioning",
			},
		},
		{
			name: "existing service updated without bootstrap fields - no error",
			old:  oldSpecWithMCP,
			new: &api.DatabaseSpec{
				DatabaseUsers: testDBUsers,
				Services: []*api.ServiceSpec{
					newMCPService("appmcp", validMCPConfig),
				},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDatabaseUpdate(tc.old, tc.new)
			if len(tc.expected) < 1 {
				assert.NoError(t, err)
			} else {
				for _, expected := range tc.expected {
					assert.ErrorContains(t, err, expected)
				}
			}
		})
	}
}

func TestValidateDatabaseUpdate_NullServiceEntry(t *testing.T) {
	old := &database.Spec{Services: []*database.ServiceSpec{{ServiceID: "rag"}}}
	newSpec := &api.DatabaseSpec{Services: []*api.ServiceSpec{nil}}

	var err error
	assert.NotPanics(t, func() {
		err = validateDatabaseUpdate(old, newSpec)
	})
	assert.ErrorContains(t, err, "services[0]: service must not be null")
}

func TestValidateHostsResponding(t *testing.T) {
	withState := func(id string, state host.HostState) *host.Host {
		return &host.Host{ID: id, Status: &host.HostStatus{State: state, UpdatedAt: time.Now().Add(-time.Minute)}}
	}
	for _, tc := range []struct {
		name        string
		hosts       []*host.Host
		expectedErr string
	}{
		{
			name:  "all healthy",
			hosts: []*host.Host{withState("host-1", host.HostStateHealthy), withState("host-2", host.HostStateHealthy)},
		},
		{
			// A degraded host's Control Plane is still running, so it can
			// validate the spec.
			name:  "degraded",
			hosts: []*host.Host{withState("host-1", host.HostStateDegraded)},
		},
		{
			name:  "no status",
			hosts: []*host.Host{{ID: "host-1"}},
		},
		{
			// A host that has never reported its status is marked
			// unreachable, but its Control Plane may still be running.
			name:  "never reported a status",
			hosts: []*host.Host{{ID: "host-1", Status: &host.HostStatus{State: host.HostStateUnreachable}}},
		},
		{
			name: "unreachable",
			hosts: []*host.Host{
				withState("host-3", host.HostStateUnreachable),
				withState("host-1", host.HostStateHealthy),
				withState("host-2", host.HostStateUnreachable),
			},
			expectedErr: "unable to validate the database spec on unreachable hosts: host-2, host-3. check that the Control Plane server is running on each of them",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHostsResponding(tc.hosts)
			if tc.expectedErr != "" {
				assert.EqualError(t, err, tc.expectedErr)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
