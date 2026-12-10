# Creating a Database

To create a database, submit a `POST` request to the `/v1/databases` endpoint of
any host in the cluster.

Node names must be `n` followed by a number, such as `n1`, `n2`, and `n3`. The Control Plane derives each node's number from its name.

For example, this request creates a three node distributed database with one instance per node and an `admin` database user.

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "database_users": [
                    {
                        "username": "admin",
                        "password": "password",
                        "db_owner": true,
                        "attributes": ["SUPERUSER", "LOGIN"]
                    }
                ],
                "port": 5432,
                "nodes": [
                    { "name": "n1", "host_ids": ["host-1"] },
                    { "name": "n2", "host_ids": ["host-2"] },
                    { "name": "n3", "host_ids": ["host-3"] }
                ]
            }
        }'
    ```

Alternatively, to deploy a single-region database with three instances (one primary and two replicas), use the following example.

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "database_users": [
                    {
                        "username": "admin",
                        "password": "password",
                        "db_owner": true,
                        "attributes": ["SUPERUSER", "LOGIN"]
                    }
                ],
                "port": 5432,
                "nodes": [
                    { "name": "n1", "host_ids": ["host-1", "host-2", "host-3"] },
                ]
            }
        }'
    ```

The API response will contain the database specification that you submitted, along with tracking information for the asynchronous creation task. The creation process is asynchronous, meaning the server responds when the process starts rather than when it finishes.

!!! tip

    If a database creation operation fails, you can retry the operation by
    submitting the same request body in a [database update](update-db.md) request.

You can view the current status of the database by submitting a `GET` request to
the `/v1/databases/{database_id}` endpoint and inspecting the `state` field in
the response:

=== "curl"

    ```sh
    curl http://localhost:3000/v1/databases/example
    ```

You can also use the task ID from the original response to retrieve logs and
other details from the creation process. See the [Tasks and Logs](tasks-logs.md) for more information.

## Customizing Database Configuration

There are many other database settings that you can customize when creating or
updating a database. Settings in the `spec` object will apply to all distributed nodes. You can also apply or override a setting on a specific node by setting it in the node's object in `spec.nodes[]`.

This example request alters the `max_connections` value for all nodes and overrides the port just for the `n1` node:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "database_users": [
                    {
                        "username": "admin",
                        "password": "password",
                        "db_owner": true,
                        "attributes": ["SUPERUSER", "LOGIN"]
                    }
                ],
                "port": 5432,
                "postgresql_conf": {
                    "max_connections": 5000
                },
                "nodes": [
                    {
                        "name": "n1",
                        "host_ids": ["host-1"],
                        "port": 6432
                    },
                    { "name": "n2", "host_ids": ["host-2"] },
                    { "name": "n3", "host_ids": ["host-3"] }
                ]
            }
        }'
    ```

!!! warning

    The pgEdge Control Plane is designed to ensure that configuration is applied during database operations. It is not recommended to apply configuration directly to underlying components, including Postgres, since those changes may be overwritten or reverted. You should instead use the Control Plane to manage Postgres configuration for consistency reasons. 

Refer to the [API Reference](../api/reference.md) for details on all
available settings.

### Authentication Rules

Use the `pg_hba_conf` and `pg_ident_conf` fields to add your own client authentication rules. Each is an array of strings, one `pg_hba.conf` or `pg_ident.conf` line per element. Your entries sit between the Control Plane's rules for its own users and its catch-all, so they cannot affect replication, Patroni, or health checks.

Entries in the `spec` object apply to all nodes. Entries set on a node in `spec.nodes[]` are prepended to the database-level entries on that node, so node rules are matched first (`pg_hba.conf` is an ordered list where the first match wins).

The following example lets `myapp_user` connect with SCRAM from one network, maps a client certificate with common name `alice` to the `app_user` role, and adds an internal-network rule just for `n1`:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "database_users": [
                    {
                        "username": "admin",
                        "password": "password",
                        "db_owner": true,
                        "attributes": ["LOGIN", "SUPERUSER"]
                    },
                    {
                        "username": "myapp_user",
                        "password": "password",
                        "attributes": ["LOGIN"]
                    },
                    {
                        "username": "app_user",
                        "password": "password",
                        "attributes": ["LOGIN"]
                    }
                ],
                "port": 5432,
                "pg_hba_conf": [
                    "hostssl all myapp_user 203.0.113.0/24 scram-sha-256",
                    "hostssl all app_user 0.0.0.0/0 cert clientcert=verify-full map=ssl_users"
                ],
                "pg_ident_conf": [
                    "ssl_users alice app_user"
                ],
                "nodes": [
                    {
                        "name": "n1",
                        "host_ids": ["host-1"],
                        "pg_hba_conf": [
                            "host example myapp_user 10.0.0.0/8 scram-sha-256"
                        ]
                    },
                    { "name": "n2", "host_ids": ["host-2"] }
                ]
            }
        }'
    ```

