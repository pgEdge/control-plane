package config

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSystemDValidate(t *testing.T) {
	valid := SystemD{
		OSFamily:       OSFamilyDebian,
		PgBackRestPath: "/usr/bin/pgbackrest",
		PatroniPath:    "/usr/bin/patroni",
	}

	for _, tc := range []struct {
		name      string
		pgBinDirs map[string]string
		expected  []string
	}{
		{
			name: "no pg_bin_dirs",
		},
		{
			name: "valid pg_bin_dirs",
			pgBinDirs: map[string]string{
				"17": "/opt/postgresql/17/bin",
				"18": "/opt/postgresql/18/bin",
			},
		},
		{
			name: "invalid pg_bin_dirs",
			pgBinDirs: map[string]string{
				"17":   "relative/bin",
				"18":   "",
				"pg18": "/opt/postgresql/18/bin",
			},
			expected: []string{
				"pg_bin_dirs.17: must be an absolute path, got 'relative/bin'",
				"pg_bin_dirs.18: must be an absolute path, got ''",
				"pg_bin_dirs: key 'pg18' must be a postgres major version, e.g. '17'",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := valid
			cfg.PgBinDirs = tc.pgBinDirs

			var errs []string
			for _, err := range cfg.validate() {
				errs = append(errs, err.Error())
			}
			assert.Equal(t, tc.expected, errs)
		})
	}
}

func TestSystemDPgBinDir(t *testing.T) {
	for _, tc := range []struct {
		name      string
		osFamily  OSFamily
		pgBinDirs map[string]string
		expected  string
	}{
		{
			name:     "debian default",
			osFamily: OSFamilyDebian,
			expected: "/usr/lib/postgresql/17/bin",
		},
		{
			name:     "redhat default",
			osFamily: OSFamilyRedHat,
			expected: "/usr/pgsql-17/bin",
		},
		{
			name:     "suse default",
			osFamily: OSFamilySUSE,
			expected: "/usr/pgsql-17/bin",
		},
		{
			name:     "configured",
			osFamily: OSFamilyDebian,
			pgBinDirs: map[string]string{
				"17": "/opt/postgresql/17/bin",
			},
			expected: "/opt/postgresql/17/bin",
		},
		{
			name:     "configured for other version",
			osFamily: OSFamilyRedHat,
			pgBinDirs: map[string]string{
				"18": "/opt/postgresql/18/bin",
			},
			expected: "/usr/pgsql-17/bin",
		},
		{
			name:     "configured with unrecognized os family",
			osFamily: OSFamily("unknown"),
			pgBinDirs: map[string]string{
				"17": "/opt/postgresql/17/bin",
			},
			expected: "/opt/postgresql/17/bin",
		},
		{
			name:     "unrecognized os family",
			osFamily: OSFamily("unknown"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := SystemD{
				OSFamily:  tc.osFamily,
				PgBinDirs: tc.pgBinDirs,
			}
			actual := cfg.PgBinDir("17")
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestSystemDInstanceDataBaseDir(t *testing.T) {
	for _, tc := range []struct {
		name            string
		osFamily        OSFamily
		instanceDataDir string
		expected        string
	}{
		{
			name:     "debian default",
			osFamily: OSFamilyDebian,
			expected: "/var/lib/postgresql/17",
		},
		{
			name:     "redhat default",
			osFamily: OSFamilyRedHat,
			expected: "/var/lib/pgsql/17",
		},
		{
			name:     "suse default",
			osFamily: OSFamilySUSE,
			expected: "/var/lib/pgsql/17",
		},
		{
			name:            "configured",
			osFamily:        OSFamilyRedHat,
			instanceDataDir: "/data",
			expected:        "/data/17",
		},
		{
			name:            "configured with unrecognized os family",
			osFamily:        OSFamily("unknown"),
			instanceDataDir: "/data",
			expected:        "/data/17",
		},
		{
			name:     "unrecognized os family",
			osFamily: OSFamily("unknown"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := SystemD{
				OSFamily:        tc.osFamily,
				InstanceDataDir: tc.instanceDataDir,
			}
			actual := cfg.InstanceDataBaseDir("17")
			assert.Equal(t, tc.expected, actual)
		})
	}
}

func TestSystemDValidateOSFamily(t *testing.T) {
	cfg := SystemD{
		OSFamily:       OSFamilySUSE,
		PgBackRestPath: "/usr/bin/pgbackrest",
		PatroniPath:    "/usr/bin/patroni",
	}
	assert.Empty(t, cfg.validate())

	cfg.OSFamily = OSFamilyUnknown
	var errs []string
	for _, err := range cfg.validate() {
		errs = append(errs, err.Error())
	}
	assert.Equal(t, []string{"os_family cannot be 'unknown', must be one of: debian, redhat, suse"}, errs)
}

func TestOSFamilyFromOSRelease(t *testing.T) {
	for _, tc := range []struct {
		name      string
		osRelease string
		expected  OSFamily
	}{
		{
			name:      "almalinux",
			osRelease: "NAME=\"AlmaLinux\"\nID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n",
			expected:  OSFamilyRedHat,
		},
		{
			name:      "ubuntu",
			osRelease: "NAME=\"Ubuntu\"\nID=ubuntu\nID_LIKE=debian\n",
			expected:  OSFamilyDebian,
		},
		{
			name:      "debian",
			osRelease: "NAME=\"Debian GNU/Linux\"\nID=debian\n",
			expected:  OSFamilyDebian,
		},
		{
			name:      "sles",
			osRelease: "NAME=\"SLES\"\nVERSION_ID=\"15.7\"\nID=\"sles\"\nID_LIKE=\"suse\"\n",
			expected:  OSFamilySUSE,
		},
		{
			name:      "opensuse leap",
			osRelease: "NAME=\"openSUSE Leap\"\nID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n",
			expected:  OSFamilySUSE,
		},
		{
			name:      "unrecognized",
			osRelease: "NAME=\"Alpine Linux\"\nID=alpine\n",
			expected:  OSFamilyUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, osFamilyFromOSRelease(strings.NewReader(tc.osRelease)))
		})
	}
}
