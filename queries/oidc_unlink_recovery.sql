-- name: GetOIDCUnlinkRecoveryCookieOwner :one
select user_id from session where id = sqlc.arg(session_id)::text;

-- name: LockOIDCUnlinkRecoveryUser :one
select id from app_user where id = sqlc.arg(user_id)::uuid for update;

-- name: GetOIDCUnlinkRecoveryUserState :one
select app_user.status, app_user.deleted_at, app_user.builtin, user_group.key as group_key
from app_user join user_group on user_group.id = app_user.group_id
where app_user.id = sqlc.arg(user_id)::uuid;

-- name: LockOIDCUnlinkRecoveryCookie :one
select id, revoked_at, expires_at from session
where id = sqlc.arg(session_id)::text and user_id = sqlc.arg(user_id)::uuid
for update;

-- name: GetOIDCUnlinkRecoveryClock :one
select clock_timestamp()::timestamptz as database_time;

-- name: DeleteOwnerExpiredOIDCUnlinkRecovery :execrows
delete from oidc_unlink_recovery where user_id = sqlc.arg(user_id)::uuid
and ((state = 'pending' and expires_at <= sqlc.arg(database_time)::timestamptz)
    or (state = 'completed' and completed_at <= sqlc.arg(database_time)::timestamptz - interval '24 hours'));

-- name: CountOwnerOIDCUnlinkRecovery :one
select count(*) from oidc_unlink_recovery where user_id = sqlc.arg(user_id)::uuid;

-- name: CreateOIDCUnlinkRecovery :one
insert into oidc_unlink_recovery(operation_id, user_id, state, created_at, expires_at)
values(sqlc.arg(operation_id)::uuid, sqlc.arg(user_id)::uuid, 'pending', sqlc.arg(database_time)::timestamptz, sqlc.arg(database_time)::timestamptz + interval '5 minutes')
returning *;

-- name: LockOwnerOIDCUnlinkRecovery :one
select * from oidc_unlink_recovery
where operation_id = sqlc.arg(operation_id)::uuid and user_id = sqlc.arg(user_id)::uuid
for update;

-- name: LockOwnerOIDCUnlinkRecoverySessions :many
select id from session where user_id = sqlc.arg(user_id)::uuid order by id for update;

-- name: RevokeOIDCUnlinkRecoverySessions :exec
update session set revoked_at = sqlc.arg(database_time)::timestamptz
where user_id = sqlc.arg(user_id)::uuid and revoked_at is null;

-- name: CompleteOwnerOIDCUnlinkRecovery :execrows
update oidc_unlink_recovery set state = 'completed', completed_at = sqlc.arg(database_time)::timestamptz
where operation_id = sqlc.arg(operation_id)::uuid and user_id = sqlc.arg(user_id)::uuid and state = 'pending';

-- name: DeleteExpiredOIDCUnlinkRecovery :execrows
with database_clock as materialized (select clock_timestamp() as value), expired as (
    select operation_id from oidc_unlink_recovery cross join database_clock
    where (state = 'pending' and expires_at <= database_clock.value)
        or (state = 'completed' and completed_at <= database_clock.value - interval '24 hours')
    order by coalesce(completed_at, expires_at), operation_id limit 500
    for update of oidc_unlink_recovery skip locked
)
delete from oidc_unlink_recovery using expired
where oidc_unlink_recovery.operation_id = expired.operation_id;