Updating these fields applies with a Postgres reload, not a restart. The application catch-all rule uses your `password_encryption` setting from `postgresql_conf`, which the Control Plane defaults to `md5`.

!!! note

    A `pg_ident_conf` mapping has no effect on its own; it applies only when a `pg_hba_conf` rule references it with `map=`, as the `app_user` cert rule does above.

!!! note

    On the Swarm orchestrator, write IP rules against the client's real address. The bridge gateway address is only the source for connections that originate on the host running the instance.

### TLS Key Exchange

For databases with Postgres 18 or later and OpenSSL 3.5 or later, the Control Plane defaults `ssl_groups` to `X25519MLKEM768:X25519:prime256v1`. Clients that support hybrid post-quantum key exchange (`X25519MLKEM768`, which requires TLS 1.3) use it, and other clients fall back to the classical `X25519` or `prime256v1` groups. If the OpenSSL version is older than 3.5 or can't be detected, the Control Plane doesn't set this default, and Postgres uses its own.

On RHEL 9.7 or later hosts that use the `systemd` orchestrator, also enable the `PQ` crypto subpolicy on each host so that Spock and other `libpq`-based clients offer post-quantum key exchange. Earlier RHEL 9 releases don't include this subpolicy, and their OpenSSL is older than 3.5. First check the host's current policy:

```sh
update-crypto-policies --show
```

If it's `DEFAULT`, run:

```sh
sudo update-crypto-policies --set DEFAULT:PQ
```

If the host uses another policy, add `:PQ` to it instead, such as `FUTURE:PQ`, so that you keep its other restrictions.

Processes only read the policy when they start, so afterward [restart each instance](database-instances.md#restarting-instances) and any long-running `libpq` clients on the host. Swarm users don't need to do this, since the pgEdge Postgres images enable it by default.

To change the groups, set `ssl_groups` in `postgresql_conf`. For example, if all of your clients support hybrid key exchange, you can drop the classical fallbacks:

```json
"postgresql_conf": {
    "ssl_groups": "X25519MLKEM768"
}
```

Clients that don't support `X25519MLKEM768` can't connect with this setting. That includes every client that only supports TLS 1.2, since ML-KEM groups are only available in TLS 1.3. Only use groups that your Postgres's OpenSSL supports, since Postgres won't start if `ssl_groups` names a group that it doesn't support.

Hybrid key exchange is only available in TLS 1.3, so you can also require TLS 1.3 for every connection:

```json
"postgresql_conf": {
    "ssl_min_protocol_version": "TLSv1.3"
}
```

Clients that only support TLS 1.2 can't connect with this setting.

When you update these settings, the Control Plane reloads Postgres to apply them. You don't need to restart Postgres or take any other action.

### Locale and Collation

By default, every database uses the Postgres image's default locale and
encoding. You can choose a different locale provider, locale, or encoding with
the `locale` object in the `spec`. The Control Plane passes these settings to
`initdb` when each instance is created, so they apply identically on every
node. All nodes of a Spock database must use the same collation, so `locale`
can only be set for the whole database, not per node.

The following fields are available; all are optional:

| Field | Description |
|-------|-------------|
| `provider` | The locale provider: `libc`, `icu`, or `builtin`. The `builtin` provider requires Postgres 17 or later. |
| `encoding` | The character set encoding, such as `UTF8`. |
| `locale` | The default locale for `lc_collate` and `lc_ctype`. Required when `provider` is `builtin`. |
| `lc_collate` | The collation order. Overrides `locale`. |
| `lc_ctype` | The character classification. Overrides `locale`. |
| `icu_locale` | The ICU locale, such as `de-DE`. Required when `provider` is `icu`, and only valid with that provider. |

We recommend the `icu` provider for language-specific sorting. ICU locales are
built into Postgres, whereas `libc` locales depend on the locale packages
installed in the image or on the host. This example creates a database that
sorts German text correctly:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "locale": {
                    "provider": "icu",
                    "encoding": "UTF8",
                    "icu_locale": "de-DE"
                },
                "nodes": [
                    { "name": "n1", "host_ids": ["host-1"] },
                    { "name": "n2", "host_ids": ["host-2"] },
                    { "name": "n3", "host_ids": ["host-3"] }
                ]
            }
        }'
    ```

!!! warning

    The locale is set when the database is created and cannot be changed afterward. An update that adds, changes, or removes the `locale` object is rejected. Omitting `locale` from an update keeps the existing value.

!!! note

    You can't combine `locale` with `restore_config` when creating a database, because a restored database keeps the locale of its backup.

    The Control Plane only checks the format of each field. If the image doesn't support the locale or encoding you request, `initdb` fails and the error is reported in the database creation task's logs.

## Extension Support

The Control Plane supports all extensions included in the standard flavor of the [pgEdge Enterprise Postgres Image](https://github.com/pgedge/postgres-images?tab=readme-ov-file#standard-images). You can configure extension-related settings using the `postgresql_conf` object in your database specification.

To support extension configuration, the Control Plane allows setting `shared_preload_libraries` in the `postgresql_conf` field on the database spec.  If your extension requires additional configuration parameters, you can also include them in the `postgresql_conf` parameter. 

By default, `shared_preload_libraries` contains `pg_stat_statements`, `snowflake`, `spock`, and `postgis`.

In this example, the `shared_preload_libraries` parameter is set to load both `spock` and `pg_cron` extensions when the database starts, and `pg_cron` 
is further configured using the `cron.database_name` parameter:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "postgresql_conf": {
                    "shared_preload_libraries": "spock,pg_cron",
                    "cron.database_name": "example"
                },
                "nodes": [
                    { "name": "n1", "host_ids": ["host-1"] }
                ]
            }
        }'
    ```

