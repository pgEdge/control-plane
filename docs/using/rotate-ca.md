# Rotating the Certificate Authority

The Control Plane runs an internal certificate authority (CA) that issues the
certificates used between Control Plane servers, etcd, and Postgres. Rotating
the CA replaces it with a new P-384 CA that's valid for three years and
reissues every certificate it signed.

## Automatic Rotation

Every day at 03:00 UTC, the Control Plane checks whether the CA needs rotating
and starts a rotation if it does. To run the check at a different time, set
[`certificate_rotation_schedule`](../installation/configuration.md) to a cron
expression on every host. A CA needs rotating when less than half of its
lifetime remains, or when it uses a P-256 key. Clusters created before the move
to P-384 have P-256 CAs, so they rotate to a P-384 CA within a day of every host
being upgraded.

The check skips that day's rotation if any of the conditions in
[Before You Start](#before-you-start) isn't met, and tries again the next day.
It logs each skipped rotation as a warning, or as an error once less than a
quarter of the CA's lifetime remains. You can also start a rotation yourself at
any time.

## Before You Start

- Every host must be reachable and running a Control Plane version that
  supports CA rotation. Otherwise, the request fails with `host_unreachable` or
  `partially_upgraded`.
- Every database must be `available`, `degraded`, or `failed`. Otherwise, the
  request fails with `database_not_modifiable`.

## What Happens During a Rotation

The rotation runs in three rounds. Each round updates the certificates on every
host and then updates every database:

1. **Trust:** every server and database trusts both the old and new CAs.
2. **Reissue:** the new CA reissues every certificate.
3. **Complete:** every server and database trusts only the new CA.

Each Control Plane server restarts during the first and last rounds, one at a
time. A server restarts itself in place, without exiting, so it doesn't depend
on your Docker or systemd restart policy. Databases stay available. Postgres
reloads its configuration to pick up the new certificates, but isn't restarted.

You can't add a host while a rotation is in progress. Requests to join the
cluster fail until a rotation completes, including after a failed rotation
that hasn't been started again. When the rotation completes, the
cluster's join token changes. Get the new token from
`GET /v1/cluster/join-token` before you add another host.

## Starting a Rotation

To start a rotation, submit a `POST` request to the `/v1/cluster/rotate-ca`
endpoint:

=== "curl"

    ```sh
    curl -X POST http://host-3:3000/v1/cluster/rotate-ca
    ```

The response's `task` field is a task with the `cluster` scope. Only one rotation can run at a
time. A second request fails with `operation_already_in_progress`.

## Monitoring a Rotation

To check on the rotation, use the cluster task endpoints:

=== "curl"

    ```sh
    curl http://host-3:3000/v1/cluster/tasks/{task_id}
    curl http://host-3:3000/v1/cluster/tasks/{task_id}/logs
    ```

Each database update is a child task of the rotation, scoped to its database.

Because each server restarts during the rotation, a request can fail while the
server you send it to is restarting. Retry the request, or send it to another
server.

## If a Rotation Fails

Fix the cause of the failure, then start the rotation again. If the rotation
failed before it removed the old CA, the new rotation picks up where the failed
one stopped. If the CA still needs rotating, the daily check starts the rotation
again for you.

If it failed after it removed the old CA, while updating the hosts and
databases in the last round, starting again runs a full new rotation with a
new CA. Every server restarts again, and the join token changes again.

A rotation fails if a host doesn't respond within a few minutes, for example
because it didn't come back after restarting. Bring the host back, or remove
it, before you start the rotation again.

If a host was unreachable when the rotation completed, it can no longer connect
to the rest of the cluster. Remove it and add it again, as described in
[Disaster Recovery](../disaster-recovery/disaster-recovery.md).
