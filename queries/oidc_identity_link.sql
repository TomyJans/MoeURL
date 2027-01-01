-- name: ListOIDCIdentityLinkProviders :many
select oidc_provider.key,
    oidc_provider.display_name,
    (oidc_provider.enabled and oidc_provider.deleted_at is null)::boolean as available,
    exists (
        select 1 from external_identity
        where external_identity.provider_id = oidc_provider.id
            and external_identity.user_id = sqlc.arg(user_id)
    ) as linked
from oidc_provider
where oidc_provider.deleted_at is null
    or exists (
        select 1 from external_identity
        where external_identity.provider_id = oidc_provider.id
            and external_identity.user_id = sqlc.arg(user_id)
    )
order by oidc_provider.display_name, oidc_provider.key;

-- name: CreateOIDCIdentityLinkAttempt :one
with database_clock as materialized (
    select clock_timestamp() as value
)
insert into oidc_identity_link_attempt (
    state_hash, provider_id, provider_updated_at, user_id,
    session_hash, nonce_hash, browser_binding_hash, verifier_ciphertext,
    expires_at, created_at
)
select sqlc.arg(state_hash), sqlc.arg(provider_id), sqlc.arg(provider_updated_at), sqlc.arg(user_id),
    sqlc.arg(session_hash), sqlc.arg(nonce_hash), sqlc.arg(browser_binding_hash), sqlc.arg(verifier_ciphertext),
    database_clock.value + interval '5 minutes', database_clock.value
from database_clock
returning *;

-- Expired attempts are consumed too. The callback rejects them with the returned database clock.
-- name: ConsumeOIDCIdentityLinkAttempt :one
delete from oidc_identity_link_attempt
where state_hash = sqlc.arg(state_hash)
    and browser_binding_hash = sqlc.arg(browser_binding_hash)
returning *, clock_timestamp()::timestamptz as database_time;

-- name: DeleteExpiredOIDCIdentityLinkAttempts :execrows
with expired as (
    select state_hash
    from oidc_identity_link_attempt
    where expires_at <= clock_timestamp()
    order by expires_at, state_hash
    limit 500
    for update skip locked
)
delete from oidc_identity_link_attempt
using expired
where oidc_identity_link_attempt.state_hash = expired.state_hash;

-- name: GetOIDCIdentityLinkForUserProvider :one
select * from external_identity
where provider_id = sqlc.arg(provider_id) and user_id = sqlc.arg(user_id);

-- name: GetOIDCIdentityLinkReauthenticationState :one
with database_clock as materialized (
    select clock_timestamp() as value
)
select app_user.password_hash,
    session.created_at as session_created_at,
    database_clock.value as database_time,
    (
        session.created_at > database_clock.value - interval '5 minutes'
        and session.created_at <= database_clock.value
    )::boolean as recent_session,
    exists (
        select 1 from external_identity
        where external_identity.user_id = app_user.id
    ) as has_existing_identity
from session
join app_user on app_user.id = session.user_id
cross join database_clock
where session.id = sqlc.arg(session_id)
    and app_user.id = sqlc.arg(user_id)::text::uuid
    and session.revoked_at is null
    and session.expires_at > database_clock.value
    and app_user.status = 'active'
    and app_user.deleted_at is null
    and app_user.builtin = false;

-- name: CreateOIDCIdentityLinkAudit :exec
insert into audit_log (actor_id, resource_type, resource_id, action, changed_fields)
values (sqlc.arg(user_id)::text::uuid, 'user', sqlc.arg(user_id)::text, 'credential_change', array['external_identity']);

-- name: LockOIDCIdentityProviderForUnlink :one
select id from oidc_provider
where key = sqlc.arg(provider_key)
for update;

-- name: GetOIDCIdentityUnlinkAccountForUpdate :one
select app_user.username, app_user.password_hash
from app_user
join user_group on user_group.id = app_user.group_id
where app_user.id = sqlc.arg(user_id)::text::uuid
    and app_user.status = 'active' and app_user.deleted_at is null
    and app_user.builtin = false and user_group.key <> 'guest'
for update of app_user;

-- name: GetOIDCIdentityForUnlink :one
select subject from external_identity
where provider_id = sqlc.arg(provider_id) and user_id = sqlc.arg(user_id);

-- name: DeleteOIDCIdentityForUnlink :execrows
delete from external_identity
where provider_id = sqlc.arg(provider_id) and subject = sqlc.arg(subject) and user_id = sqlc.arg(user_id);

-- name: LockPasswordUserSessionsForUnlink :many
select id from session
where user_id = sqlc.arg(user_id)::text::uuid
order by id
for update;