After creating the database, you can enable extensions in your database using `CREATE EXTENSION`.

!!! note

    Always include `spock` in `shared_preload_libraries`, as it is required for core functionality provided by the Control Plane. The Control Plane will call `CREATE EXTENSION` for spock when initializing each instance.

### output_plugin_libraries and Postgres Minor Versions

Postgres 16.15, 17.11, 18.6, and later minor versions add a new `output_plugin_libraries` allow-list that restricts which logical decoding output plugins the server accepts. Its built-in default is `pgoutput, test_decoding`, which does not include `spock_output`. Without it on the list, Spock cannot create its replication slot and replication stops on the provider node.

The Control Plane automatically sets `output_plugin_libraries` to `pgoutput, test_decoding, spock_output` on any instance running one of these patched minor versions or newer, so Spock keeps working once an instance is upgraded to a patched version. No action is required to benefit from this.

!!! warning

    `output_plugin_libraries` is a core Postgres setting, not an extension GUC. A minor version older than 16.15 / 17.11 / 18.6 does not recognize it at all, and refuses to start with `unrecognized configuration parameter "output_plugin_libraries"` if it is set to any value, including an empty one. The Control Plane only sets this parameter for instances already running a patched minor version, so pinning an older `postgres_version` (see [Upgrading a Database](./upgrade-db.md#minor-version-upgrades)) requires no action on your part — just don't set `output_plugin_libraries` in `postgresql_conf` yourself unless every node in the database is already on a patched minor version.

If you need to allow additional output plugins beyond `spock_output`, set `postgresql_conf.output_plugin_libraries` explicitly with the full list you need; this overrides the Control Plane's default for that database or node.

## User-Defined Scripts

The `scripts` field allows you to run SQL statements at specific points during the database creation process. The scripts are executed by the `pgedge` superuser. This is useful for setting up roles, default privileges, schema objects, and other one-time initialization that must happen before the database is ready for use.

Two script types are supported:

- `post_init` - Runs on each primary instance after the instance is created, but before database users are created. Statements execute in the `postgres` database within a transaction. Use this to create roles that database users can be assigned to via their `roles` field.
- `post_database_create` - Runs on each primary instance after the application database is created and Spock is initialized, but before subscriptions are set up. Statements execute in the application database within a transaction. Use this to set default privileges, create tables, or perform other schema initialization.

!!! warning

    Scripts only execute during the initial creation of a database. Once a database has been successfully created, any changes to the `scripts` field will have no effect.

!!! warning

    Script statements execute within a transaction. Operations that cannot run inside a transaction - such as `CREATE DATABASE`, `VACUUM`, or `CREATE INDEX CONCURRENTLY` - are not supported.

The following example creates a database with a `read_write` role that is assigned to an application user. The `post_init` script creates the role before users are provisioned, and `post_database_create` configures default privileges so that objects created by the `admin` user are automatically accessible to the role:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/databases \
        -H 'Content-Type:application/json' \
        --data '{
            "id": "example",
            "spec": {
                "database_name": "example",
                "database_users": [
                    {
                        "username": "admin",
                        "password": "password",
                        "db_owner": true,
                        "attributes": ["LOGIN", "SUPERUSER"]
                    },
                    {
                        "username": "app",
                        "password": "password",
                        "roles": ["read_write"]
                    }
                ],
                "port": 5432,
                "nodes": [
                    { "name": "n1", "host_ids": ["host-1"] },
                    { "name": "n2", "host_ids": ["host-2"] },
                    { "name": "n3", "host_ids": ["host-3"] }
                ],
                "scripts": {
                    "post_init": [
                        "CREATE ROLE read_write NOLOGIN"
                    ],
                    "post_database_create": [
                        "ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT USAGE ON SCHEMAS TO read_write",
                        "ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT ALL PRIVILEGES ON TABLES TO read_write",
                        "ALTER DEFAULT PRIVILEGES FOR ROLE admin GRANT ALL PRIVILEGES ON SEQUENCES TO read_write"
                    ]
                }
            }
        }'
    ```
