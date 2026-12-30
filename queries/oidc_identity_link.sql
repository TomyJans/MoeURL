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

-- name: CreateOIDCIdentityLinkAudit :exec
insert into audit_log (actor_id, resource_type, resource_id, action, changed_fields)
values (sqlc.arg(user_id)::text::uuid, 'user', sqlc.arg(user_id)::text, 'credential_change', array['external_identity']);
