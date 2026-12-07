package postgres

import (
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// allowedRoleAttributes is the fixed set of boolean-style PostgreSQL role
// attribute keywords accepted in UserRoleOptions.Attributes. Attribute forms
// that carry an embedded literal (CONNECTION LIMIT n, VALID UNTIL 'ts',
// [ENCRYPTED] PASSWORD 'pw') are deliberately excluded: they can't be safely
// interpolated into the ALTER ROLE statement below, and passwords already
// have a dedicated, properly-escaped field.
var allowedRoleAttributes = map[string]bool{
	"SUPERUSER":     true,
	"NOSUPERUSER":   true,
	"CREATEDB":      true,
	"NOCREATEDB":    true,
	"CREATEROLE":    true,
	"NOCREATEROLE":  true,
	"INHERIT":       true,
	"NOINHERIT":     true,
	"LOGIN":         true,
	"NOLOGIN":       true,
	"REPLICATION":   true,
	"NOREPLICATION": true,
	"BYPASSRLS":     true,
	"NOBYPASSRLS":   true,
}

// UserRoleNeedsCreate returns a query that evaluates to true when the named
// role does not yet exist in pg_catalog.pg_roles.
func UserRoleNeedsCreate(name string) Query[bool] {
	return Query[bool]{
		SQL: "SELECT NOT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = @name);",
		Args: pgx.NamedArgs{
			"name": name,
		},
	}
}

func CreateRoleIfNotExists(name string) ConditionalStatement {
	return ConditionalStatement{
		If: UserRoleNeedsCreate(name),
		Then: Statement{
			SQL: fmt.Sprintf("CREATE ROLE %s;", QuoteIdentifier(name)),
		},
	}
}

type UserRoleOptions struct {
	Name       string
	Password   string
	Attributes []string
	Roles      []string
}

func CreateUserRole(opts UserRoleOptions) (Statements, error) {
	statements := Statements{
		CreateRoleIfNotExists(opts.Name),
	}
	if opts.Password != "" {
		statements = append(statements, Statement{
			// Passwords don't work with pgx.NamedArgs, so we have to escape
			// them manually
			SQL: fmt.Sprintf("ALTER ROLE %s WITH PASSWORD '%s';", QuoteIdentifier(opts.Name), strings.ReplaceAll(opts.Password, "'", "''")),
		})
	}
	for _, attr := range opts.Attributes {
		if !allowedRoleAttributes[strings.ToUpper(attr)] {
			return nil, fmt.Errorf("unsupported role attribute %q", attr)
		}
		statements = append(statements, Statement{
			// attr is checked against a fixed keyword allowlist above, so it
			// can't carry arbitrary SQL; quoting doesn't apply to attributes.
			SQL: fmt.Sprintf("ALTER ROLE %s WITH %s;", QuoteIdentifier(opts.Name), attr),
		})
	}
	for _, role := range opts.Roles {
		statements = append(statements, Statement{
			SQL: fmt.Sprintf("GRANT %s TO %s WITH INHERIT TRUE;", QuoteIdentifier(role), QuoteIdentifier(opts.Name)),
		})
	}

	return statements, nil
}

func AlterOwner(dbName, owner string) Statement {
	return Statement{
		SQL: fmt.Sprintf("ALTER DATABASE %s OWNER TO %s;", QuoteIdentifier(dbName), QuoteIdentifier(owner)),
	}
}

func dbConnect(dbName, role string) Statement {
	return Statement{
		SQL: fmt.Sprintf("GRANT CONNECT ON DATABASE %s TO %s;", QuoteIdentifier(dbName), QuoteIdentifier(role)),
	}
}

// GrantConnect grants CONNECT on the given database to the given role.
func GrantConnect(dbName, role string) Statement {
	return dbConnect(dbName, role)
}

// GrantRole grants membership in role to member.
func GrantRole(role, member string) Statement {
	return Statement{
		SQL: fmt.Sprintf("GRANT %s TO %s;", QuoteIdentifier(role), QuoteIdentifier(member)),
	}
}

// RevokeRole revokes membership in role from member. It's a no-op when
// either role no longer exists, e.g. when the member was dropped.
func RevokeRole(role, member string) ConditionalStatement {
	return ConditionalStatement{
		If: Query[bool]{
			SQL: "SELECT EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = @role) AND EXISTS (SELECT 1 FROM pg_catalog.pg_roles WHERE rolname = @member);",
			Args: pgx.NamedArgs{
				"role":   role,
				"member": member,
			},
		},
		Then: Statement{
			SQL: fmt.Sprintf("REVOKE %s FROM %s;", QuoteIdentifier(role), QuoteIdentifier(member)),
		},
	}
}

// AlterRoleNoInherit sets NOINHERIT on the given role.
func AlterRoleNoInherit(role string) Statement {
	return Statement{
		SQL: fmt.Sprintf("ALTER ROLE %s WITH NOINHERIT;", QuoteIdentifier(role)),
	}
}
